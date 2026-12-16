package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/malo-42/benchwatch/migrations"
)

var (
	// ErrUnavailable is returned by Open when the database cannot be
	// reached. It wraps the cause.
	ErrUnavailable = errors.New("store: database unreachable")
	// ErrNotFound is the error of a query that expects one row and finds
	// none. It is pgx.ErrNoRows, so callers do not need to import pgx.
	ErrNotFound = pgx.ErrNoRows
)

// Store gives access to the database: the generated queries, run on the
// connection pool, and transactions.
type Store struct {
	*Queries
	pool *pgxpool.Pool
}

// Open connects to the database at databaseURL
// (postgres://user:password@host:5432/name?sslmode=disable) and checks that
// it answers. Failure to connect: ErrUnavailable, wrapped.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("store: database URL: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return &Store{Queries: New(pool), pool: pool}, nil
}

// Unreachable reports whether err means that the database could not be
// reached: refused or lost connection, or a connection rejected by the
// server. Other errors are errors of a query. A server answers "try again
// later" to the first kind, and "internal error" to the second.
func Unreachable(err error) bool {
	if errors.Is(err, ErrUnavailable) {
		return true
	}
	if _, ok := errors.AsType[*pgconn.ConnectError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*pgconn.PgError](err); ok {
		return false
	}
	if _, ok := errors.AsType[net.Error](err); ok {
		return true
	}
	return errors.Is(err, io.ErrUnexpectedEOF)
}

// Close closes every connection of the pool, waiting for the ones in use.
func (s *Store) Close() {
	s.pool.Close()
}

// Pool returns the connection pool, for what the generated queries cannot
// do, like LISTEN.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

// Migrate applies the embedded migrations that are not applied yet and
// returns their names (see the function Migrate).
func (s *Store) Migrate(ctx context.Context) ([]string, error) {
	return Migrate(ctx, s.pool, migrations.FS)
}

// Tx runs fn in a transaction: committed if fn returns nil, rolled back
// otherwise, or if fn panics.
func (s *Store) Tx(ctx context.Context, fn func(q *Queries) error) error {
	_, err := InTx(ctx, s, func(q *Queries) (struct{}, error) {
		return struct{}{}, fn(q)
	})
	return err
}

// InTx runs fn in a transaction and returns its result: committed if fn
// returns a nil error, rolled back otherwise, or if fn panics. On rollback,
// the result is the zero value of T.
func InTx[T any](ctx context.Context, s *Store, fn func(q *Queries) (T, error)) (T, error) {
	var result T
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		result, err = fn(s.WithTx(tx))
		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

// SaveComparison stores a comparison and its findings in one transaction,
// and returns the comparison. The ComparisonID of the findings is set by
// SaveComparison.
func (s *Store) SaveComparison(ctx context.Context, c CreateComparisonParams, findings []InsertFindingsParams) (Comparison, error) {
	return InTx(ctx, s, func(q *Queries) (Comparison, error) {
		return q.SaveComparison(ctx, c, findings)
	})
}

// SaveComparison stores a comparison and its findings, and returns the
// comparison. It is atomic only if q runs in a transaction (see
// Store.SaveComparison). The ComparisonID of the findings is set by
// SaveComparison.
func (q *Queries) SaveComparison(ctx context.Context, c CreateComparisonParams, findings []InsertFindingsParams) (Comparison, error) {
	saved, err := q.CreateComparison(ctx, c)
	if err != nil {
		return Comparison{}, fmt.Errorf("store: create comparison: %w", err)
	}
	if len(findings) == 0 {
		return saved, nil
	}
	rows := make([]InsertFindingsParams, len(findings))
	for i, f := range findings {
		f.ComparisonID = saved.ID
		rows[i] = f
	}
	if _, err := q.InsertFindings(ctx, rows); err != nil {
		return Comparison{}, fmt.Errorf("store: insert findings: %w", err)
	}
	return saved, nil
}
