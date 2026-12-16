-- The data model of benchwatch: connected repositories, runs on a commit,
-- raw samples, verdicts of a comparison and their probable causes.
-- Enumerations are text columns with a CHECK constraint: adding a value is a
-- one-line migration, and the values read like the constants of the code.

CREATE TABLE repositories (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    github_id       bigint NOT NULL UNIQUE,
    owner           text NOT NULL CHECK (owner <> ''),
    name            text NOT NULL CHECK (name <> ''),
    installation_id bigint NOT NULL,
    default_branch  text NOT NULL DEFAULT 'main' CHECK (default_branch <> ''),
    settings        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(settings) = 'object'),
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- GitHub names are case-insensitive: Malo-42/BenchWatch is malo-42/benchwatch.
CREATE INDEX repositories_full_name ON repositories (lower(owner), lower(name));
CREATE INDEX repositories_installation ON repositories (installation_id);

CREATE TABLE runs (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    repository_id bigint NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    commit_sha    text NOT NULL CHECK (commit_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
    base_sha      text CHECK (base_sha ~ '^[0-9a-f]{40}([0-9a-f]{24})?$'),
    pr_number     integer CHECK (pr_number > 0),
    status        text NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'running', 'done', 'failed')),
    go_version    text NOT NULL DEFAULT '',
    error         text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    started_at    timestamptz,
    finished_at   timestamptz,
    -- A run has a start date once it left the queue, and an end date once
    -- it is over, and only then.
    CHECK ((status = 'queued') = (started_at IS NULL)),
    CHECK ((status IN ('done', 'failed')) = (finished_at IS NOT NULL))
);

CREATE INDEX runs_repository_created ON runs (repository_id, created_at DESC, id DESC);
CREATE INDEX runs_repository_commit ON runs (repository_id, commit_sha);

-- Raw samples are kept: verdicts can be computed again with other settings.
CREATE TABLE samples (
    run_id        bigint NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    package       text NOT NULL,
    benchmark     text NOT NULL,
    iteration     integer NOT NULL CHECK (iteration >= 0),
    ns_per_op     double precision NOT NULL CHECK (ns_per_op >= 0),
    bytes_per_op  double precision CHECK (bytes_per_op >= 0),
    allocs_per_op double precision CHECK (allocs_per_op >= 0),
    PRIMARY KEY (run_id, package, benchmark, iteration)
);

CREATE TABLE comparisons (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    head_run_id bigint NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    base_run_id bigint NOT NULL REFERENCES runs (id) ON DELETE CASCADE,
    package     text NOT NULL,
    benchmark   text NOT NULL,
    unit        text NOT NULL CHECK (unit IN ('ns/op', 'B/op', 'allocs/op')),
    base_median double precision NOT NULL,
    head_median double precision NOT NULL,
    -- NULL when the verdict is '?': the comparison could not be made.
    delta_pct   double precision,
    p_value     double precision CHECK (p_value >= 0 AND p_value <= 1),
    verdict     text NOT NULL
                CHECK (verdict IN ('?', '~', 'regression', 'improvement', 'negligible', 'modified')),
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (head_run_id <> base_run_id),
    UNIQUE (head_run_id, base_run_id, package, benchmark, unit)
);

CREATE INDEX comparisons_base_run ON comparisons (base_run_id);

CREATE TABLE findings (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    comparison_id bigint NOT NULL REFERENCES comparisons (id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('compiler', 'profile')),
    file          text NOT NULL DEFAULT '',
    line          integer NOT NULL DEFAULT 0 CHECK (line >= 0),
    function      text NOT NULL,
    detail        text NOT NULL CHECK (detail <> ''),
    score         double precision NOT NULL CHECK (score >= 0 AND score <= 1)
);

CREATE INDEX findings_comparison ON findings (comparison_id);
