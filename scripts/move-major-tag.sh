#!/usr/bin/env bash
# move-major-tag.sh points the tag of a major version, like v1, at the
# version tag $1, like v1.2.3, and pushes it: "uses: malo-42/benchwatch@v1"
# then gets the latest 1.x version. The Release workflow runs it after
# each release. A pre-release (v1.3.0-rc.1), or a version older than the
# latest one of its major (a fix of an older line), leaves the tag alone.
#
# Usage: scripts/move-major-tag.sh vX.Y.Z    (REMOTE: origin by default)
set -euo pipefail

tag=${1:?usage: scripts/move-major-tag.sh vX.Y.Z}
remote=${REMOTE:-origin}

if [[ ! $tag =~ ^v([0-9]+)\.[0-9]+\.[0-9]+$ ]]; then
	echo "$tag is not a final version: no major tag moves"
	exit 0
fi
major=v${BASH_REMATCH[1]}
# The latest final version of this major on the remote.
latest=$(git ls-remote --tags --refs "$remote" "refs/tags/$major.*" |
	sed 's|.*refs/tags/||' | grep -E "^$major\.[0-9]+\.[0-9]+$" | sort -V | tail -n 1)
if [ "$latest" != "$tag" ]; then
	echo "$tag is older than $latest: $major stays where it is"
	exit 0
fi
git tag --force "$major" "$tag^{commit}" >/dev/null
git push --quiet --force "$remote" "refs/tags/$major"
echo "$major now points at $tag ($(git rev-parse --short "$major"))"
