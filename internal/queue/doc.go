// Package queue is the job queue of benchwatch, stored in PostgreSQL.
//
// Enqueue adds a job, possibly in the transaction that creates what the job
// works on. A Pool of workers takes the jobs with SELECT ... FOR UPDATE
// SKIP LOCKED, so concurrent workers never take the same job and never wait
// for each other, and LISTEN/NOTIFY wakes them as soon as a job is ready. A
// failed job is retried with an exponential backoff, a worker that stops
// telling it is alive loses its jobs to the others, and a worker that stops
// gives its unfinished jobs back.
//
// Metrics count and time the jobs of a process, and NewCollector reports
// the jobs waiting in the queue, in the Prometheus format.
package queue
