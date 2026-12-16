package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

func TestParseRunEvent(t *testing.T) {
	for _, tc := range []struct {
		payload string
		want    store.RunEvent
		err     bool
	}{
		{`{"run_id": 3, "repository_id": 1, "status": "running"}`, store.RunEvent{RunID: 3, RepositoryID: 1, Status: "running"}, false},
		{`{"run_id": 3, "phase": "measuring", "round": 2, "rounds": 10}`, store.RunEvent{RunID: 3, Phase: store.PhaseMeasuring, Round: 2, Rounds: 10}, false},
		{`{"run_id": 0}`, store.RunEvent{}, true},
		{`{"status": "done"}`, store.RunEvent{}, true},
		{`not json`, store.RunEvent{}, true},
	} {
		got, err := store.ParseRunEvent(tc.payload)
		if tc.err {
			if !errors.Is(err, store.ErrBadEvent) {
				t.Errorf("ParseRunEvent(%s): err %v, want ErrBadEvent", tc.payload, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("ParseRunEvent(%s) = %+v, %v; want %+v", tc.payload, got, err, tc.want)
		}
	}
}

// listen starts a listener on run_events and returns the channel of the
// events it receives.
func listen(t *testing.T, s *store.Store) <-chan store.RunEvent {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	events, ready, done := make(chan store.RunEvent, 32), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- s.Listen(ctx, store.RunEventsChannel, func() { close(ready) }, func(payload string) {
			ev, err := store.ParseRunEvent(payload)
			if err != nil {
				t.Errorf("payload %q: %v", payload, err)
			}
			events <- ev
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Listen returned %v, want context.Canceled", err)
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Listen: %v", err)
	}
	return events
}

func next(t *testing.T, events <-chan store.RunEvent) store.RunEvent {
	t.Helper()
	select {
	case ev := <-events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
		return store.RunEvent{}
	}
}

func TestRunEvents(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	events := listen(t, s)
	repo, err := s.UpsertRepository(ctx, store.UpsertRepositoryParams{GitHubID: 1, Owner: "o", Name: "r", InstallationID: 1, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	base := strings.Repeat("a", 40)
	run, err := s.CreateRun(ctx, store.CreateRunParams{RepositoryID: repo.ID, CommitSHA: strings.Repeat("b", 40), BaseSHA: &base})
	if err != nil {
		t.Fatal(err)
	}
	if ev := next(t, events); ev != (store.RunEvent{RunID: run.ID, RepositoryID: repo.ID, Status: "queued"}) {
		t.Errorf("new run: %+v", ev)
	}

	// The worker's progress, then a change of status; a change that keeps
	// the status sends nothing.
	if err := s.SendRunEvent(ctx, store.RunEvent{RunID: run.ID, Phase: store.PhaseFetching}); err != nil {
		t.Fatal(err)
	}
	if ev := next(t, events); ev.Phase != store.PhaseFetching || ev.Status != "" {
		t.Errorf("progress: %+v", ev)
	}
	if _, err := s.StartRun(ctx, store.StartRunParams{ID: run.ID, GoVersion: "go1.27.4"}); err != nil {
		t.Fatal(err)
	}
	if ev := next(t, events); ev.Status != "running" {
		t.Errorf("started: %+v", ev)
	}
	if _, err := s.Pool().Exec(ctx, "UPDATE runs SET go_version = 'go1.27.5' WHERE id = $1", run.ID); err != nil {
		t.Fatal(err)
	}

	// In a rolled back transaction, nothing is sent.
	errRollback := errors.New("rollback")
	err = s.Tx(ctx, func(q *store.Queries) error {
		if _, err := q.FinishRun(ctx, store.FinishRunParams{ID: run.ID, Status: "failed", Error: "boom"}); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	if _, err := s.FinishRun(ctx, store.FinishRunParams{ID: run.ID, Status: "done"}); err != nil {
		t.Fatal(err)
	}
	if ev := next(t, events); ev.Status != "done" {
		t.Errorf("after the update of go_version and a rollback: %+v, want done", ev)
	}
	select {
	case ev := <-events:
		t.Errorf("unexpected event %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}
