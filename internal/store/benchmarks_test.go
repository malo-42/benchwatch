package store

import (
	"slices"
	"testing"
	"time"
)

// The history of a benchmark follows the commits, not the measurements: a
// base is recorded after its head, and a commit is measured again as the
// base of the next push.
func TestBenchmarkHistory(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	day := func(d int) *time.Time { return new(time.Date(2026, 12, d, 10, 0, 0, 0, time.UTC)) }
	record := func(commit byte, committed *time.Time, ns float64) Run {
		t.Helper()
		run, err := s.RecordRun(ctx, RecordRunParams{RepositoryID: repo.ID, CommitSHA: sha(commit), StartedAt: new(time.Now()), CommittedAt: committed})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.InsertSamples(ctx, []InsertSamplesParams{
			{RunID: run.ID, Package: "example.com/kv", Benchmark: "Parse-4", Iteration: 0, NsPerOp: ns},
			{RunID: run.ID, Package: "example.com/kv", Benchmark: "Parse-4", Iteration: 1, NsPerOp: ns},
		}); err != nil {
			t.Fatal(err)
		}
		return run
	}
	// Push a→b, then push b→c: each push measures its head, then records
	// its base.
	record('b', day(11), 20)
	a := record('a', day(10), 10)
	c := record('c', day(12), 30)
	b := record('b', day(11), 21) // b again, as the base of c
	// The head of a pull request is not part of the history.
	pr, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('d'), BaseSHA: new(sha('c')), PRNumber: new(int32(1))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, FinishRunParams{ID: pr.ID, Status: "done"}); err != nil {
		t.Fatal(err)
	}

	history := func(max int32, before *BenchmarkHistoryRow) []int64 {
		t.Helper()
		p := BenchmarkHistoryParams{RepositoryID: repo.ID, Package: "example.com/kv", Benchmark: "Parse-4", MaxRows: max}
		if before != nil {
			p.BeforeAt, p.BeforeID = &before.SortedAt, &before.RunID
		}
		rows, err := s.BenchmarkHistory(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.RunID
			if want := r.MeasuredAt; r.CommittedAt != nil && !r.SortedAt.Equal(*r.CommittedAt) || r.CommittedAt == nil && !r.SortedAt.Equal(want) {
				t.Errorf("run %d: committed %v, measured %v, sorted %v", r.RunID, r.CommittedAt, r.MeasuredAt, r.SortedAt)
			}
		}
		return ids
	}
	if got, want := history(10, nil), []int64{c.ID, b.ID, a.ID}; !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v: newest commit first, one run per commit, the latest", got, want)
	}
	first, err := s.BenchmarkHistory(ctx, BenchmarkHistoryParams{RepositoryID: repo.ID, Package: "example.com/kv", Benchmark: "Parse-4", MaxRows: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("first page: %v, %v", first, err)
	}
	if got := history(10, &first[1]); !slices.Equal(got, []int64{a.ID}) {
		t.Errorf("after the cursor: %v, want [%d]", got, a.ID)
	}

	latest, err := s.ListBenchmarks(ctx, repo.ID)
	if err != nil || len(latest) != 1 || latest[0].RunID != c.ID || !latest[0].CommittedAt.Equal(*day(12)) {
		t.Errorf("latest = %+v, %v; want run %d, of the newest commit", latest, err, c.ID)
	}

	// A run without a commit date (measured before the dates were kept)
	// takes the date of its measurement.
	legacy := record('e', nil, 40)
	if got := history(10, nil); len(got) != 4 || got[0] != legacy.ID {
		t.Errorf("history with a run without date = %v, want %d first", got, legacy.ID)
	}

	// The worker gives the date of the commit when the run starts.
	run, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('f'), BaseSHA: new(sha('e'))})
	if err != nil {
		t.Fatal(err)
	}
	run, err = s.StartRun(ctx, StartRunParams{ID: run.ID, GoVersion: "go1.27.4", CommittedAt: day(13)})
	if err != nil || run.CommittedAt == nil || !run.CommittedAt.Equal(*day(13)) {
		t.Errorf("started run: committed %v, %v", run.CommittedAt, err)
	}
}
