#!/usr/bin/env bash
# Builds the files of a release into dist/: an archive of bw for each
# platform with the README and the license, their SHA-256 checksums in
# checksums.txt, and the release notes in notes.md, taken from the section
# of the version in CHANGELOG.md. Linux and macOS only: bw stops the
# benchmarks with their process group, which Windows lacks (WSL runs the
# Linux archive).
#
#   scripts/dist.sh v1.0.0        (or: make dist VERSION=v1.0.0)
#
# The Release workflow runs it for each tag. Run it from a clean checkout
# of the tag: Go stamps the version into bw from the tag of the commit, and
# the script stops if the binaries were not stamped with this version.
# DIST_DIR changes the output directory.
set -euo pipefail

die() {
	echo "dist: $*" >&2
	exit 1
}

[ $# -eq 1 ] || die "usage: scripts/dist.sh <version, like v1.0.0>"
version=$1
[ -n "$version" ] || die "no version: give one (make dist VERSION=v1.0.0) or run it on the commit of a tag"
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "$version is not a version like v1.0.0"
cd "$(dirname "$0")/.."
for tool in go tar sha256sum; do
	command -v "$tool" >/dev/null || die "$tool is missing"
done

module=$(go list -m)
out=${DIST_DIR:-dist}
platforms="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"

# The notes first: a version missing from CHANGELOG.md stops everything.
notes=$(awk -v head="## [${version#v}]" '
	/^## \[/ { if (found) exit; found = index($0, head) == 1; next }
	found
' CHANGELOG.md)
[ -n "${notes//[[:space:]]/}" ] || die "CHANGELOG.md has no section [${version#v}]"
repository=${GITHUB_REPOSITORY:-${module#github.com/}}
# A relative link of CHANGELOG.md, like docs/release.md, would point under
# the page of the release: link the file of the repository at this tag.
notes=$(sed -E "s#\]\(([A-Za-z0-9._][^):]*)\)#](https://github.com/$repository/blob/$version/\1)#g" <<<"$notes")

rm -rf "$out"
mkdir -p "$out"
out=$(cd "$out" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for platform in $platforms; do
	goos=${platform%/*} goarch=${platform#*/}
	name=bw_${version#v}_${goos}_${goarch}
	echo "dist: $name"
	mkdir "$tmp/$name"
	CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go build -trimpath -o "$tmp/$name/bw" ./cmd/bw
	stamped=$(go version -m "$tmp/$name/bw" | awk '$1 == "mod" { print $3 }')
	[ "$stamped" = "$version" ] ||
		die "bw was stamped $stamped, not $version: build from a clean checkout of the tag $version"
	cp README.md LICENSE "$tmp/$name/"
	tar -C "$tmp" -czf "$out/$name.tar.gz" "$name"
done
(cd "$out" && sha256sum -- *.tar.gz >checksums.txt)

cat >"$out/notes.md" <<EOF
$notes

### Install

Install bw with Go, or download the archive of your platform below, Linux or macOS (WSL under Windows), and check it against \`checksums.txt\`:

\`\`\`sh
go install $module/cmd/bw@$version
\`\`\`

The images of the API and the worker, for amd64 and arm64:

\`\`\`sh
docker pull ghcr.io/$repository-api:${version#v}
docker pull ghcr.io/$repository-worker:${version#v}
\`\`\`
EOF
echo "dist: the files of $version are in $out"
