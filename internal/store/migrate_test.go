package store

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

	"github.com/malo-42/benchwatch/migrations"
)

func TestReadMigrations(t *testing.T) {
	ms, err := readMigrations(migrations.FS)
	if err != nil || len(ms) == 0 || ms[0].name != "0001_init.sql" {
		t.Fatalf("readMigrations(migrations.FS) = %d migrations, %v", len(ms), err)
	}

	bad := map[string]fstest.MapFS{
		"bad name":  {"0001_Init.sql": {Data: []byte("SELECT 1")}},
		"no number": {"init.sql": {Data: []byte("SELECT 1")}},
		"gap":       {"0001_a.sql": {}, "0003_c.sql": {}},
		"twice":     {"0001_a.sql": {}, "0001_b.sql": {}},
		"from zero": {"0000_a.sql": {}},
	}
	for name, fsys := range bad {
		if _, err := readMigrations(fsys); !errors.Is(err, ErrBadMigration) {
			t.Errorf("%s: err = %v, want ErrBadMigration", name, err)
		}
	}
	ok := fstest.MapFS{"0002_b.sql": {}, "0001_a.sql": {}, "README.md": {}}
	if ms, err := readMigrations(ok); err != nil || len(ms) != 2 || ms[1].version != 2 {
		t.Errorf("readMigrations sorted = %+v, %v", ms, err)
	}
}

func TestMigrate(t *testing.T) {
	s := testStore(t) // already migrated once
	ctx := t.Context()

	again, err := s.Migrate(ctx)
	if err != nil || len(again) != 0 {
		t.Errorf("second Migrate = %q, %v; want nothing applied", again, err)
	}
	rows, _ := s.Pool().Query(ctx, "SELECT name FROM schema_migrations ORDER BY version")
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(names) == 0 || names[0] != "0001_init.sql" {
		t.Errorf("schema_migrations = %q, %v", names, err)
	}
}

func TestMigrateSteps(t *testing.T) {
	s := emptyStore(t)
	ctx := t.Context()
	v1 := fstest.MapFS{"0001_a.sql": {Data: []byte("CREATE TABLE a (x int); CREATE TABLE b (y int);")}}
	v2 := fstest.MapFS{
		"0001_a.sql": v1["0001_a.sql"],
		"0002_b.sql": {Data: []byte("INSERT INTO a VALUES (1);")},
		"0003_c.sql": {Data: []byte("INSERT INTO a VALUES (2); SELECT * FROM missing;")},
	}

	// Concurrent calls wait for each other: the migration runs once.
	var wg sync.WaitGroup
	results := make([][]string, 4)
	for i := range results {
		wg.Go(func() {
			var err error
			if results[i], err = Migrate(ctx, s.Pool(), v1); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	total := 0
	for _, r := range results {
		total += len(r)
	}
	if total != 1 {
		t.Errorf("4 concurrent Migrate applied %d migrations in total, want 1", total)
	}

	applied, err := Migrate(ctx, s.Pool(), v2)
	if err == nil || !slices.Equal(applied, []string{"0002_b.sql"}) {
		t.Fatalf("Migrate with a failing 0003 = %q, %v; want [0002_b.sql] and an error", applied, err)
	}
	var count int
	if err := s.Pool().QueryRow(ctx, "SELECT count(*) FROM a").Scan(&count); err != nil || count != 1 {
		t.Errorf("rows in a = %d, %v; want 1 (0003 rolled back)", count, err)
	}

	if _, err := Migrate(ctx, s.Pool(), v1); !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("Migrate with fewer files: err = %v, want ErrSchemaTooNew", err)
	}
}
