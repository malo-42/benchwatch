package queue

// KindMeasure is the kind of the jobs that measure a run against its base.
// The API enqueues them, the worker runs them.
const KindMeasure = "measure"

// MeasurePayload is the payload of a measure job.
type MeasurePayload struct {
	RunID int64 `json:"run_id"` // a run with a base_sha
}
