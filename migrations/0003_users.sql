-- Users of the dashboard, their sessions, and the repositories they can
-- see. Users sign in with GitHub; repository_access mirrors their GitHub
-- permissions and is refreshed at each sign-in.

CREATE TABLE users (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    github_id  bigint NOT NULL UNIQUE,
    login      text NOT NULL CHECK (login <> ''),
    name       text NOT NULL DEFAULT '',
    avatar_url text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- A session is found by the SHA-256 of its token. The token itself only
-- lives in the cookie of the user: reading this table gives no access.
CREATE TABLE sessions (
    token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
    user_id    bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    CHECK (expires_at > created_at)
);
CREATE INDEX sessions_user ON sessions (user_id);
CREATE INDEX sessions_expires ON sessions (expires_at);

-- read: see the results; write: request runs; admin: change the settings.
CREATE TABLE repository_access (
    user_id       bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    repository_id bigint NOT NULL REFERENCES repositories (id) ON DELETE CASCADE,
    permission    text NOT NULL CHECK (permission IN ('read', 'write', 'admin')),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, repository_id)
);
CREATE INDEX repository_access_repository ON repository_access (repository_id);

-- The history of a benchmark reads the finished runs of a repository,
-- newest first.
CREATE INDEX runs_repository_finished ON runs (repository_id, finished_at DESC, id DESC)
WHERE status = 'done';
