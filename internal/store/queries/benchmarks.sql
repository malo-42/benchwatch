-- The history of a repository is made of its finished runs that are not the
-- head of a pull request: base commits, pushes to the default branch and
-- runs requested without a pull request number. The measurements are
-- returned raw, one array per unit, so that the medians are computed with
-- the statistics of internal/stats. An array of a unit that was not measured
-- is NULL.

-- name: ListBenchmarks :many
-- ListBenchmarks returns each benchmark of the repository with the samples
-- of its latest measurement: the one of the most recent commit.
WITH latest AS (
    SELECT DISTINCT ON (s.package, s.benchmark)
           s.package, s.benchmark, r.id AS run_id, r.commit_sha, r.committed_at, r.finished_at
    FROM samples s JOIN runs r ON r.id = s.run_id
    WHERE r.repository_id = @repository_id AND r.status = 'done' AND r.pr_number IS NULL
    ORDER BY s.package, s.benchmark, coalesce(r.committed_at, r.finished_at) DESC, r.finished_at DESC, r.id DESC
)
SELECT l.package, l.benchmark, l.run_id, l.commit_sha, l.committed_at, l.finished_at::timestamptz AS measured_at,
       array_agg(s.ns_per_op ORDER BY s.iteration)::float8[] AS ns_per_op,
       array_agg(s.bytes_per_op ORDER BY s.iteration) FILTER (WHERE s.bytes_per_op IS NOT NULL)::float8[] AS bytes_per_op,
       array_agg(s.allocs_per_op ORDER BY s.iteration) FILTER (WHERE s.allocs_per_op IS NOT NULL)::float8[] AS allocs_per_op
FROM latest l
JOIN samples s ON s.run_id = l.run_id AND s.package = l.package AND s.benchmark = l.benchmark
GROUP BY l.package, l.benchmark, l.run_id, l.commit_sha, l.committed_at, l.finished_at
ORDER BY l.package, l.benchmark;

-- name: ListBenchmarkPackages :many
-- ListBenchmarkPackages returns the packages that have a benchmark of this
-- name in the history of the repository.
SELECT DISTINCT s.package
FROM samples s JOIN runs r ON r.id = s.run_id
WHERE r.repository_id = @repository_id AND r.status = 'done' AND r.pr_number IS NULL
  AND s.benchmark = @benchmark
ORDER BY s.package;

-- name: BenchmarkHistory :many
-- BenchmarkHistory returns the samples of a benchmark, one row per commit:
-- its latest measurement. The rows follow the history of the code, newest
-- commit first, by the date of the commit, or of the measurement when the
-- date of the commit is unknown; before the cursor (before_at, before_id)
-- if it is given.
WITH points AS (
    SELECT DISTINCT ON (r.commit_sha)
           r.id, r.commit_sha, r.committed_at, r.finished_at, coalesce(r.committed_at, r.finished_at) AS at
    FROM runs r
    WHERE r.repository_id = @repository_id AND r.status = 'done' AND r.pr_number IS NULL
      AND EXISTS (SELECT 1 FROM samples s WHERE s.run_id = r.id AND s.package = @package AND s.benchmark = @benchmark)
    ORDER BY r.commit_sha, r.finished_at DESC, r.id DESC
)
SELECT p.id AS run_id, p.commit_sha, p.committed_at, p.finished_at::timestamptz AS measured_at, p.at::timestamptz AS sorted_at,
       array_agg(s.ns_per_op ORDER BY s.iteration)::float8[] AS ns_per_op,
       array_agg(s.bytes_per_op ORDER BY s.iteration) FILTER (WHERE s.bytes_per_op IS NOT NULL)::float8[] AS bytes_per_op,
       array_agg(s.allocs_per_op ORDER BY s.iteration) FILTER (WHERE s.allocs_per_op IS NOT NULL)::float8[] AS allocs_per_op
FROM points p JOIN samples s ON s.run_id = p.id AND s.package = @package AND s.benchmark = @benchmark
WHERE sqlc.narg(before_at)::timestamptz IS NULL
   OR (p.at, p.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::bigint)
GROUP BY p.id, p.commit_sha, p.committed_at, p.finished_at, p.at
ORDER BY p.at DESC, p.id DESC
LIMIT @max_rows;
