package queue

import (
	"context"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/malo-42/benchwatch/internal/store"
)

// Outcomes of a job: the outcome label of benchwatch_jobs_total.
const (
	OutcomeDone     = "done"     // completed
	OutcomeRetried  = "retried"  // failed, will be tried again
	OutcomeFailed   = "failed"   // failed for good
	OutcomeReleased = "released" // given back to the queue by a shutdown
	OutcomeLost     = "lost"     // taken over by another worker
)

// States of the jobs that are not finished: the state label of
// benchwatch_queue_jobs.
var states = []string{"ready", "delayed", "running"}

// statsTimeout bounds the query of the queue at each scrape.
const statsTimeout = 2 * time.Second

// Metrics are the Prometheus metrics of the jobs that the pools of a
// process run. Create them once with NewMetrics and give them to every
// Pool of the process. A nil *Metrics records nothing.
type Metrics struct {
	jobs     *prometheus.CounterVec   // benchwatch_jobs_total{kind, outcome}
	duration *prometheus.HistogramVec // benchwatch_job_duration_seconds{kind}
	running  *prometheus.GaugeVec     // benchwatch_jobs_running{kind}
}

// NewMetrics creates the metrics of the jobs and registers them in reg.
func NewMetrics(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		jobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "benchwatch_jobs_total",
			Help: "Jobs run by this process, by kind and outcome (done, retried, failed, released, lost).",
		}, []string{"kind", "outcome"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name: "benchwatch_job_duration_seconds",
			Help: "Time taken by a job, by kind, whatever its outcome.",
			// From a call to GitHub to a long measurement.
			Buckets: prometheus.ExponentialBucketsRange(0.1, 3600, 12),
		}, []string{"kind"}),
		running: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "benchwatch_jobs_running",
			Help: "Jobs running in this process, by kind.",
		}, []string{"kind"}),
	}
	reg.MustRegister(m.jobs, m.duration, m.running)
	return m
}

// start records a job that starts and returns the function that records
// its end.
func (m *Metrics) start(kind string) (end func(outcome string, elapsed time.Duration)) {
	if m == nil {
		return func(string, time.Duration) {}
	}
	m.running.WithLabelValues(kind).Inc()
	return func(outcome string, elapsed time.Duration) {
		m.running.WithLabelValues(kind).Dec()
		m.duration.WithLabelValues(kind).Observe(elapsed.Seconds())
		// Last: a scrape that sees the job counted sees its duration too.
		m.jobs.WithLabelValues(kind, outcome).Inc()
	}
}

// NewCollector returns a collector of the jobs that are not finished, read
// from the database at each scrape, for every worker at once:
//
//	benchwatch_queue_jobs{kind, state}            ready, delayed or running
//	benchwatch_queue_oldest_ready_seconds{kind}   how long the oldest ready job has waited
//
// The kinds given are always reported, at 0 when they have no job, so
// that an alert sees 0 rather than nothing.
func NewCollector(q *store.Queries, kinds ...string) prometheus.Collector {
	return &collector{
		stats: q.JobStats,
		kinds: kinds,
		jobs: prometheus.NewDesc("benchwatch_queue_jobs",
			"Jobs in the queue that are not finished, by kind and state: ready, delayed (waiting to be retried) or running.",
			[]string{"kind", "state"}, nil),
		oldest: prometheus.NewDesc("benchwatch_queue_oldest_ready_seconds",
			"How long the oldest ready job of each kind has been waiting for a worker; 0 without ready jobs.",
			[]string{"kind"}, nil),
	}
}

type collector struct {
	stats        func(context.Context) ([]store.JobStatsRow, error)
	kinds        []string
	jobs, oldest *prometheus.Desc
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.jobs
	ch <- c.oldest
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), statsTimeout)
	defer cancel()
	rows, err := c.stats(ctx)
	if err != nil {
		ch <- prometheus.NewInvalidMetric(c.jobs, err)
		return
	}
	type key struct{ kind, state string }
	jobs := make(map[key]int64)
	oldest := make(map[string]float64)
	kinds := slices.Clone(c.kinds)
	for _, r := range rows {
		jobs[key{r.Kind, r.State}] = r.Jobs
		if r.State == "ready" {
			oldest[r.Kind] = max(r.WaitedSeconds, 0)
		}
		if !slices.Contains(kinds, r.Kind) {
			kinds = append(kinds, r.Kind)
		}
	}
	for _, kind := range kinds {
		for _, state := range states {
			ch <- prometheus.MustNewConstMetric(c.jobs, prometheus.GaugeValue, float64(jobs[key{kind, state}]), kind, state)
		}
		ch <- prometheus.MustNewConstMetric(c.oldest, prometheus.GaugeValue, oldest[kind], kind)
	}
}
