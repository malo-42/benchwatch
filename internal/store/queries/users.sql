-- name: UpsertUser :one
-- UpsertUser creates or updates the user with this GitHub ID: a renamed
-- GitHub account keeps its row.
INSERT INTO users (github_id, login, name, avatar_url)
VALUES (@github_id, @login, @name, @avatar_url)
ON CONFLICT (github_id) DO UPDATE
SET login = EXCLUDED.login, name = EXCLUDED.name, avatar_url = EXCLUDED.avatar_url, updated_at = now()
RETURNING *;

-- name: GetUser :one
SELECT * FROM users WHERE id = @id;

-- name: CreateSession :exec
INSERT INTO sessions (token_hash, user_id, expires_at)
VALUES (@token_hash, @user_id, @expires_at);

-- name: GetSessionUser :one
-- GetSessionUser returns the user of a session that has not expired.
SELECT sqlc.embed(users), sessions.expires_at
FROM sessions JOIN users ON users.id = sessions.user_id
WHERE sessions.token_hash = @token_hash AND sessions.expires_at > now();

-- name: DeleteSession :execrows
DELETE FROM sessions WHERE token_hash = @token_hash;

-- name: DeleteExpiredSessions :execrows
DELETE FROM sessions WHERE expires_at <= now();

-- name: SetRepositoryAccess :exec
INSERT INTO repository_access (user_id, repository_id, permission)
VALUES (@user_id, @repository_id, @permission)
ON CONFLICT (user_id, repository_id) DO UPDATE
SET permission = EXCLUDED.permission, updated_at = now();

-- name: DeleteRepositoryAccess :execrows
DELETE FROM repository_access WHERE user_id = @user_id AND repository_id = @repository_id;

-- name: ListUserRepositories :many
-- ListUserRepositories returns the repositories the user can see, sorted by
-- owner and name, after the cursor (after_owner, after_name, after_id) if
-- it is given.
SELECT sqlc.embed(repositories), repository_access.permission
FROM repositories JOIN repository_access ON repository_access.repository_id = repositories.id
WHERE repository_access.user_id = @user_id
  AND (sqlc.narg(after_id)::bigint IS NULL
       OR (lower(repositories.owner), lower(repositories.name), repositories.id)
          > (sqlc.narg(after_owner)::text, sqlc.narg(after_name)::text, sqlc.narg(after_id)::bigint))
ORDER BY lower(repositories.owner), lower(repositories.name), repositories.id
LIMIT @max_rows;

-- name: GetUserRepository :one
-- GetUserRepository returns a repository and the permission of the user on
-- it. No row: the repository does not exist or the user cannot see it.
SELECT sqlc.embed(repositories), repository_access.permission
FROM repositories JOIN repository_access ON repository_access.repository_id = repositories.id
WHERE repository_access.user_id = @user_id AND repositories.id = @repository_id;

-- name: DeleteUserAccess :execrows
-- DeleteUserAccess removes every repository access of the user, before a
-- sign-in writes them again.
DELETE FROM repository_access WHERE user_id = @user_id;
