#!/usr/bin/env bash
# install.sh sets up everything needed to build and test benchwatch on
# Fedora, natively or under WSL 2: the system packages, Go, golangci-lint,
# sqlc, Node.js (for the dashboard) and Docker Engine. It only installs what is missing or outdated, so it
# can be run again at any time. It calls sudo itself when it needs to.
#
# Usage: make install    (or: bash scripts/install.sh)
#
# Environment:
#   DRY_RUN=1          print the commands that would change the system, run none
#   INSTALL_DOCKER=0   leave Docker alone
#   INSTALL_NODE=0     leave Node.js alone (only the dashboard needs it)
#   GO_VERSION         Go version (default: the toolchain directive of go.mod,
#                      or its go directive)
#   GOLANGCI_LINT_VERSION, SQLC_VERSION
#                      pinned tool versions (defaults below)
#   GO_DOWNLOAD_URL    where Go archives and the JSON list of their checksums
#                      are downloaded (default: https://go.dev/dl)
set -euo pipefail

GOLANGCI_LINT_VERSION=${GOLANGCI_LINT_VERSION:-2.16.0}
SQLC_VERSION=${SQLC_VERSION:-1.31.1}
GO_DOWNLOAD_URL=${GO_DOWNLOAD_URL:-https://go.dev/dl}
DOCKER_REPO_FILE=https://download.docker.com/linux/fedora/docker-ce.repo
INSTALL_DOCKER=${INSTALL_DOCKER:-1}
INSTALL_NODE=${INSTALL_NODE:-1}
NODE_MIN_VERSION=22.12.0 # Vite 8 and Vitest 5
DRY_RUN=${DRY_RUN:-0}

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
GO_VERSION=${GO_VERSION:-$(sed -n 's/^toolchain go\([0-9][0-9.]*\)$/\1/p' "$root/go.mod")}
GO_VERSION=${GO_VERSION:-$(sed -n 's/^go \([0-9][0-9.]*\)$/\1/p' "$root/go.mod")}
GOROOT_DIR=/usr/local/go

notes=()   # what the user still has to do, printed at the end
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

say() { printf '\n==> %s\n' "$*"; }
ok() { printf '    %s\n' "$*"; }
warn() { printf '    warning: %s\n' "$*" >&2; }
die() {
	printf 'install: %s\n' "$*" >&2
	exit 1
}

# run runs a command that changes the system, or prints it with DRY_RUN=1.
run() {
	if [ "$DRY_RUN" = 1 ]; then
		printf '    +'
		printf ' %q' "$@"
		printf '\n'
	else
		"$@"
	fi
}

# go_sha256 prints the SHA-256 of the Go archive $1, read from the list of
# every release that go.dev publishes in JSON: go.dev/dl serves no checksum
# files. Without spaces, and with one line per field, the layout of the
# JSON does not matter: in each file, "filename" comes before "sha256".
go_sha256() {
	fetch "$GO_DOWNLOAD_URL/?mode=json&include=all" "$tmp/go-releases.json"
	tr -d ' \t\r\n' <"$tmp/go-releases.json" | sed 's/[,{}]/\n/g' | awk -v file="$1" '
		$0 == "\"filename\":\"" file "\"" { found = 1; next }
		found && sub(/^"sha256":"/, "") { sub(/"$/, ""); print; exit }
	'
}

# version_ge reports whether version $1 is at least version $2.
version_ge() {
	[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | sed -n 1p)" = "$2" ]
}

# fetch downloads URL $1 to file $2.
fetch() {
	curl -fsSL --retry 3 --proto-redir '=https' -o "$2" "$1" || die "cannot download $1"
}

need_dnf() {
	command -v dnf >/dev/null || die "$1 is missing and dnf is not available: install it by hand (this script automates Fedora only)"
}

is_wsl() {
	[ -n "${WSL_DISTRO_NAME:-}" ] || grep -qi microsoft /proc/sys/kernel/osrelease 2>/dev/null
}

# --- checks ------------------------------------------------------------------

[ -n "$GO_VERSION" ] || die "cannot read the Go version of $root/go.mod"
if [ "$(id -u)" -eq 0 ]; then
	[ -z "${SUDO_USER:-}" ] || die "run this script as yourself, without sudo: it calls sudo when needed"
	sudo=()
else
	command -v sudo >/dev/null || die "sudo is missing"
	sudo=(sudo)
fi
user=$(id -un)
case $(uname -m) in
x86_64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die "unsupported architecture: $(uname -m)" ;;
esac
os=unknown
if [ -r /etc/os-release ]; then
	# shellcheck source=/dev/null
	os=$(. /etc/os-release && printf '%s %s' "${NAME:-}" "${VERSION_ID:-}")
fi
platform=$os
if is_wsl; then
	platform="$os (WSL)"
fi
mode=
if [ "$DRY_RUN" = 1 ]; then
	mode=", dry run: nothing is changed"
fi
printf 'benchwatch setup on %s, %s, user %s%s\n' "$platform" "$arch" "$user" "$mode"
orig_path=$PATH

# --- system packages -----------------------------------------------------------

say "System packages"
missing=()
for cmd in git make gcc tar gzip curl; do
	command -v "$cmd" >/dev/null || missing+=("$cmd")
done
if [ ${#missing[@]} -eq 0 ]; then
	ok "git, make, gcc, tar, gzip and curl are installed"
else
	need_dnf "${missing[*]}"
	ok "installing ${missing[*]}"
	run "${sudo[@]}" dnf install -y "${missing[@]}"
fi

# --- Go ------------------------------------------------------------------------

say "Go $GO_VERSION"
current=
if [ -x "$GOROOT_DIR/bin/go" ]; then
	current=$(cd / && GOTOOLCHAIN=local "$GOROOT_DIR/bin/go" env GOVERSION 2>/dev/null || true)
	current=${current#go}
fi
if [ -n "$current" ] && version_ge "$current" "$GO_VERSION"; then
	ok "Go $current is installed in $GOROOT_DIR"
else
	file=go$GO_VERSION.linux-$arch.tar.gz
	ok "installing $file into $GOROOT_DIR${current:+ (replaces Go $current)}"
	if [ "$DRY_RUN" = 1 ]; then
		run curl -fsSLO "$GO_DOWNLOAD_URL/$file"
	else
		sum=$(go_sha256 "$file")
		[[ $sum =~ ^[0-9a-f]{64}$ ]] || die "no SHA-256 for $file in the list of $GO_DOWNLOAD_URL"
		fetch "$GO_DOWNLOAD_URL/$file" "$tmp/$file"
		printf '%s  %s\n' "$sum" "$tmp/$file" | sha256sum -c --status ||
			die "checksum mismatch for $file: download it again"
		ok "checksum verified ($sum)"
	fi
	run "${sudo[@]}" rm -rf "$GOROOT_DIR"
	run "${sudo[@]}" tar -C "$(dirname "$GOROOT_DIR")" -xzf "$tmp/$file"
fi
if command -v rpm >/dev/null && rpm -q golang >/dev/null 2>&1; then
	warn "the Fedora golang package is installed too, and its settings differ from go.dev (no module proxy, no automatic toolchain). Remove it with: sudo dnf remove golang"
fi

# Where go install puts binaries: GOBIN, or the bin directory of the first GOPATH entry.
go_bin_dir=$HOME/go/bin
if [ -x "$GOROOT_DIR/bin/go" ]; then
	gobin=$(cd / && GOTOOLCHAIN=local "$GOROOT_DIR/bin/go" env GOBIN GOPATH)
	first=$(printf '%s\n' "$gobin" | sed -n 1p)
	gopath=$(printf '%s\n' "$gobin" | sed -n 2p)
	if [ -n "$first" ]; then
		go_bin_dir=$first
	elif [ -n "$gopath" ]; then
		go_bin_dir=${gopath%%:*}/bin
	fi
fi
export PATH="$GOROOT_DIR/bin:$go_bin_dir:$PATH"

# --- PATH ----------------------------------------------------------------------

say "PATH"
rc=$HOME/.bashrc
home_bin=${go_bin_dir/#$HOME/\$HOME}
if grep -qsF "$GOROOT_DIR/bin" "$rc" && { grep -qsF "$go_bin_dir" "$rc" || grep -qsF "$home_bin" "$rc"; }; then
	ok "$rc already adds $GOROOT_DIR/bin and $home_bin"
else
	ok "adding $GOROOT_DIR/bin and $home_bin to the PATH in $rc"
	# $PATH stays literal: it is expanded by the shell that reads the file.
	# shellcheck disable=SC2016
	block=$(printf '\n# Go and the tools installed with go install (added by benchwatch scripts/install.sh)\nexport PATH="%s/bin:%s:$PATH"\n' "$GOROOT_DIR" "$home_bin")
	if [ "$DRY_RUN" = 1 ]; then
		printf '    + append to %s:%s\n' "$rc" "$block"
	else
		printf '%s\n' "$block" >>"$rc"
	fi
	notes+=("Open a new terminal, or run: source ~/.bashrc (the PATH changed).")
fi

# --- golangci-lint -------------------------------------------------------------

say "golangci-lint $GOLANGCI_LINT_VERSION"
have=
if [ -x "$go_bin_dir/golangci-lint" ]; then
	have=$("$go_bin_dir/golangci-lint" version 2>/dev/null | sed -n 's/.*has version v\{0,1\}\([0-9][0-9.]*\).*/\1/p')
fi
if [ "$have" = "$GOLANGCI_LINT_VERSION" ]; then
	ok "golangci-lint $have is installed in $go_bin_dir"
else
	name=golangci-lint-$GOLANGCI_LINT_VERSION-linux-$arch
	base=https://github.com/golangci/golangci-lint/releases/download/v$GOLANGCI_LINT_VERSION
	ok "installing $name into $go_bin_dir${have:+ (replaces $have)}"
	if [ "$DRY_RUN" = 1 ]; then
		run curl -fsSLO "$base/$name.tar.gz"
		run install -m 0755 "$name/golangci-lint" "$go_bin_dir/golangci-lint"
	else
		fetch "$base/$name.tar.gz" "$tmp/$name.tar.gz"
		fetch "$base/golangci-lint-$GOLANGCI_LINT_VERSION-checksums.txt" "$tmp/lint-checksums.txt"
		(cd "$tmp" && grep -E "  $name\.tar\.gz$" lint-checksums.txt | sha256sum -c --status) ||
			die "checksum mismatch for $name.tar.gz: download it again"
		ok "checksum verified"
		tar -C "$tmp" -xzf "$tmp/$name.tar.gz"
		mkdir -p "$go_bin_dir"
		install -m 0755 "$tmp/$name/golangci-lint" "$go_bin_dir/golangci-lint"
	fi
fi
found=$(PATH=$orig_path command -v golangci-lint || true)
if [ -n "$found" ] && [ "$found" != "$go_bin_dir/golangci-lint" ]; then
	warn "another golangci-lint comes first in the PATH: $found. Remove it, or make sure $go_bin_dir comes first."
fi

# --- sqlc ----------------------------------------------------------------------

say "sqlc $SQLC_VERSION"
have=
if [ -x "$go_bin_dir/sqlc" ]; then
	have=$("$go_bin_dir/sqlc" version 2>/dev/null || true)
	have=${have#v}
fi
if [ "$have" = "$SQLC_VERSION" ]; then
	ok "sqlc $have is installed in $go_bin_dir"
else
	# go install checks the source against the Go checksum database.
	ok "building sqlc v$SQLC_VERSION with go install, it takes a minute or two${have:+ (replaces $have)}"
	(cd / && run env CGO_ENABLED=1 go install "github.com/sqlc-dev/sqlc/cmd/sqlc@v$SQLC_VERSION")
fi

# --- Node.js -------------------------------------------------------------------

# Only the dashboard (web/) needs Node.js: make web and make web-check.
# Its build is committed, so that building the Go binaries does not.
say "Node.js $NODE_MIN_VERSION or newer"
node_version() {
	if command -v node >/dev/null; then
		node --version 2>/dev/null | sed 's/^v//' || true
	fi
}
if [ "$INSTALL_NODE" = 0 ]; then
	ok "skipped (INSTALL_NODE=0)"
else
	have=$(node_version)
	if [ -n "$have" ] && version_ge "$have" "$NODE_MIN_VERSION" && command -v npm >/dev/null; then
		ok "Node.js $have and npm $(npm --version 2>/dev/null) are installed"
	else
		need_dnf "Node.js"
		ok "installing Node.js and npm${have:+ (Node.js $have is too old)}"
		run "${sudo[@]}" dnf install -y nodejs
		have=$(node_version)
		if [ "$DRY_RUN" != 1 ] && { [ -z "$have" ] || ! version_ge "$have" "$NODE_MIN_VERSION" || ! command -v npm >/dev/null; }; then
			warn "Node.js ${have:-is missing}${have:+ is too old}, or npm is missing: install the stream 24, with sudo dnf install nodejs24 nodejs24-npm"
			notes+=("Install Node.js $NODE_MIN_VERSION or newer with npm (sudo dnf install nodejs24 nodejs24-npm), for make web and make web-check.")
		fi
	fi
fi

# --- Docker --------------------------------------------------------------------

say "Docker"
docker_ready() { docker info >/dev/null 2>&1; }
in_group() { [[ " $1 " == *" docker "* ]]; }
if [ "$INSTALL_DOCKER" = 0 ]; then
	ok "skipped (INSTALL_DOCKER=0)"
elif docker_ready && docker compose version >/dev/null 2>&1; then
	ok "Docker $(docker version --format '{{.Server.Version}}' 2>/dev/null) is running, with Compose $(docker compose version --short 2>/dev/null)"
elif command -v docker >/dev/null && [[ $(readlink -f "$(command -v docker)") == *docker-desktop* ]]; then
	warn "docker comes from Docker Desktop, which is not running or not shared with this distribution"
	notes+=("Start Docker Desktop on Windows, turn on Settings > Resources > WSL integration for this distribution, then run make install again.")
else
	if ! command -v docker >/dev/null; then
		need_dnf "Docker"
		if [ ! -f /etc/yum.repos.d/docker-ce.repo ]; then
			ok "adding the Docker repository"
			run "${sudo[@]}" curl -fsSL --proto '=https' -o /etc/yum.repos.d/docker-ce.repo "$DOCKER_REPO_FILE"
		fi
		ok "installing Docker Engine and the Compose plugin"
		run "${sudo[@]}" dnf install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
	elif ! docker compose version >/dev/null 2>&1; then
		if command -v rpm >/dev/null && rpm -q docker-ce >/dev/null 2>&1; then
			ok "installing the Compose plugin"
			run "${sudo[@]}" dnf install -y docker-compose-plugin
		else
			warn "docker compose is missing: install the Compose v2 plugin of your Docker"
		fi
	fi
	if [ -d /run/systemd/system ]; then
		ok "starting Docker now and at every boot"
		run "${sudo[@]}" systemctl enable --now docker
	elif is_wsl; then
		if grep -qsE '^[[:space:]]*systemd[[:space:]]*=[[:space:]]*true' /etc/wsl.conf; then
			ok "systemd is enabled in /etc/wsl.conf, but WSL has not been restarted since"
		else
			ok "enabling systemd in /etc/wsl.conf, so that Docker starts with WSL"
			if grep -qsE '^[[:space:]]*systemd[[:space:]]*=' /etc/wsl.conf; then
				run "${sudo[@]}" sed -i -E 's/^[[:space:]]*systemd[[:space:]]*=.*/systemd=true/' /etc/wsl.conf
			elif grep -qs '^\[boot\]' /etc/wsl.conf; then
				run "${sudo[@]}" sed -i '/^\[boot\]/a systemd=true' /etc/wsl.conf
			else
				run "${sudo[@]}" sh -c 'printf "\n[boot]\nsystemd=true\n" >> /etc/wsl.conf'
			fi
		fi
		notes+=("Restart WSL so that systemd starts Docker: in Windows PowerShell, run 'wsl --shutdown', reopen this terminal, then run make install again.")
	else
		warn "systemd is not running: start the Docker daemon yourself (sudo dockerd)"
	fi
	if [ "$(id -u)" -ne 0 ]; then
		if ! in_group "$(id -nG "$user")"; then
			ok "adding $user to the docker group (it gives root-equivalent access to Docker)"
			run "${sudo[@]}" usermod -aG docker "$user"
			notes+=("Log out and back in (under WSL: close every terminal of the distribution), or run 'newgrp docker', so that the docker group applies.")
		elif ! in_group "$(id -nG)"; then
			ok "$user is in the docker group, but this session started before"
			notes+=("Log out and back in (under WSL: close every terminal of the distribution), or run 'newgrp docker', so that the docker group applies.")
		fi
	fi
fi

# --- summary -------------------------------------------------------------------

say "Summary"
show() { printf '    %-14s %s\n' "$1" "$2"; }
show go "$(cd / && GOTOOLCHAIN=local go env GOVERSION 2>/dev/null || echo missing)"
lint=$("$go_bin_dir/golangci-lint" version 2>/dev/null | sed -n 's/.*has version \([^ ]*\).*/\1/p' || true)
show golangci-lint "${lint:-missing}"
show sqlc "$("$go_bin_dir/sqlc" version 2>/dev/null || echo missing)"
if [ "$INSTALL_NODE" != 0 ]; then
	show node "$(node --version 2>/dev/null || echo missing)"
fi
if [ "$INSTALL_DOCKER" != 0 ]; then
	if docker_ready; then
		show docker "$(docker version --format '{{.Server.Version}}' 2>/dev/null)"
	else
		show docker "not reachable yet, see below"
	fi
fi
if [ ${#notes[@]} -gt 0 ]; then
	printf '\nTo finish:\n'
	for n in "${notes[@]}"; do
		printf '  - %s\n' "$n"
	done
	printf '\nThen run make test-all.\n'
else
	printf '\nAll set: run make test-all.\n'
fi
