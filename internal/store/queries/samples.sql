-- name: InsertSamples :copyfrom
INSERT INTO samples (run_id, package, benchmark, iteration, ns_per_op, bytes_per_op, allocs_per_op)
VALUES (@run_id, @package, @benchmark, @iteration, @ns_per_op, @bytes_per_op, @allocs_per_op);

-- name: ListSamples :many
SELECT * FROM samples
WHERE run_id = @run_id
ORDER BY package, benchmark, iteration;
