-- name: UpsertRepository :one
-- UpsertRepository creates the repository, or updates its name, owner,
-- installation and default branch if its GitHub ID is already known.
-- Settings are kept.
INSERT INTO repositories (github_id, owner, name, installation_id, default_branch)
VALUES (@github_id, @owner, @name, @installation_id, @default_branch)
ON CONFLICT (github_id) DO UPDATE
SET owner = excluded.owner,
    name = excluded.name,
    installation_id = excluded.installation_id,
    default_branch = excluded.default_branch,
    updated_at = now()
RETURNING *;

-- name: GetRepository :one
SELECT * FROM repositories WHERE id = @id;

-- name: GetRepositoryByGitHubID :one
SELECT * FROM repositories WHERE github_id = @github_id;

-- name: GetRepositoryByName :one
-- GetRepositoryByName ignores case, like GitHub.
SELECT * FROM repositories
WHERE lower(owner) = lower(@owner) AND lower(name) = lower(@name);

-- name: ListRepositories :many
SELECT * FROM repositories ORDER BY lower(owner), lower(name), id;

-- name: UpdateRepositorySettings :one
UPDATE repositories
SET settings = @settings, updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeleteRepositoriesOfInstallation :execrows
-- DeleteRepositoriesOfInstallation removes the repositories of a deleted
-- installation, with all their runs.
DELETE FROM repositories WHERE installation_id = @installation_id;

-- name: AddInstalledRepository :one
-- AddInstalledRepository creates or updates a repository that an
-- installation of the App reaches. Installation events do not tell the
-- default branch: a new repository gets main, a known one keeps its own,
-- until a push or a pull request event tells it.
INSERT INTO repositories (github_id, owner, name, installation_id)
VALUES (@github_id, @owner, @name, @installation_id)
ON CONFLICT (github_id) DO UPDATE
SET owner = excluded.owner,
    name = excluded.name,
    installation_id = excluded.installation_id,
    updated_at = now()
RETURNING *;

-- name: DeleteRepositoryByGitHubID :execrows
-- DeleteRepositoryByGitHubID removes a repository that the App can no
-- longer reach, with all its runs.
DELETE FROM repositories WHERE github_id = @github_id;

-- name: ListRepositoriesByGitHubIDs :many
SELECT * FROM repositories WHERE github_id = ANY (@github_ids::bigint[]) ORDER BY id;
