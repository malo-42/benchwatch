-- name: CreateComparison :one
INSERT INTO comparisons (head_run_id, base_run_id, package, benchmark, unit,
                         base_median, head_median, delta_pct, p_value, verdict)
VALUES (@head_run_id, @base_run_id, @package, @benchmark, @unit,
        @base_median, @head_median, sqlc.narg(delta_pct), sqlc.narg(p_value), @verdict)
RETURNING *;

-- name: GetComparison :one
SELECT * FROM comparisons WHERE id = @id;

-- name: ListComparisons :many
-- ListComparisons returns the verdicts of a head run, regressions first.
SELECT * FROM comparisons
WHERE head_run_id = @head_run_id
ORDER BY verdict <> 'regression', package, benchmark, unit;

-- name: InsertFindings :copyfrom
INSERT INTO findings (comparison_id, kind, file, line, function, detail, score)
VALUES (@comparison_id, @kind, @file, @line, @function, @detail, @score);

-- name: ListFindings :many
-- ListFindings returns the probable causes of a comparison, the most
-- likely first.
SELECT * FROM findings
WHERE comparison_id = @comparison_id
ORDER BY score DESC, id;

-- name: ListRunComparisons :many
-- ListRunComparisons is ListComparisons with the number of probable causes
-- of each comparison.
SELECT sqlc.embed(comparisons),
       (SELECT count(*) FROM findings f WHERE f.comparison_id = comparisons.id)::integer AS findings
FROM comparisons
WHERE comparisons.head_run_id = @head_run_id
ORDER BY comparisons.verdict <> 'regression', comparisons.package, comparisons.benchmark, comparisons.unit;

-- name: ListRunFindings :many
-- ListRunFindings returns the probable causes of every comparison of the
-- run, the strongest first.
SELECT f.* FROM findings f
JOIN comparisons c ON c.id = f.comparison_id
WHERE c.head_run_id = @run_id
ORDER BY f.comparison_id, f.score DESC, f.id;
