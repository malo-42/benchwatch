#!/usr/bin/env bash
# pull-from-mirror.sh pulls official images of Docker Hub from mirror.gcr.io,
# the copy of Docker Hub that Google keeps, and tags them with their Docker
# Hub name. docker compose, docker build and the Docker tests then find them
# on the machine and do not ask Docker Hub. The CI runs it because Docker
# Hub can refuse the pulls of GitHub runners, for example with
# "unauthorized: incorrect username or password". An image missing from the
# mirror is pulled from Docker Hub.
#
# Usage: scripts/pull-from-mirror.sh [IMAGE...]
#
# Without IMAGE, it pulls the images of Docker Hub that benchwatch uses:
# golang at the GO_VERSION of the Dockerfile, which is also the image of the
# sandbox containers, and the image of the db service of docker-compose.yml.
set -euo pipefail

MIRROR=${MIRROR:-mirror.gcr.io}
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

die() {
	printf 'pull-from-mirror: %s\n' "$*" >&2
	exit 1
}

if [ $# -eq 0 ]; then
	go_version=$(sed -n 's/^ARG GO_VERSION=//p' "$root/Dockerfile")
	db=$(sed -n '/^  db:$/,/^  [a-z]/s/^    image: //p' "$root/docker-compose.yml")
	[ -n "$go_version" ] && [ -n "$db" ] || die "cannot read the images of the Dockerfile and docker-compose.yml"
	set -- "golang:$go_version" "$db"
fi
for image in "$@"; do
	# Official images only: name:tag, served as library/name by Docker Hub.
	[[ $image =~ ^[a-z0-9._-]+:[A-Za-z0-9._-]+$ ]] || die "$image is not an official image of Docker Hub (name:tag)"
	if docker pull --quiet "$MIRROR/library/$image" >/dev/null; then
		docker tag "$MIRROR/library/$image" "$image"
		echo "$image: pulled from $MIRROR"
	else
		echo "$image: missing from $MIRROR, pulling it from Docker Hub" >&2
		docker pull --quiet "$image" >/dev/null
		echo "$image: pulled from Docker Hub"
	fi
done
