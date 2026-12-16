package httpapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
)

// Durations of the event streams. Variables, so that the tests can shorten
// them.
var (
	streamPing    = 20 * time.Second // a comment line keeps proxies from closing an idle stream
	streamMaxLife = 30 * time.Minute // then the browser reconnects, and its session is checked again
	streamRetry   = 5 * time.Second  // how long the browser waits before it reconnects
)

// maxStreams bounds the event streams open at once in one process.
const maxStreams = 1000

// Progress is the data of a progress event: what the worker is doing.
type Progress struct {
	Phase  string `json:"phase"`           // fetching, compiling, measuring or explaining
	Round  int    `json:"round,omitzero"`  // measuring: the round that starts, from 1
	Rounds int    `json:"rounds,omitzero"` // measuring: the number of rounds
}

// hub fans the events of the runs out to the event streams. One hub per
// process holds a single PostgreSQL connection in LISTEN, however many
// streams are open.
type hub struct {
	store *store.Store
	log   *slog.Logger
	limit int
	mu    sync.Mutex
	subs  map[int64]map[*subscription]struct{}
	count int
	// progress keeps the last progress event of each run in flight, so
	// that a stream opened in the middle of a phase shows it at once.
	progress  map[int64]store.RunEvent
	ready     chan struct{} // closed once the hub listens for the first time
	closed    chan struct{} // closed by close: every stream ends
	once      sync.Once
	readyOnce sync.Once
}

// subscription receives the events of one run.
type subscription struct {
	run    int64
	last   store.RunEvent // the last progress of the run when the stream opened, if any
	events chan store.RunEvent
	// stale asks the stream to read the run again: events may have been
	// lost, because the stream was too slow or the hub reconnected.
	stale chan struct{}
}

func newHub(st *store.Store, log *slog.Logger) *hub {
	return &hub{
		store: st, log: log, limit: maxStreams,
		subs:     make(map[int64]map[*subscription]struct{}),
		progress: make(map[int64]store.RunEvent),
		ready:    make(chan struct{}), closed: make(chan struct{}),
	}
}

// errTooManyStreams is returned by subscribe when the process already
// serves maxStreams streams.
var errTooManyStreams = errorf(http.StatusServiceUnavailable, CodeUnavailable, "too many live streams on this server, try again later")

func (h *hub) subscribe(run int64) (*subscription, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count >= h.limit {
		return nil, errTooManyStreams
	}
	sub := &subscription{run: run, last: h.progress[run], events: make(chan store.RunEvent, 32), stale: make(chan struct{}, 1)}
	if h.subs[run] == nil {
		h.subs[run] = make(map[*subscription]struct{})
	}
	h.subs[run][sub] = struct{}{}
	h.count++
	return sub, nil
}

func (h *hub) unsubscribe(sub *subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[sub.run][sub]; !ok {
		return
	}
	delete(h.subs[sub.run], sub)
	if len(h.subs[sub.run]) == 0 {
		delete(h.subs, sub.run)
	}
	h.count--
}

// dispatch hands an event to the streams of its run, without ever
// blocking: a stream that does not keep up is marked stale instead. It
// keeps the last progress of the run until its status changes to anything
// but running: the run is over, or back in the queue for a new attempt.
func (h *hub) dispatch(ev store.RunEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch _, known := h.progress[ev.RunID]; {
	case ev.Phase != "" && (known || len(h.progress) < h.limit):
		h.progress[ev.RunID] = ev
	case ev.Status != "" && ev.Status != "running":
		delete(h.progress, ev.RunID)
	}
	for sub := range h.subs[ev.RunID] {
		select {
		case sub.events <- ev:
		default:
			sub.markStale()
		}
	}
}

// resync marks every stream stale: the hub (re)connected, and the events
// sent in the meantime are lost, so is the progress it kept.
func (h *hub) resync() {
	h.mu.Lock()
	defer h.mu.Unlock()
	clear(h.progress)
	for _, subs := range h.subs {
		for sub := range subs {
			sub.markStale()
		}
	}
	h.readyOnce.Do(func() { close(h.ready) })
}

func (sub *subscription) markStale() {
	select {
	case sub.stale <- struct{}{}:
	default: // already stale
	}
}

// listen listens on store.RunEventsChannel until ctx ends, reconnecting
// after an error with a growing delay.
func (h *hub) listen(ctx context.Context) {
	delay := time.Second
	for ctx.Err() == nil {
		err := h.store.Listen(ctx, store.RunEventsChannel, func() {
			delay = time.Second
			h.resync()
		}, func(payload string) {
			ev, err := store.ParseRunEvent(payload)
			if err != nil {
				h.log.Warn("run event ignored", "err", err)
				return
			}
			h.dispatch(ev)
		})
		if ctx.Err() != nil {
			return
		}
		h.log.Warn("listening to run events failed, reconnecting", "err", err, "in", delay)
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		delay = min(2*delay, 30*time.Second)
	}
}

// streams returns the number of open streams.
func (h *hub) streams() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// close ends every stream, at shutdown.
func (h *hub) close() {
	h.once.Do(func() { close(h.closed) })
}

// ListenEvents receives the events of the runs from PostgreSQL for the
// event streams, until ctx ends. Without it, a stream only sends the state
// of its run when it opens.
func (s *Server) ListenEvents(ctx context.Context) {
	s.hub.listen(ctx)
}

// CloseStreams ends the open event streams. http.Server.Shutdown waits for
// running requests, and a stream would run until its client leaves:
// register it with http.Server.RegisterOnShutdown.
func (s *Server) CloseStreams() {
	s.hub.close()
}

// finished reports whether a run is over: its stream ends.
func finished(status string) bool {
	return status == "done" || status == "failed" || status == "cancelled"
}

// runEvents streams the life of a run as server-sent events: the run when
// the stream opens and at each change of its status (event run), and what
// the worker is doing (event progress), starting with the current phase.
// The stream ends after the run is over.
func (s *Server) runEvents(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "run")
	if err != nil {
		return err
	}
	sub, err := s.hub.subscribe(id)
	if err != nil {
		return err
	}
	defer s.hub.unsubscribe(sub)
	// Subscribed first, then read: a change in between is not lost.
	load := func() (store.Run, error) {
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout)
		defer cancel()
		return s.visibleRun(ctx, r, id)
	}
	run, err := load()
	if err != nil {
		return err
	}

	rc := http.NewResponseController(w)
	// The write timeout of the server would cut the stream.
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx: do not buffer the stream
	requestInfo(r.Context()).stream = true
	w.WriteHeader(http.StatusOK)
	sse := &sseWriter{w: w, rc: rc}
	sse.printf("retry: %d\n\n", streamRetry.Milliseconds())
	sse.event("run", runJSON(run))
	if sub.last.Phase != "" && !finished(run.Status) { // fetching comes before running
		sse.event("progress", progressOf(sub.last))
	}

	ping := time.NewTicker(streamPing)
	defer ping.Stop()
	life := time.NewTimer(streamMaxLife)
	defer life.Stop()
	for !finished(run.Status) && sse.err == nil {
		select {
		case <-r.Context().Done():
			return nil
		case <-s.hub.closed:
			return nil
		case <-life.C:
			return nil
		case <-ping.C:
			sse.printf(": ping\n\n")
		case <-sub.stale:
			if run, err = s.reload(r, load, run, sse); err != nil {
				return nil
			}
		case ev := <-sub.events:
			if ev.Status != "" {
				if run, err = s.reload(r, load, run, sse); err != nil {
					return nil
				}
				continue
			}
			sse.event("progress", progressOf(ev))
		}
	}
	return nil
}

func progressOf(ev store.RunEvent) Progress {
	return Progress{Phase: ev.Phase, Round: ev.Round, Rounds: ev.Rounds}
}

// reload reads the run again and sends it if it changed. An error ends the
// stream, which the browser opens again.
func (s *Server) reload(r *http.Request, load func() (store.Run, error), old store.Run, sse *sseWriter) (store.Run, error) {
	run, err := load()
	if err != nil {
		if r.Context().Err() == nil {
			s.log.WarnContext(r.Context(), "event stream ended", "run", old.ID, "err", err, "request_id", requestID(r.Context()))
		}
		return old, err
	}
	if run.Status != old.Status || !equalTime(run.StartedAt, old.StartedAt) || !equalTime(run.FinishedAt, old.FinishedAt) {
		sse.event("run", runJSON(run))
	}
	return run, nil
}

func equalTime(a, b *time.Time) bool {
	return (a == nil) == (b == nil) && (a == nil || a.Equal(*b))
}

// sseWriter writes server-sent events and flushes each one. After the
// first error, it writes nothing more: the client is gone.
type sseWriter struct {
	w   io.Writer
	rc  *http.ResponseController
	err error
}

func (e *sseWriter) printf(format string, args ...any) {
	if e.err != nil {
		return
	}
	if _, e.err = fmt.Fprintf(e.w, format, args...); e.err == nil {
		e.err = e.rc.Flush()
	}
}

// event writes an event whose data is v in JSON, on one line.
func (e *sseWriter) event(name string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		e.err = err
		return
	}
	e.printf("event: %s\ndata: %s\n\n", name, data)
}
