package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// RunEventsChannel is the PostgreSQL channel of the events of the runs.
const RunEventsChannel = "run_events"

// Phases of a measurement, in RunEvent.Phase.
const (
	PhaseFetching   = "fetching"   // the commits and their modules are downloaded
	PhaseCompiling  = "compiling"  // the test binaries are built
	PhaseMeasuring  = "measuring"  // the binaries run alternately; see Round and Rounds
	PhaseExplaining = "explaining" // the regressions are explained
)

// RunEvent is the payload of a notification on RunEventsChannel. The
// trigger of migration 0005 sends one with Status for each new run and each
// change of status; the worker sends one with Phase as a measurement
// progresses.
type RunEvent struct {
	RunID        int64  `json:"run_id"`
	RepositoryID int64  `json:"repository_id,omitzero"`
	Status       string `json:"status,omitzero"` // the new status of the run
	Phase        string `json:"phase,omitzero"`  // PhaseFetching…
	Round        int    `json:"round,omitzero"`  // with PhaseMeasuring: the round that starts, from 1
	Rounds       int    `json:"rounds,omitzero"` // with PhaseMeasuring: the number of rounds
}

// ErrBadEvent is returned by ParseRunEvent for a payload that is not a
// RunEvent.
var ErrBadEvent = errors.New("store: invalid run event")

// ParseRunEvent decodes the payload of a notification on RunEventsChannel.
func ParseRunEvent(payload string) (RunEvent, error) {
	var ev RunEvent
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return ev, fmt.Errorf("%w: %w", ErrBadEvent, err)
	}
	if ev.RunID <= 0 {
		return ev, fmt.Errorf("%w: no run_id in %q", ErrBadEvent, payload)
	}
	return ev, nil
}

// SendRunEvent announces ev on RunEventsChannel. In a transaction, it is
// sent when the transaction commits, and not at all on a rollback.
func (q *Queries) SendRunEvent(ctx context.Context, ev RunEvent) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return q.NotifyRunEvent(ctx, string(payload))
}

// Listen listens on channel with a connection of its own, which never goes
// back to the pool, and calls notify with the payload of each notification
// until ctx ends or the connection fails; it returns that error. connected
// is called once the connection listens: notifications sent before were
// missed, so it is the moment to read the current state again.
func (s *Store) Listen(ctx context.Context, channel string, connected func(), notify func(payload string)) error {
	pooled, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	conn := pooled.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		return err
	}
	connected()
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		notify(n.Payload)
	}
}
