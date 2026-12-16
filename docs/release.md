# Releasing benchwatch

benchwatch follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html). A version is a Git tag, `v1.2.3`, on a commit of `main`. Pushing the tag is the only manual step: GitHub Actions builds and publishes the rest.

## What changes the version

| Change | Version |
| --- | --- |
| A route, a field or an error code of the API removed or renamed, an environment variable renamed, an option or an exit code of `bw` changed, a migration that drops data | major: `2.0.0` |
| A new feature, route, field, variable or option, a new migration that keeps the data | minor: `1.1.0` |
| A fix, a dependency update, documentation | patch: `1.0.1` |

## Steps

1. On a branch, move the entries of `## [Unreleased]` in [CHANGELOG.md](../CHANGELOG.md) to a new section `## [1.1.0] - 2027-01-15`, and update the links at the bottom of the file:

   ```markdown
   [Unreleased]: https://github.com/malo-42/benchwatch/compare/v1.1.0...HEAD
   [1.1.0]: https://github.com/malo-42/benchwatch/compare/v1.0.0...v1.1.0
   ```

2. Commit it as `chore(release): 1.1.0`, open a pull request, and merge it once the CI is green.
3. Tag the merge commit on `main` and push the tag:

   ```sh
   git switch main && git pull
   git tag -a v1.1.0 -m v1.1.0
   git push origin v1.1.0
   ```

4. Once the Release workflow is green, publish the release on the GitHub Marketplace ([below](#the-github-marketplace)).

## What the Release workflow does

[.github/workflows/release.yml](../.github/workflows/release.yml) runs for each tag `v*.*.*`:

1. **The images.** It builds the API and the worker for `linux/amd64` and `linux/arm64` from the [Dockerfile](../Dockerfile), and pushes them to the GitHub Container Registry of the repository, tagged `1.1.0`, `1.1`, `1` and `latest`:

   ```sh
   docker pull ghcr.io/malo-42/benchwatch-api:1.1.0
   docker pull ghcr.io/malo-42/benchwatch-worker:1.1.0
   ```

   Go cross-compiles both platforms in the build stage, so nothing is emulated. The build context includes `.git`, so the binaries know their version.

2. **The release.** Once both images are pushed, it runs [scripts/dist.sh](../scripts/dist.sh), which builds `bw` for Linux and macOS, on amd64 and arm64, and packs each binary with the README and the license in `bw_1.1.0_<os>_<arch>.tar.gz`, with their SHA-256 in `checksums.txt`. It stops if a binary does not report the version of the tag. Then it creates the GitHub release of the tag, whose notes are the section of the version in `CHANGELOG.md` followed by the install commands.

3. **The major tag.** [scripts/move-major-tag.sh](../scripts/move-major-tag.sh) points the tag `v1` at the new version and pushes it, so that workflows with `uses: malo-42/benchwatch@v1` get it. A pre-release (`v1.2.0-rc.1`), or a fix of an older line (`v1.0.2` after `v1.1.0`), leaves it alone; `v2.0.0` creates `v2`. To move it by hand, run the script with the version, from a clone that can push tags.

There is no build of `bw` for Windows: it stops the benchmarks with their process group, which Windows lacks. Under Windows, WSL runs the Linux archive.

### When a job fails

A job can fail for a reason outside the repository, such as GitHub Actions or a registry that is down. The workflows already pull the images of Docker Hub from `mirror.gcr.io`, the copy that Google keeps of it, because Docker Hub can refuse the pulls of the runners (`unauthorized: incorrect username or password`, while the workflows never sign in to Docker Hub): BuildKit has `mirror.gcr.io` as a mirror of `docker.io`, and the CI runs [scripts/pull-from-mirror.sh](../scripts/pull-from-mirror.sh). Re-run the run of the tag: in **Actions**, open it, then **Re-run jobs**, **Re-run all jobs**, or with the GitHub CLI:

```sh
gh run list --workflow release.yml --limit 3
gh run rerun <run id>
```

The jobs run again with the workflow and the code of the tag. Re-running every job is safe: pushing the same images again changes nothing, and the release is only created once both images are pushed. When the fix needs a commit, do not move the tag: release a patch version, such as `v1.1.1`, with the steps above.

At the first release, GitHub creates the two packages of the images. If they are private, anyone who pulls them must sign in: make them public under **Package settings**, **Change visibility**.

### The GitHub Marketplace

The action is listed on the GitHub Marketplace as [Go benchmark regression check (benchwatch)](https://github.com/marketplace/actions/go-benchmark-regression-check-benchwatch), the `name` of [action.yml](../action.yml). That name must stay unique on GitHub: no other action, and no user or organization, may have it.

GitHub has no API to publish a release on the Marketplace, so it is the one step done by hand, on the release that the workflow created. Never draft a release by hand for a version tag: `gh release create` in the workflow would then fail, because the release would already exist.

1. Open the release on GitHub: **Releases**, then the version, such as `v1.1.0`.
2. Click **Edit** (the pencil at the top right).
3. Under **Release Action**, tick **Publish this Action to the GitHub Marketplace**. The check of `action.yml` must say that everything looks good.
4. The first time, pick the categories: **Continuous integration** first, then **Testing**.
5. Change nothing else, the tag, title, notes and files included, and click **Update release**.

Each release is published on the Marketplace on its own: repeat these steps for each version that the Marketplace should show. Publishing needs two-factor authentication on the account, and the GitHub Marketplace Developer Agreement accepted once.

## Checking a release locally

`make dist` runs the same script, for the tag of the current commit, in `dist/`:

```console
$ git switch --detach v1.1.0
$ make dist
dist: bw_1.1.0_linux_amd64
dist: bw_1.1.0_linux_arm64
dist: bw_1.1.0_darwin_amd64
dist: bw_1.1.0_darwin_arm64
dist: the files of v1.1.0 are in /home/you/benchwatch/dist
$ tar -xzf dist/bw_1.1.0_linux_amd64.tar.gz -O bw_1.1.0_linux_amd64/bw > /tmp/bw && chmod +x /tmp/bw && /tmp/bw version
bw v1.1.0 (commit 3f1c2a9, go1.27.5)
```

`make dist VERSION=v1.1.0` names the version explicitly. Built from a commit that is not the tag, or with uncommitted changes, the binaries carry another version, and the script refuses to go on.

## The GitHub Action

The [action](github-action.md) is the root of this repository. Users pin it to a tag, like `malo-42/benchwatch@v1.1.0`, and it builds `bw` from the code of that tag: a new tag is all it takes to publish it.
