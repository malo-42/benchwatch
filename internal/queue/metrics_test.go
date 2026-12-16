package queue

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

func TestCollector(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	for range 2 {
		enqueue(t, s, KindMeasure, 3)
	}
	later := time.Now().Add(time.Hour)
	if _, err := s.EnqueueJob(ctx, store.EnqueueJobParams{Kind: KindMeasure, Payload: []byte("{}"), RunAfter: &later}); err != nil {
		t.Fatal(err)
	}
	enqueue(t, s, KindPublish, 3)
	enqueue(t, s, KindPublish, 3)
	q := New(s.Queries, "w")
	running, ok, err := q.Claim(ctx, KindPublish)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	done, ok, err := q.Claim(ctx, KindPublish)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := q.Complete(ctx, done); err != nil {
		t.Fatal(err)
	}
	// The oldest ready measure job has waited a minute.
	if _, err := s.Pool().Exec(ctx, "UPDATE jobs SET run_after = now() - interval '1 minute' WHERE id = (SELECT min(id) FROM jobs)"); err != nil {
		t.Fatal(err)
	}

	c := NewCollector(s.Queries, KindMeasure, KindPublish, KindApprove)
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	want := `
# HELP benchwatch_queue_jobs Jobs in the queue that are not finished, by kind and state: ready, delayed (waiting to be retried) or running.
# TYPE benchwatch_queue_jobs gauge
benchwatch_queue_jobs{kind="approve",state="delayed"} 0
benchwatch_queue_jobs{kind="approve",state="ready"} 0
benchwatch_queue_jobs{kind="approve",state="running"} 0
benchwatch_queue_jobs{kind="measure",state="delayed"} 1
benchwatch_queue_jobs{kind="measure",state="ready"} 2
benchwatch_queue_jobs{kind="measure",state="running"} 0
benchwatch_queue_jobs{kind="publish",state="delayed"} 0
benchwatch_queue_jobs{kind="publish",state="ready"} 0
benchwatch_queue_jobs{kind="publish",state="running"} 1
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want), "benchwatch_queue_jobs"); err != nil {
		t.Error(err)
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	oldest := make(map[string]float64)
	for _, mf := range families {
		if mf.GetName() == "benchwatch_queue_oldest_ready_seconds" {
			for _, m := range mf.GetMetric() {
				oldest[m.GetLabel()[0].GetValue()] = m.GetGauge().GetValue()
			}
		}
	}
	if o := oldest[KindMeasure]; o < 59 || o > 120 {
		t.Errorf("oldest ready measure job waited %vs, want about 60", o)
	}
	if o, ok := oldest[KindPublish]; !ok || o != 0 {
		t.Errorf("oldest ready publish job: %v, %v; want 0 (none ready)", o, ok)
	}
	if running.Kind != KindPublish {
		t.Fatalf("claimed %+v", running)
	}

	// A kind that only the database knows is reported too.
	enqueue(t, s, "cleanup", 3)
	if n := testutil.CollectAndCount(c, "benchwatch_queue_jobs"); n != 12 {
		t.Errorf("%d series, want 12 with the unknown kind", n)
	}
}

func TestCollectorError(t *testing.T) {
	c := NewCollector(nil, KindMeasure).(*collector)
	c.stats = func(context.Context) ([]store.JobStatsRow, error) { return nil, errors.New("database unreachable") }
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)
	if _, err := reg.Gather(); err == nil || !strings.Contains(err.Error(), "database unreachable") {
		t.Errorf("Gather = %v, want the error of the database", err)
	}
}
