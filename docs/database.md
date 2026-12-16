# Database

`cmd/api` and `cmd/worker` only talk through PostgreSQL ([ADR 0001](adr/0001-postgresql-seul-canal.md)). `internal/store` gives access to it with [pgx](https://github.com/jackc/pgx) and a connection pool (`pgxpool`); every query is written in SQL and turned into Go by [sqlc](https://sqlc.dev).

## Data model

```mermaid
erDiagram
    repositories ||--o{ runs : "has"
    runs ||--o{ samples : "measured"
    runs ||--o{ comparisons : "head_run_id"
    runs ||--o{ comparisons : "base_run_id"
    comparisons ||--o{ findings : "explained by"
    runs ||--o| github_checks : "published as"

    repositories {
        bigint id PK
        bigint github_id UK
        text owner
        text name
        bigint installation_id
        text default_branch
        jsonb settings
    }
    runs {
        bigint id PK
        bigint repository_id FK
        text commit_sha
        text base_sha
        integer pr_number
        text status
        text go_version
        timestamptz started_at
        timestamptz finished_at
        timestamptz committed_at
    }
    samples {
        bigint run_id PK
        text package PK
        text benchmark PK
        integer iteration PK
        float ns_per_op
        float bytes_per_op
        float allocs_per_op
    }
    comparisons {
        bigint id PK
        bigint head_run_id FK
        bigint base_run_id FK
        text unit
        float delta_pct
        float p_value
        text verdict
    }
    findings {
        bigint id PK
        bigint comparison_id FK
        text kind
        text file
        integer line
        text detail
        float score
    }
    github_checks {
        bigint run_id PK
        bigint check_run_id
        bytea digest
    }
```

| Table | Role |
| --- | --- |
| `repositories` | A connected GitHub repository. `github_id` is the stable key: a renamed repository keeps its row and its settings. |
| `runs` | One execution on a commit: `queued`, then `running`, then `done` or `failed`. A run of a fork starts `waiting` for a maintainer, and a run that a newer commit made useless before it started is `cancelled`. A pull request has a run for each head commit, with `base_sha` and `pr_number`; `base_sha` becomes the merge base that was measured. `committed_at` is the committer date of the commit, which orders the history of the benchmarks. |
| `samples` | One raw measurement of one benchmark. Raw samples are kept, so verdicts can be computed again with other settings. |
| `comparisons` | The verdict of one benchmark and one unit, head run against base run, with the medians, the change and the p-value. |
| `findings` | A probable cause of a regression, with its evidence and its score. |
| `jobs` | The work queue of the workers, described in [worker.md](worker.md). |
| `users` | A user of the dashboard, keyed by GitHub ID like repositories. |
| `sessions` | A signed-in session: the SHA-256 of its token, its user and its expiry date ([api.md](api.md#sessions-and-permissions)). |
| `repository_access` | The permission of a user on a repository: `read`, `write` or `admin`, copied from GitHub at each sign-in. |
| `github_checks` | The check run published on GitHub for a run, and the SHA-256 of what was sent last, so an unchanged state is not sent again ([worker.md](worker.md#the-publish-and-approve-jobs)). |

Rules that the schema enforces rather than the code:

- Enumerations (`status`, `unit`, `verdict`, `kind`) are `text` columns with a `CHECK` constraint: adding a value is a one-line migration, and the values are the constants of the code (`bench.VerdictRegression` is `regression`).
- Commit hashes are full lowercase SHA-1 or SHA-256 hashes; a run has `started_at` exactly when a worker took it and `finished_at` exactly when it is over (`done`, `failed` or `cancelled`). A cancelled run never started.
- Deleting a repository deletes its runs, samples, comparisons and findings (`ON DELETE CASCADE`).
- Dates are `timestamptz`, identities are `bigint GENERATED ALWAYS AS IDENTITY`.
- `settings` is a JSON object read into `store.Settings`; a missing field means "the default of benchwatch" (`Resolved`), so defaults can change without a migration.

## Migrations

Migrations live in `migrations/`, named `NNNN_description.sql` and numbered from `0001` without gaps. They are embedded in the binaries (`migrations.FS`) and applied at startup by `store.Migrate`:

- each migration runs in its own transaction with its row in `schema_migrations`, so a failure leaves the previous ones applied and nothing of the failing one;
- an advisory lock (`pg_advisory_lock`) makes the API and the workers wait for each other when they start at the same time;
- a database that has a migration the binary does not know is refused (`ErrSchemaTooNew`): an old binary never runs on a newer schema.

A merged migration is never edited: a change is a new file. Statements that cannot run in a transaction, like `CREATE INDEX CONCURRENTLY`, are not supported.

| Migration | What it adds |
| --- | --- |
| `0001_init.sql` | the data model: `repositories`, `runs`, `samples`, `comparisons`, `findings` |
| `0002_jobs.sql` | the job queue, `jobs` |
| `0003_users.sql` | `users`, `sessions` and `repository_access` |
| `0004_github.sql` | the statuses `waiting` and `cancelled`, and `github_checks` |
| `0005_run_events.sql` | the trigger that announces each new run and each change of status on the channel `run_events` |
| `0006_commit_dates.sql` | `runs.committed_at` |

### Events of the runs

Migration 0005 adds a trigger on `runs`: after an insert, and after an update that changes the status, it sends `pg_notify('run_events', ...)` with `{"run_id": 12, "repository_id": 3, "status": "running"}`. PostgreSQL delivers a notification when its transaction commits, and never if it rolls back, so a listener only hears about what really happened. The worker sends its progress on the same channel with `SendRunEvent` (`{"run_id": 12, "phase": "measuring", "round": 3, "rounds": 10}`). `store.ParseRunEvent` reads both, and `Store.Listen` holds a connection in `LISTEN` for the API ([dashboard.md](dashboard.md#live-progress)).

## Queries

The queries are in `internal/store/queries/*.sql`, one file per table. `make sqlc` runs `sqlc generate`, which checks each query against the schema of the migrations and writes `internal/store/*.sql.go`, `models.go` and `copyfrom.go`: never edit them by hand. Bulk inserts (`InsertSamples`, `InsertFindings`) use the `COPY` protocol.

`make install` installs sqlc; by hand (it needs a C compiler: `sudo dnf install gcc`):

```sh
go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
```

`store.Store` embeds the generated `Queries` and adds `Tx` and `InTx`, which run a function in a transaction (rolled back on error or panic), and `SaveComparison`, which stores a comparison and its findings atomically. A query that expects one row and finds none returns `store.ErrNotFound`.

## Running PostgreSQL and the tests

```sh
make db        # docker compose up -d --wait db: PostgreSQL 18 on localhost:5432
make test-db   # the database tests against it
make test-all  # make db, then vet, lint and every test
```

The database tests need `BENCHWATCH_TEST_DATABASE_URL`, a URL where the user can create databases; each test creates its own database and drops it at the end. Without the variable, or with `-short`, they are skipped, so `make check` works without PostgreSQL.
