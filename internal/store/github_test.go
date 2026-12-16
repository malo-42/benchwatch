package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestWaitingRuns(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	base, pr := sha('b'), int32(4)

	run, err := s.CreateWaitingRun(ctx, CreateWaitingRunParams{RepositoryID: repo.ID, CommitSHA: sha('a'), BaseSHA: &base, PRNumber: &pr})
	if err != nil || run.Status != "waiting" || run.StartedAt != nil {
		t.Fatalf("CreateWaitingRun = %+v, %v", run, err)
	}
	if _, err := s.StartRun(ctx, StartRunParams{ID: run.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("StartRun of a waiting run: err = %v, want ErrNotFound", err)
	}
	run, err = s.ApproveRun(ctx, run.ID)
	if err != nil || run.Status != "queued" {
		t.Fatalf("ApproveRun = %+v, %v", run, err)
	}
	if _, err := s.ApproveRun(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("ApproveRun twice: err = %v, want ErrNotFound", err)
	}

	mergeBase := sha('e')
	run, err = s.StartRun(ctx, StartRunParams{ID: run.ID, GoVersion: "go1.27.4", BaseSHA: &mergeBase})
	if err != nil || *run.BaseSHA != mergeBase {
		t.Errorf("StartRun with a merge base = %+v, %v", run, err)
	}
	other, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('c'), BaseSHA: &base})
	if err != nil {
		t.Fatal(err)
	}
	if other, err = s.StartRun(ctx, StartRunParams{ID: other.ID}); err != nil || *other.BaseSHA != base {
		t.Errorf("StartRun without a merge base = %+v, %v; want the base kept", other, err)
	}
}

func TestFindAndCancelRuns(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	base, pr, otherPR := sha('b'), int32(4), int32(5)
	create := func(commit byte, pr *int32, waiting bool) Run {
		t.Helper()
		var run Run
		var err error
		if waiting {
			run, err = s.CreateWaitingRun(ctx, CreateWaitingRunParams{RepositoryID: repo.ID, CommitSHA: sha(commit), BaseSHA: &base, PRNumber: pr})
		} else {
			run, err = s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha(commit), BaseSHA: &base, PRNumber: pr})
		}
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	first := create('1', &pr, true)
	second := create('2', &pr, false)
	running := create('3', &pr, false)
	if _, err := s.StartRun(ctx, StartRunParams{ID: running.ID}); err != nil {
		t.Fatal(err)
	}
	keep := create('4', &pr, false)
	elsewhere := create('1', &otherPR, false)
	push := create('1', nil, false)

	if got, err := s.FindRun(ctx, FindRunParams{RepositoryID: repo.ID, CommitSHA: sha('1'), PRNumber: &pr}); err != nil || got.ID != first.ID {
		t.Errorf("FindRun(pr 4) = %d, %v; want %d", got.ID, err, first.ID)
	}
	if got, err := s.FindRun(ctx, FindRunParams{RepositoryID: repo.ID, CommitSHA: sha('1')}); err != nil || got.ID != push.ID {
		t.Errorf("FindRun(no pr) = %d, %v; want %d", got.ID, err, push.ID)
	}

	ids, err := s.CancelRuns(ctx, CancelRunsParams{RepositoryID: repo.ID, PRNumber: &pr, Keep: keep.ID, Reason: "superseded"})
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, []int64{first.ID, second.ID}) {
		t.Fatalf("CancelRuns = %v, %v; want [%d %d]", ids, err, first.ID, second.ID)
	}
	for id, want := range map[int64]string{
		first.ID: "cancelled", second.ID: "cancelled", running.ID: "running", keep.ID: "queued", elsewhere.ID: "queued", push.ID: "queued",
	} {
		run, err := s.GetRun(ctx, id)
		if err != nil || run.Status != want {
			t.Errorf("run %d: status %q, %v; want %q", id, run.Status, err, want)
		}
		if want == "cancelled" && (run.StartedAt != nil || run.FinishedAt == nil || run.Error != "superseded") {
			t.Errorf("cancelled run = %+v", run)
		}
	}
	if _, err := s.FindRun(ctx, FindRunParams{RepositoryID: repo.ID, CommitSHA: sha('1'), PRNumber: &pr}); !errors.Is(err, ErrNotFound) {
		t.Errorf("FindRun of a cancelled run: err = %v, want ErrNotFound", err)
	}
	if ids, err := s.CancelRuns(ctx, CancelRunsParams{RepositoryID: repo.ID, PRNumber: &pr, Reason: "closed"}); err != nil || len(ids) != 1 || ids[0] != keep.ID {
		t.Errorf("CancelRuns(keep 0) = %v, %v; want [%d]", ids, err, keep.ID)
	}

	// The constraints: a cancelled run never started.
	_, err = s.Pool().Exec(ctx, "UPDATE runs SET started_at = now() WHERE id = $1", first.ID)
	if pgCode(err) != "23514" {
		t.Errorf("cancelled run with a start date: err = %v, want a check violation", err)
	}
}

func TestHasNewerDoneRun(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	pr := int32(4)
	var runs []Run
	for _, c := range []byte("123") {
		run, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha(c), PRNumber: &pr})
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	if _, err := s.FinishRun(ctx, FinishRunParams{ID: runs[1].ID, Status: "done"}); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false, false} {
		got, err := s.HasNewerDoneRun(ctx, HasNewerDoneRunParams{RepositoryID: repo.ID, PRNumber: &pr, ID: runs[i].ID})
		if err != nil || got != want {
			t.Errorf("HasNewerDoneRun(run %d) = %v, %v; want %v", i, got, err, want)
		}
	}
}

func TestInstalledRepositories(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	known, err := s.UpsertRepository(ctx, UpsertRepositoryParams{GitHubID: 7, Owner: "acme", Name: "parser", InstallationID: 1, DefaultBranch: "develop"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateRepositorySettings(ctx, UpdateRepositorySettingsParams{ID: known.ID, Settings: Settings{Count: 12}}); err != nil {
		t.Fatal(err)
	}

	renamed, err := s.AddInstalledRepository(ctx, AddInstalledRepositoryParams{GitHubID: 7, Owner: "acme", Name: "fastparser", InstallationID: 2})
	if err != nil || renamed.ID != known.ID || renamed.Name != "fastparser" || renamed.InstallationID != 2 ||
		renamed.DefaultBranch != "develop" || renamed.Settings.Count != 12 {
		t.Errorf("AddInstalledRepository of a known repository = %+v, %v", renamed, err)
	}
	added, err := s.AddInstalledRepository(ctx, AddInstalledRepositoryParams{GitHubID: 8, Owner: "acme", Name: "router", InstallationID: 2})
	if err != nil || added.DefaultBranch != "main" {
		t.Errorf("AddInstalledRepository of a new repository = %+v, %v", added, err)
	}

	list, err := s.ListRepositoriesByGitHubIDs(ctx, []int64{8, 7, 99})
	if err != nil || len(list) != 2 || list[0].GitHubID != 7 || list[1].GitHubID != 8 {
		t.Errorf("ListRepositoriesByGitHubIDs = %+v, %v", list, err)
	}
	if n, err := s.DeleteRepositoryByGitHubID(ctx, 8); err != nil || n != 1 {
		t.Errorf("DeleteRepositoryByGitHubID = %d, %v", n, err)
	}
	if n, err := s.DeleteRepositoryByGitHubID(ctx, 8); err != nil || n != 0 {
		t.Errorf("DeleteRepositoryByGitHubID twice = %d, %v", n, err)
	}
}

func TestDeleteUserAccess(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	u, err := s.UpsertUser(ctx, UpsertUserParams{GitHubID: 77, Login: "malo"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range int64(2) {
		repo := newRepo(t, s, i+1)
		if err := s.SetRepositoryAccess(ctx, SetRepositoryAccessParams{UserID: u.ID, RepositoryID: repo.ID, Permission: "read"}); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.DeleteUserAccess(ctx, u.ID); err != nil || n != 2 {
		t.Errorf("DeleteUserAccess = %d, %v; want 2", n, err)
	}
}

func TestGitHubChecks(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	run, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('a')})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetGitHubCheck(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetGitHubCheck before any publication: err = %v", err)
	}
	digest := make([]byte, 32)
	for i, id := range []int64{41, 42} {
		digest[0] = byte(i)
		if err := s.SaveGitHubCheck(ctx, SaveGitHubCheckParams{RunID: run.ID, CheckRunID: id, Digest: digest}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.GetGitHubCheck(ctx, run.ID)
	if err != nil || got.CheckRunID != 42 || got.Digest[0] != 1 {
		t.Errorf("GetGitHubCheck = %+v, %v", got, err)
	}
	if err := s.SaveGitHubCheck(ctx, SaveGitHubCheckParams{RunID: run.ID, CheckRunID: 1, Digest: []byte{1}}); pgCode(err) != "23514" {
		t.Errorf("short digest: err = %v, want a check violation", err)
	}
}

func TestLockPublication(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.Tx(ctx, func(q *Queries) error {
			if err := q.LockPublication(ctx, "run:12"); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	// Another key is not blocked; the same key waits for the transaction.
	if err := s.Tx(ctx, func(q *Queries) error { return q.LockPublication(ctx, "run:13") }); err != nil {
		t.Fatalf("lock of another key: %v", err)
	}
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	err := s.Tx(short, func(q *Queries) error { return q.LockPublication(short, "run:12") })
	if err == nil {
		t.Fatal("the same key was locked twice at once")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := s.Tx(ctx, func(q *Queries) error { return q.LockPublication(ctx, "run:12") }); err != nil {
		t.Errorf("lock after the first transaction ended: %v", err)
	}
}

func TestListRunFindings(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	var runs [3]Run
	for i, c := range []byte("bcd") {
		run, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha(c)})
		if err != nil {
			t.Fatal(err)
		}
		runs[i] = run
	}
	comparison := func(head Run, bench string, scores ...float64) {
		t.Helper()
		var fs []InsertFindingsParams
		for _, sc := range scores {
			fs = append(fs, InsertFindingsParams{Kind: "compiler", Function: "F", Detail: bench, Score: sc})
		}
		_, err := s.SaveComparison(ctx, CreateComparisonParams{
			HeadRunID: head.ID, BaseRunID: runs[0].ID, Package: "p", Benchmark: bench, Unit: "ns/op", Verdict: "regression",
		}, fs)
		if err != nil {
			t.Fatal(err)
		}
	}
	comparison(runs[1], "A", 0.2, 0.9)
	comparison(runs[1], "B", 0.5)
	comparison(runs[2], "C", 1)
	got, err := s.ListRunFindings(ctx, runs[1].ID)
	if err != nil || len(got) != 3 {
		t.Fatalf("ListRunFindings = %+v, %v", got, err)
	}
	if got[0].Score != 0.9 || got[1].Score != 0.2 || got[2].Detail != "B" {
		t.Errorf("order = %+v", got)
	}
}
