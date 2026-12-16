#!/usr/bin/env bash
# check-node.sh checks that the node and npm found first in the PATH can
# build the dashboard: programs of Linux, and Node.js 22.12 or newer (the
# engines field of web/package.json). make runs it before npm, and
# scripts/install.sh uses it to know whether to install Node.js.
#
# Under WSL, the PATH ends with the folders of Windows (/mnt/c/...). The
# npm of a Node.js for Windows found there runs the scripts of package.json
# in CMD.EXE, which cannot read the files of WSL, and installs the native
# modules of Windows into web/node_modules: it must not build the dashboard.
#
# Usage: bash scripts/check-node.sh    exits 1 with the problem and its fix
set -euo pipefail

NODE_MIN_VERSION=22.12.0
FIX='sudo dnf install nodejs npm     (or: make install)'

fail() {
	printf 'check-node: %s\n' "$1" >&2
	shift
	printf '  %s\n' "$@" >&2
	exit 1
}

# windows reports whether the program at path $1 belongs to Windows: it
# lives on a drive of Windows, or next to the node.exe of a Node.js for
# Windows (WSL can mount the drives elsewhere than /mnt). Both the path
# found in the PATH and the file it links to count. npm.cmd is no sign:
# the npm package of Linux has one too.
windows() {
	local p
	for p in "$1" "$(readlink -f "$1")"; do
		[[ $p == /mnt/[a-z]/* || $p == *.exe ]] && return 0
		[ -e "$(dirname "$p")/node.exe" ] && return 0
	done
	return 1
}

for tool in node npm; do
	path=$(command -v "$tool") || fail "$tool is missing. Install the Node.js of Fedora:" "$FIX"
	windows "$path" || continue
	# A program of Linux further in the PATH only needs to come first.
	linux=
	while IFS= read -r other; do
		if ! windows "$other"; then
			linux=$other
			break
		fi
	done < <(type -ap "$tool")
	if [ -n "$linux" ]; then
		fail "$tool is the one of Windows: $path" \
			"Under WSL, it runs the scripts in CMD.EXE, which cannot read the files of WSL." \
			"The one of Linux, $linux, comes later in the PATH: put $(dirname "$linux") first, in ~/.bashrc."
	fi
	fail "$tool is the one of Windows: $path" \
		"Under WSL, it runs the scripts in CMD.EXE, which cannot read the files of WSL." \
		"Install the Node.js of Fedora, which comes before Windows in the PATH:" "$FIX"
done

version=$(node --version)
version=${version#v}
if [ "$(printf '%s\n%s\n' "$version" "$NODE_MIN_VERSION" | sort -V | sed -n 1p)" != "$NODE_MIN_VERSION" ]; then
	fail "Node.js $version is too old: the dashboard needs $NODE_MIN_VERSION or newer. On Fedora:" \
		"sudo dnf install nodejs24 nodejs24-npm"
fi
