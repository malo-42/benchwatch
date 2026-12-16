package httpapi

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
)

func TestHub(t *testing.T) {
	h := newHub(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	h.limit = 2
	a, err := h.subscribe(1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.subscribe(2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.subscribe(3); !errors.Is(err, errTooManyStreams) {
		t.Errorf("third stream: %v, want errTooManyStreams", err)
	}

	h.dispatch(store.RunEvent{RunID: 1, Phase: store.PhaseFetching})
	if ev := <-a.events; ev.Phase != store.PhaseFetching {
		t.Errorf("event %+v", ev)
	}
	if len(b.events) != 0 {
		t.Error("the event of run 1 reached run 2")
	}
	// A stream that does not keep up is marked stale, never waited for.
	for range cap(a.events) + 5 {
		h.dispatch(store.RunEvent{RunID: 1, Phase: store.PhaseMeasuring})
	}
	select {
	case <-a.stale:
	default:
		t.Error("an overflowing stream is not stale")
	}
	// A reconnection marks every stream stale.
	h.resync()
	select {
	case <-b.stale:
	default:
		t.Error("not stale after a reconnection")
	}
	select {
	case <-h.ready:
	default:
		t.Error("not ready after the first connection")
	}

	// The last progress of a run waits for the streams opened later, until
	// the run leaves the status running.
	h.resync()
	h.dispatch(store.RunEvent{RunID: 2, Status: "running"})
	h.dispatch(store.RunEvent{RunID: 2, Phase: store.PhaseMeasuring, Round: 2, Rounds: 4})
	h.unsubscribe(b)
	if late, err := h.subscribe(2); err != nil || late.last.Round != 2 {
		t.Errorf("late stream: %+v, %v", late, err)
	} else {
		h.unsubscribe(late)
	}
	h.dispatch(store.RunEvent{RunID: 2, Status: "done"})
	if late, err := h.subscribe(2); err != nil || late.last.Phase != "" {
		t.Errorf("stream after the end of the run: %+v, %v", late, err)
	} else {
		h.unsubscribe(late)
	}
	h.limit = 1 // runs in flight beyond the limit are not kept
	h.dispatch(store.RunEvent{RunID: 5, Phase: store.PhaseFetching})
	h.dispatch(store.RunEvent{RunID: 6, Phase: store.PhaseFetching})
	if len(h.progress) != 1 {
		t.Errorf("%d runs kept, want 1", len(h.progress))
	}
	h.resync()
	if len(h.progress) != 0 {
		t.Errorf("%d runs kept after a reconnection", len(h.progress))
	}
	h.limit = 2
	if _, err := h.subscribe(2); err != nil {
		t.Fatal(err)
	}

	h.unsubscribe(a)
	h.unsubscribe(a)
	if _, err := h.subscribe(3); err != nil {
		t.Errorf("after an unsubscription: %v", err)
	}
	if h.count != 2 || len(h.subs[1]) != 0 {
		t.Errorf("count %d, subs %v", h.count, h.subs)
	}
}

// sseEvent is one event read from a stream.
type sseEvent struct{ name, data string }

// openStream opens the events of a run and returns the status and the
// headers of the response, and its events, read in the background until
// the stream ends.
func openStream(t *testing.T, base, token string, run int64) (int, http.Header, <-chan sseEvent) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", fmt.Sprintf("%s/api/runs/%d/events", base, run), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	events := make(chan sseEvent, 64)
	go func() {
		defer close(events)
		var ev sseEvent
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if ev != (sseEvent{}) {
					events <- ev
				}
				ev = sseEvent{}
			case strings.HasPrefix(line, ":"):
				ev.name = "comment"
			case strings.HasPrefix(line, "event: "):
				ev.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				ev.data = strings.TrimPrefix(line, "data: ")
			case strings.HasPrefix(line, "retry: "):
				ev.name, ev.data = "retry", strings.TrimPrefix(line, "retry: ")
			}
		}
	}()
	return resp.StatusCode, resp.Header, events
}

func nextEvent(t *testing.T, events <-chan sseEvent) sseEvent {
	t.Helper()
	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("the stream ended")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return sseEvent{}
}

func runOfEvent(t *testing.T, ev sseEvent) Run {
	t.Helper()
	if ev.name != "run" {
		t.Fatalf("event %q, want run: %s", ev.name, ev.data)
	}
	checkSchema(t, []byte(ev.data), "Run")
	var r Run
	if err := json.Unmarshal([]byte(ev.data), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func ended(t *testing.T, events <-chan sseEvent) {
	t.Helper()
	select {
	case ev, ok := <-events:
		if ok {
			t.Fatalf("event %+v, want the end of the stream", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end")
	}
}

// liveFixture is the fixture with its API on a real server, which streams,
// and the hub listening.
func liveFixture(t *testing.T) (*fixture, *httptest.Server) {
	t.Helper()
	f := newFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.srv.ListenEvents(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-f.srv.hub.ready:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub does not listen")
	}
	srv := httptest.NewServer(f.h)
	t.Cleanup(srv.Close)
	return f, srv
}

func TestRunEvents(t *testing.T) {
	f, srv := liveFixture(t)
	ctx := t.Context()
	run, err := f.st.CreateRun(ctx, store.CreateRunParams{RepositoryID: f.parser.ID, CommitSHA: sha('9'), BaseSHA: &f.history[2].CommitSHA, PRNumber: new(int32(9))})
	if err != nil {
		t.Fatal(err)
	}
	status, header, events := openStream(t, srv.URL, f.bob, run.ID)
	if status != http.StatusOK || header.Get("Content-Type") != "text/event-stream" || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", status, header)
	}
	if ev := nextEvent(t, events); ev != (sseEvent{"retry", "5000"}) {
		t.Errorf("first event %+v", ev)
	}
	if r := runOfEvent(t, nextEvent(t, events)); r.ID != run.ID || r.Status != "queued" {
		t.Errorf("run %+v", r)
	}

	send := func(ev store.RunEvent) {
		t.Helper()
		ev.RunID = run.ID
		if err := f.st.SendRunEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	send(store.RunEvent{Phase: store.PhaseFetching})
	if ev := nextEvent(t, events); ev != (sseEvent{"progress", `{"phase":"fetching"}`}) {
		t.Errorf("progress %+v", ev)
	}
	// The worker fetches before the run starts: a stream opened then shows it.
	_, _, early := openStream(t, srv.URL, f.bob, run.ID)
	nextEvent(t, early)
	if r := runOfEvent(t, nextEvent(t, early)); r.Status != "queued" {
		t.Errorf("early stream: run %+v", r)
	}
	if ev := nextEvent(t, early); ev != (sseEvent{"progress", `{"phase":"fetching"}`}) {
		t.Errorf("early stream: progress %+v", ev)
	}
	if _, err := f.st.StartRun(ctx, store.StartRunParams{ID: run.ID, GoVersion: "go1.27.4"}); err != nil {
		t.Fatal(err)
	}
	if r := runOfEvent(t, nextEvent(t, events)); r.Status != "running" || r.StartedAt == nil || r.GoVersion != "go1.27.4" {
		t.Errorf("started %+v", r)
	}
	send(store.RunEvent{Phase: store.PhaseMeasuring, Round: 3, Rounds: 10})
	ev := nextEvent(t, events)
	if ev != (sseEvent{"progress", `{"phase":"measuring","round":3,"rounds":10}`}) {
		t.Errorf("progress %+v", ev)
	}
	checkSchema(t, []byte(ev.data), "Progress")
	// A stream opened now shows the current phase at once.
	_, _, late := openStream(t, srv.URL, f.bob, run.ID)
	nextEvent(t, late)
	if r := runOfEvent(t, nextEvent(t, late)); r.Status != "running" {
		t.Errorf("late stream: run %+v", r)
	}
	if ev := nextEvent(t, late); ev != (sseEvent{"progress", `{"phase":"measuring","round":3,"rounds":10}`}) {
		t.Errorf("late stream: progress %+v", ev)
	}
	// The events of another run do not show.
	if err := f.st.SendRunEvent(ctx, store.RunEvent{RunID: f.pr.ID, Phase: store.PhaseExplaining}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.FinishRun(ctx, store.FinishRunParams{ID: run.ID, Status: "failed", Error: "does not compile"}); err != nil {
		t.Fatal(err)
	}
	if r := runOfEvent(t, nextEvent(t, events)); r.Status != "failed" || r.Error != "does not compile" || r.FinishedAt == nil {
		t.Errorf("failed %+v", r)
	}
	ended(t, events)
	if r := runOfEvent(t, nextEvent(t, late)); r.Status != "failed" {
		t.Errorf("late stream: %+v", r)
	}
	ended(t, late)
	// The early stream saw it all, in order.
	var seen []string
	for ev := nextEvent(t, early); ; ev = nextEvent(t, early) {
		if ev.name == "run" {
			ev.data = runOfEvent(t, ev).Status
		}
		seen = append(seen, ev.name+" "+ev.data)
		if ev.data == "failed" || len(seen) > 5 {
			break
		}
	}
	if want := []string{"run running", `progress {"phase":"measuring","round":3,"rounds":10}`, "run failed"}; !slices.Equal(seen, want) {
		t.Errorf("early stream: %q, want %q", seen, want)
	}
	ended(t, early)

	// A finished run: one event, and the end.
	_, _, events = openStream(t, srv.URL, f.alice, f.pr.ID)
	nextEvent(t, events)
	if r := runOfEvent(t, nextEvent(t, events)); r.Status != "done" {
		t.Errorf("done %+v", r)
	}
	ended(t, events)
	if f.srv.hub.count != 0 {
		t.Errorf("%d subscriptions left", f.srv.hub.count)
	}

	// The streams are counted, but their durations would drown the others.
	route := map[string]string{"route": "GET /api/runs/{id}/events"}
	if n, _ := metricValue(t, f.reg, "benchwatch_http_requests_total", map[string]string{"route": route["route"], "code": "200"}); n < 3 {
		t.Errorf("%v event streams counted, want 3 or more", n)
	}
	if _, ok := metricValue(t, f.reg, "benchwatch_http_request_duration_seconds", route); ok {
		t.Error("the duration of the event streams is recorded")
	}
	if n, ok := metricValue(t, f.reg, "benchwatch_event_streams", nil); !ok || n != 0 {
		t.Errorf("benchwatch_event_streams = %v, %v; want 0", n, ok)
	}
}

func TestRunEventsErrors(t *testing.T) {
	f, srv := liveFixture(t)
	get := func(token string, id int64) (int, http.Header) {
		t.Helper()
		status, header, _ := openStream(t, srv.URL, token, id)
		return status, header
	}
	for _, tc := range []struct {
		name   string
		token  string
		run    int64
		status int
	}{
		{"no session", "", f.pr.ID, http.StatusUnauthorized},
		{"hidden run", f.alice, f.hiddenPR.ID, http.StatusNotFound},
		{"unknown run", f.alice, 999999, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, header := get(tc.token, tc.run)
			if status != tc.status || !strings.HasPrefix(header.Get("Content-Type"), "application/json") {
				t.Errorf("%d %s", status, header.Get("Content-Type"))
			}
		})
	}
	f.srv.hub.limit = 0
	if status, _ := get(f.alice, f.pr.ID); status != http.StatusServiceUnavailable {
		t.Errorf("too many streams: %d", status)
	}
}

func TestRunEventsPingAndClose(t *testing.T) {
	defer func(d time.Duration) { streamPing = d }(streamPing)
	streamPing = 20 * time.Millisecond
	f, srv := liveFixture(t)
	run, err := f.st.CreateRun(t.Context(), store.CreateRunParams{RepositoryID: f.parser.ID, CommitSHA: sha('8'), BaseSHA: &f.history[2].CommitSHA})
	if err != nil {
		t.Fatal(err)
	}
	_, _, events := openStream(t, srv.URL, f.alice, run.ID)
	nextEvent(t, events)
	runOfEvent(t, nextEvent(t, events))
	if ev := nextEvent(t, events); ev.name != "comment" {
		t.Errorf("event %+v, want a ping", ev)
	}
	// At shutdown, the streams end.
	f.srv.CloseStreams()
	for ev := range events {
		if ev.name != "comment" {
			t.Errorf("event %+v after the close", ev)
		}
	}
}
