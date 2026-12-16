package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrBadMigration reports migration files that do not follow the rules
	// of Migrate. It is wrapped with the details.
	ErrBadMigration = errors.New("store: invalid migrations")
	// ErrSchemaTooNew is returned by Migrate when the database has a
	// migration that the binary does not know: a newer version of
	// benchwatch has migrated it.
	ErrSchemaTooNew = errors.New("store: database schema is newer than this binary")
)

// migrationLock is the key of the advisory lock that serializes Migrate
// between processes ("bench" in ASCII).
const migrationLock int64 = 0x62656e6368

// migrationName is the form of a migration file: 0001_init.sql.
var migrationName = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]+\.sql$`)

// migration is one migration file.
type migration struct {
	version int
	name    string // the file name
	sql     string
}

// Migrate applies, in order, the migrations of fsys that the database does
// not have yet, and returns the names of those it applied. Migrations are
// the .sql files at the root of fsys, named NNNN_description.sql, numbered
// from 0001 without gaps; anything else is ErrBadMigration. Each one runs in
// its own transaction with its row in schema_migrations, so a failure
// leaves the previous ones applied and nothing of the failing one. An
// advisory lock makes concurrent calls, from the API and the workers, wait
// for each other. A database that has a migration fsys does not contain
// gives ErrSchemaTooNew, without applying anything.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS) (applied []string, err error) {
	ms, err := readMigrations(fsys)
	if err != nil {
		return nil, err
	}

	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	// The connection leaves the pool and is closed at the end: closing it
	// releases the advisory lock in every case, even if ctx is cancelled.
	conn := pooled.Hijack()
	defer func() {
		if cerr := conn.Close(context.WithoutCancel(ctx)); cerr != nil {
			err = errors.Join(err, fmt.Errorf("store: migrate: %w", cerr))
		}
	}()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return nil, fmt.Errorf("store: migrate: lock: %w", err)
	}
	const create = `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    integer PRIMARY KEY,
		name       text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`
	if _, err := conn.Exec(ctx, create); err != nil {
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	rows, _ := conn.Query(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	done, err := pgx.CollectRows(rows, pgx.RowTo[int])
	if err != nil {
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	for _, v := range done {
		if v < 1 || v > len(ms) {
			return nil, fmt.Errorf("%w: migration %04d is applied, the last one known is %04d", ErrSchemaTooNew, v, len(ms))
		}
	}

	applied = []string{}
	for _, m := range ms {
		if slices.Contains(done, m.version) {
			continue
		}
		err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			// Without arguments, pgx uses the simple protocol, which
			// accepts several statements in one call.
			if _, err := tx.Exec(ctx, m.sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, name) VALUES ($1, $2)", m.version, m.name)
			return err
		})
		if err != nil {
			return applied, fmt.Errorf("store: migration %s: %w", m.name, err)
		}
		applied = append(applied, m.name)
	}
	return applied, nil
}

// readMigrations reads and checks the migration files of fsys, sorted by
// version.
func readMigrations(fsys fs.FS) ([]migration, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, fmt.Errorf("store: read migrations: %w", err)
	}
	ms := make([]migration, 0, len(names))
	for _, name := range names {
		match := migrationName.FindStringSubmatch(path.Base(name))
		if match == nil {
			return nil, fmt.Errorf("%w: %q is not named NNNN_description.sql", ErrBadMigration, name)
		}
		version, _ := strconv.Atoi(match[1]) // four digits: always valid
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("store: read migrations: %w", err)
		}
		ms = append(ms, migration{version: version, name: name, sql: string(data)})
	}
	// fs.Glob sorts the names, and equal prefixes sort together.
	for i, m := range ms {
		if m.version != i+1 {
			return nil, fmt.Errorf("%w: %s should be numbered %04d", ErrBadMigration, m.name, i+1)
		}
	}
	return ms, nil
}
