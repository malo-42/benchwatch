package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	"github.com/malo-42/benchwatch/internal/store"
)

// Default settings of a Pool.
const (
	DefaultPoll       = 30 * time.Second
	DefaultHeartbeat  = 15 * time.Second
	DefaultStaleAfter = 2 * time.Minute
	DefaultGrace      = 30 * time.Second
)

// settleTimeout bounds the update that settles a job once its handler has
// returned, even when the pool is stopping.
const settleTimeout = 10 * time.Second

// Handler does the work of one job. A nil error completes the job; an
// error wrapping ErrPermanent fails it; any other error retries it while it
// has attempts left. ctx is cancelled when the pool has been stopping for
// longer than its grace period, or when the job was given to another worker.
type Handler func(ctx context.Context, job store.Job) error

// Pool runs jobs with a fixed number of concurrent workers.
type Pool struct {
	Queue      *Queue                          // the jobs, on behalf of this process
	DB         *pgxpool.Pool                   // where to LISTEN for new jobs
	Kinds      []string                        // the kinds of jobs this pool runs
	Handler    Handler                         // what to do with each job
	Workers    int                             // jobs run at the same time; 0: 1
	Poll       time.Duration                   // look for jobs at least this often, in case a notification was missed; 0: DefaultPoll
	Heartbeat  time.Duration                   // how often a running job is touched; 0: DefaultHeartbeat
	StaleAfter time.Duration                   // untouched for this long, a running job goes back to the queue; 0: DefaultStaleAfter
	Grace      time.Duration                   // time given to running jobs once ctx ends; 0: DefaultGrace
	Backoff    func(attempt int) time.Duration // delay before retrying a failed attempt; nil: Backoff
	Logger     *slog.Logger                    // nil: slog.Default()
	Metrics    *Metrics                        // counts and times the jobs; nil: no metrics
}

// Run runs jobs until ctx ends, then stops taking jobs, gives the running
// ones Grace to finish, cancels them after that, gives them back to the
// queue without counting the attempt, and returns nil. Errors of the
// database are logged and retried: they never stop the pool.
//
// Goroutines: one listener (LISTEN, reconnecting after an error), one
// sweeper (RequeueStale at start, then every StaleAfter/2) and Workers
// workers. Each worker claims a job, or waits for a notification, the next
// poll or the end of ctx; a worker that found a job wakes another one,
// since a single notification may announce several jobs.
func (p *Pool) Run(ctx context.Context) error {
	p.defaults()
	wake := make(chan struct{}, 1)
	poke := func() {
		select {
		case wake <- struct{}{}:
		default: // a wake-up is already pending
		}
	}

	// Jobs outlive ctx by Grace, then they are cancelled too.
	jobCtx, cancelJobs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelJobs()
	stopGrace := context.AfterFunc(ctx, func() {
		time.AfterFunc(p.Grace, cancelJobs)
	})
	defer stopGrace()

	p.Logger.Info("pool started", "worker", p.Queue.Worker(), "workers", p.Workers, "kinds", p.Kinds)
	var g errgroup.Group
	g.Go(func() error { p.listen(ctx, poke); return nil })
	g.Go(func() error { p.sweep(ctx); return nil })
	for range p.Workers {
		g.Go(func() error { p.work(ctx, jobCtx, wake, poke); return nil })
	}
	err := g.Wait()
	p.Logger.Info("pool stopped", "worker", p.Queue.Worker())
	return err
}

func (p *Pool) defaults() {
	if p.Workers <= 0 {
		p.Workers = 1
	}
	if p.Poll <= 0 {
		p.Poll = DefaultPoll
	}
	if p.Heartbeat <= 0 {
		p.Heartbeat = DefaultHeartbeat
	}
	if p.StaleAfter <= 0 {
		p.StaleAfter = DefaultStaleAfter
	}
	if p.Grace <= 0 {
		p.Grace = DefaultGrace
	}
	if p.Backoff == nil {
		p.Backoff = Backoff
	}
	if p.Logger == nil {
		p.Logger = slog.Default()
	}
}

// work is the loop of one worker.
func (p *Pool) work(ctx, jobCtx context.Context, wake <-chan struct{}, poke func()) {
	for ctx.Err() == nil {
		job, ok, err := p.Queue.Claim(ctx, p.Kinds...)
		if err != nil {
			if ctx.Err() == nil {
				p.Logger.Error("claim failed", "err", err)
				sleep(ctx, min(p.Poll, 5*time.Second))
			}
			continue
		}
		if !ok {
			select {
			case <-wake:
			case <-time.After(p.Poll):
			case <-ctx.Done():
			}
			continue
		}
		poke()
		p.run(ctx, jobCtx, job)
	}
}

// run runs one job and settles it.
func (p *Pool) run(ctx, jobCtx context.Context, job store.Job) {
	log := p.Logger.With("job", job.ID, "kind", job.Kind, "attempt", job.Attempts)
	log.Info("job started")
	start := time.Now()
	end := p.Metrics.start(job.Kind)
	outcome := OutcomeLost
	defer func() { end(outcome, time.Since(start)) }()

	handlerCtx, cancel := context.WithCancelCause(jobCtx)
	defer cancel(nil)
	stopBeat := p.heartbeat(handlerCtx, job, cancel, log)
	err := p.call(handlerCtx, job)
	stopBeat()

	settleCtx, done := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer done()
	elapsed := time.Since(start).Round(time.Millisecond)
	var serr error
	switch {
	case errors.Is(context.Cause(handlerCtx), ErrLost):
		log.Warn("job lost to another worker", "elapsed", elapsed)
		return
	case err == nil:
		outcome = OutcomeDone
		serr = p.Queue.Complete(settleCtx, job)
		log.Info("job done", "elapsed", elapsed)
	case ctx.Err() != nil && handlerCtx.Err() != nil:
		// Stopped by the shutdown, not failed: another worker will run it.
		outcome = OutcomeReleased
		serr = p.Queue.Release(settleCtx, job)
		log.Warn("job given back", "elapsed", elapsed, "err", err)
	case errors.Is(err, ErrPermanent) || int(job.Attempts) >= int(job.MaxAttempts):
		outcome = OutcomeFailed
		serr = p.Queue.Fail(settleCtx, job, err)
		log.Error("job failed", "elapsed", elapsed, "err", err)
	default:
		outcome = OutcomeRetried
		delay := p.Backoff(int(job.Attempts))
		serr = p.Queue.Retry(settleCtx, job, delay, err)
		log.Warn("job will be retried", "elapsed", elapsed, "in", delay, "err", err)
	}
	if serr != nil {
		log.Error("job not settled", "err", serr)
	}
}

// call runs the handler and turns a panic into an error.
func (p *Pool) call(ctx context.Context, job store.Job) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("queue: handler panicked: %v", r)
		}
	}()
	return p.Handler(ctx, job)
}

// heartbeat touches the job every Heartbeat until the returned function is
// called. If the job was given to another worker, it cancels the handler
// with ErrLost.
func (p *Pool) heartbeat(ctx context.Context, job store.Job, cancel context.CancelCauseFunc, log *slog.Logger) (stop func()) {
	beatCtx, stopBeat := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(p.Heartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-beatCtx.Done():
				return
			case <-ticker.C:
			}
			err := p.Queue.Touch(beatCtx, job)
			switch {
			case errors.Is(err, ErrLost):
				cancel(ErrLost)
				return
			case err != nil && beatCtx.Err() == nil:
				log.Warn("heartbeat failed", "err", err)
			}
		}
	}()
	return func() {
		stopBeat()
		<-done
	}
}

// listen wakes the workers on each notification of Channel, and once after
// each (re)connection, since jobs may have been queued in between. It
// reconnects after an error, waiting longer each time, up to 30 seconds.
func (p *Pool) listen(ctx context.Context, poke func()) {
	delay := time.Second
	for ctx.Err() == nil {
		err := p.listenOnce(ctx, poke, func() { delay = time.Second })
		if ctx.Err() != nil {
			return
		}
		p.Logger.Warn("listen failed, reconnecting", "err", err, "in", delay)
		poke()
		sleep(ctx, delay)
		delay = min(2*delay, 30*time.Second)
	}
}

// listenOnce listens on one connection until an error or the end of ctx.
func (p *Pool) listenOnce(ctx context.Context, poke func(), connected func()) error {
	pooled, err := p.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	// A listening connection must not go back to the pool: it is closed.
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	connected()
	poke()
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		poke()
	}
}

// sweep gives back the jobs of dead workers, at start and then every
// StaleAfter/2.
func (p *Pool) sweep(ctx context.Context) {
	ticker := time.NewTicker(max(p.StaleAfter/2, time.Second))
	defer ticker.Stop()
	for {
		n, err := p.Queue.RequeueStale(ctx, p.StaleAfter)
		switch {
		case err != nil && ctx.Err() == nil:
			p.Logger.Error("requeue of stale jobs failed", "err", err)
		case n > 0:
			p.Logger.Warn("stale jobs taken back", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sleep waits for d or the end of ctx.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
