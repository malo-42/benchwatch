package queue

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

func TestBackoff(t *testing.T) {
	want := map[int]time.Duration{0: 10 * time.Second, 1: 10 * time.Second, 2: 20 * time.Second,
		3: 40 * time.Second, 6: 320 * time.Second, 7: 10 * time.Minute, 50: 10 * time.Minute}
	for attempt, d := range want {
		if got := Backoff(attempt); got != d {
			t.Errorf("Backoff(%d) = %v, want %v", attempt, got, d)
		}
	}
}

func TestErrorText(t *testing.T) {
	if errorText(nil) != "" || errorText(errors.New("short")) != "short" {
		t.Error("errorText of nil or a short error changed it")
	}
	long := errorText(errors.New(strings.Repeat("é", 5000)))
	if len(long) > maxErrorLen || !utf8.ValidString(long) || !strings.HasSuffix(long, "…") {
		t.Errorf("errorText of a long error: %d bytes, valid %v", len(long), utf8.ValidString(long))
	}
	if !errors.Is(Permanent(errors.New("x")), ErrPermanent) {
		t.Error("Permanent does not wrap ErrPermanent")
	}
}

func enqueue(t *testing.T, s *store.Store, kind string, maxAttempts int32) store.Job {
	t.Helper()
	job, err := s.EnqueueJob(t.Context(), store.EnqueueJobParams{Kind: kind, Payload: []byte(`{}`), MaxAttempts: &maxAttempts})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func job(t *testing.T, s *store.Store, id int64) store.Job {
	t.Helper()
	j, err := s.GetJob(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestQueue(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	a, b := New(s.Queries, "a"), New(s.Queries, "b")

	queued, err := Enqueue(ctx, s.Queries, "measure", map[string]int64{"run_id": 7})
	var payload struct {
		RunID int64 `json:"run_id"`
	}
	if err == nil {
		err = json.Unmarshal(queued.Payload, &payload)
	}
	if err != nil || payload.RunID != 7 || queued.Status != "queued" {
		t.Fatalf("Enqueue = %+v, %v", queued, err)
	}
	if _, ok, err := a.Claim(ctx, "report"); ok || err != nil {
		t.Errorf("Claim of another kind: ok %v, %v", ok, err)
	}
	got, ok, err := a.Claim(ctx, "report", "measure")
	if !ok || err != nil || got.ID != queued.ID || got.Attempts != 1 || *got.LockedBy != "a" {
		t.Fatalf("Claim = %+v, %v, %v", got, ok, err)
	}
	if _, ok, _ := b.Claim(ctx, "measure"); ok {
		t.Error("a claimed job was claimed again")
	}
	if err := b.Complete(ctx, got); !errors.Is(err, ErrLost) {
		t.Errorf("Complete by another worker: err = %v, want ErrLost", err)
	}
	if err := a.Touch(ctx, got); err != nil {
		t.Error(err)
	}

	if err := a.Retry(ctx, got, time.Hour, errors.New("flaky")); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, got.ID); j.Status != "queued" || j.LastError != "flaky" || time.Until(j.RunAfter) < 59*time.Minute {
		t.Errorf("after Retry = %+v", j)
	}
	if _, ok, _ := a.Claim(ctx, "measure"); ok {
		t.Error("a job delayed by an hour was claimed")
	}

	second := enqueue(t, s, "measure", 3)
	got, _, _ = a.Claim(ctx, "measure")
	if got.ID != second.ID {
		t.Fatalf("Claim took %d, want %d", got.ID, second.ID)
	}
	if err := a.Release(ctx, got); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, got.ID); j.Status != "queued" || j.Attempts != 0 {
		t.Errorf("after Release = %+v, want queued with 0 attempts", j)
	}
	got, _, _ = a.Claim(ctx, "measure")
	if err := a.Fail(ctx, got, errors.New("broken")); err != nil {
		t.Fatal(err)
	}
	if j := job(t, s, got.ID); j.Status != "failed" || j.LastError != "broken" || j.LockedBy != nil {
		t.Errorf("after Fail = %+v", j)
	}
}

func TestRequeueStale(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	dead := New(s.Queries, "dead")
	retry, last := enqueue(t, s, "measure", 3), enqueue(t, s, "measure", 1)
	for range 2 {
		if _, _, err := dead.Claim(ctx, "measure"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Pool().Exec(ctx, "UPDATE jobs SET locked_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	n, err := dead.RequeueStale(ctx, time.Minute)
	if err != nil || n != 2 {
		t.Fatalf("RequeueStale = %d, %v; want 2", n, err)
	}
	if j := job(t, s, retry.ID); j.Status != "queued" || !strings.Contains(j.LastError, "worker dead stopped responding") {
		t.Errorf("job with attempts left = %+v", j)
	}
	if j := job(t, s, last.ID); j.Status != "failed" {
		t.Errorf("job without attempts left = %+v", j)
	}
}

// runPool runs p in the background and returns a function that stops it
// and waits for Run to return.
func runPool(t *testing.T, p *Pool) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Run did not return after cancel")
		}
	}
}

// waitFor polls cond every 20ms for up to 10s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timeout waiting for %s", what)
}

func countStatus(t *testing.T, s *store.Store, status string) int {
	t.Helper()
	var n int
	if err := s.Pool().QueryRow(context.Background(), "SELECT count(*) FROM jobs WHERE status = $1", status).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPoolRunsEachJobOnce(t *testing.T) {
	s := storetest.New(t)
	var mu sync.Mutex
	runs := make(map[int64]int)
	var active, maxActive atomic.Int32
	p := &Pool{
		Queue: New(s.Queries, "w"), DB: s.Pool(), Kinds: []string{"measure"}, Workers: 4,
		Handler: func(ctx context.Context, job store.Job) error {
			n := active.Add(1)
			defer active.Add(-1)
			for m := maxActive.Load(); n > m && !maxActive.CompareAndSwap(m, n); m = maxActive.Load() {
			}
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			runs[job.ID]++
			mu.Unlock()
			return nil
		},
	}
	for range 30 {
		enqueue(t, s, "measure", 3)
	}
	enqueue(t, s, "other", 3)
	stop := runPool(t, p)
	waitFor(t, "30 jobs done", func() bool { return countStatus(t, s, "done") == 30 })
	stop()

	mu.Lock()
	defer mu.Unlock()
	if len(runs) != 30 {
		t.Errorf("%d jobs ran, want 30", len(runs))
	}
	for id, n := range runs {
		if n != 1 {
			t.Errorf("job %d ran %d times", id, n)
		}
	}
	if m := maxActive.Load(); m < 2 || m > 4 {
		t.Errorf("at most %d jobs ran at the same time, want between 2 and 4", m)
	}
	if countStatus(t, s, "queued") != 1 {
		t.Error("the job of another kind was taken")
	}
}

func TestPoolWakesOnNotify(t *testing.T) {
	s := storetest.New(t)
	ran := make(chan time.Time, 1)
	p := &Pool{
		Queue: New(s.Queries, "w"), DB: s.Pool(), Kinds: []string{"measure"}, Poll: time.Hour,
		Handler: func(context.Context, store.Job) error { ran <- time.Now(); return nil },
	}
	stop := runPool(t, p)
	defer stop()
	time.Sleep(300 * time.Millisecond) // the workers are now waiting
	queued := time.Now()
	if _, err := Enqueue(t.Context(), s.Queries, "measure", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case at := <-ran:
		if d := at.Sub(queued); d > 2*time.Second {
			t.Errorf("job started %v after it was queued", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the job did not run: NOTIFY did not wake the pool")
	}
}

func TestPoolFailures(t *testing.T) {
	s := storetest.New(t)
	flaky, permanent, panicky := enqueue(t, s, "flaky", 2), enqueue(t, s, "permanent", 5), enqueue(t, s, "panic", 1)
	var flakyRuns atomic.Int32
	m := NewMetrics(prometheus.NewPedanticRegistry())
	p := &Pool{
		Queue: New(s.Queries, "w"), DB: s.Pool(), Kinds: []string{"flaky", "permanent", "panic"}, Metrics: m,
		Backoff: func(int) time.Duration { return 0 },
		Handler: func(ctx context.Context, job store.Job) error {
			switch job.Kind {
			case "flaky":
				flakyRuns.Add(1)
				return errors.New("network down")
			case "permanent":
				return Permanent(errors.New("build failed"))
			}
			panic("boom")
		},
	}
	stop := runPool(t, p)
	waitFor(t, "3 jobs failed", func() bool { return countStatus(t, s, "failed") == 3 })
	stop()

	if j := job(t, s, flaky.ID); j.Attempts != 2 || flakyRuns.Load() != 2 || j.LastError != "network down" {
		t.Errorf("flaky job = %+v after %d runs, want 2 attempts", j, flakyRuns.Load())
	}
	if j := job(t, s, permanent.ID); j.Attempts != 1 || !strings.Contains(j.LastError, "build failed") {
		t.Errorf("permanent failure = %+v, want 1 attempt", j)
	}
	if j := job(t, s, panicky.ID); !strings.Contains(j.LastError, "handler panicked: boom") {
		t.Errorf("panicking job = %+v", j)
	}
	checkJobs(t, m, map[[2]string]float64{
		{"flaky", OutcomeRetried}: 1, {"flaky", OutcomeFailed}: 1, {"permanent", OutcomeFailed}: 1, {"panic", OutcomeFailed}: 1,
		{"flaky", OutcomeDone}: 0,
	})
	if n := testutil.CollectAndCount(m.duration); n != 3 {
		t.Errorf("durations of %d kinds, want 3", n)
	}
}

// checkJobs checks benchwatch_jobs_total for each {kind, outcome}, and
// that no job is left running.
func checkJobs(t *testing.T, m *Metrics, want map[[2]string]float64) {
	t.Helper()
	for k, n := range want {
		if got := testutil.ToFloat64(m.jobs.WithLabelValues(k[0], k[1])); got != n {
			t.Errorf("jobs_total{kind=%q, outcome=%q} = %v, want %v", k[0], k[1], got, n)
		}
		if got := testutil.ToFloat64(m.running.WithLabelValues(k[0])); got != 0 {
			t.Errorf("jobs_running{kind=%q} = %v after the pool stopped", k[0], got)
		}
	}
}

func TestPoolShutdown(t *testing.T) {
	s := storetest.New(t)
	quick, stuck := enqueue(t, s, "quick", 3), enqueue(t, s, "stuck", 3)
	started := make(chan struct{}, 2)
	m := NewMetrics(prometheus.NewRegistry())
	p := &Pool{
		Queue: New(s.Queries, "w"), DB: s.Pool(), Kinds: []string{"quick", "stuck"}, Workers: 2, Metrics: m,
		Grace: 300 * time.Millisecond,
		Handler: func(ctx context.Context, job store.Job) error {
			started <- struct{}{}
			if job.Kind == "quick" {
				time.Sleep(100 * time.Millisecond) // finishes within the grace period
				return ctx.Err()
			}
			<-ctx.Done() // only stops when cancelled
			return ctx.Err()
		},
	}
	stop := runPool(t, p)
	<-started
	<-started
	begin := time.Now()
	stop()
	if d := time.Since(begin); d < 300*time.Millisecond || d > 3*time.Second {
		t.Errorf("Run returned %v after cancel, want about the grace period", d)
	}
	if j := job(t, s, quick.ID); j.Status != "done" {
		t.Errorf("job finished within the grace period = %+v, want done", j)
	}
	if j := job(t, s, stuck.ID); j.Status != "queued" || j.Attempts != 0 || j.LockedBy != nil {
		t.Errorf("job cancelled by the shutdown = %+v, want queued with 0 attempts", j)
	}
	checkJobs(t, m, map[[2]string]float64{{"quick", OutcomeDone}: 1, {"stuck", OutcomeReleased}: 1})
}

func TestPoolLosesStaleJob(t *testing.T) {
	s := storetest.New(t)
	lost := enqueue(t, s, "slow", 3)
	cancelled := make(chan error, 1)
	m := NewMetrics(prometheus.NewRegistry())
	p := &Pool{
		Queue: New(s.Queries, "w"), DB: s.Pool(), Kinds: []string{"slow"}, Heartbeat: 50 * time.Millisecond, Metrics: m,
		Handler: func(ctx context.Context, job store.Job) error {
			// Another worker takes the job over while this one runs it.
			if _, err := s.Pool().Exec(context.Background(), "UPDATE jobs SET locked_by = 'other' WHERE id = $1", job.ID); err != nil {
				return err
			}
			<-ctx.Done()
			cancelled <- context.Cause(ctx)
			return ctx.Err()
		},
	}
	stop := runPool(t, p)
	defer stop()
	select {
	case cause := <-cancelled:
		if !errors.Is(cause, ErrLost) {
			t.Errorf("handler cancelled with %v, want ErrLost", cause)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler of a lost job was not cancelled")
	}
	waitFor(t, "job left to the other worker", func() bool {
		j := job(t, s, lost.ID)
		return j.Status == "running" && *j.LockedBy == "other"
	})
	waitFor(t, "lost job counted", func() bool {
		return testutil.ToFloat64(m.jobs.WithLabelValues("slow", OutcomeLost)) == 1
	})
}

func TestPublish(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	if err := Publish(ctx, s.Queries, 12); err != nil {
		t.Fatal(err)
	}
	q := New(s.Queries, "w1")
	job, ok, err := q.Claim(ctx, KindPublish)
	if err != nil || !ok {
		t.Fatalf("Claim = %v, %v", ok, err)
	}
	var p PublishPayload
	if err := json.Unmarshal(job.Payload, &p); err != nil || p.RunID != 12 || job.MaxAttempts != publishAttempts {
		t.Errorf("job = %+v, payload %+v, %v", job, p, err)
	}
}
