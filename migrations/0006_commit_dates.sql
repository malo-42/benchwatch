-- The date of the measured commit, as git records it (the committer date),
-- so that the history of a benchmark follows the history of the code and
-- not the order of the measurements: the base of a comparison is recorded
-- after its head, and a commit measured as the head of a push is measured
-- again as the base of the next one. NULL for the runs measured before
-- this migration, and until the worker has fetched the commit.

ALTER TABLE runs ADD COLUMN committed_at timestamptz;
