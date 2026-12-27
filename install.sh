#!/bin/sh
# OpenAlgo CLI installer for macOS and Linux.
#
#   curl -fsSL https://raw.githubusercontent.com/marketcalls/openalgo-cli/main/install.sh | sh
#
# Environment overrides:
#   OPENALGO_CLI_VERSION   release tag to install (default: latest), e.g. v0.0.1
#   OPENALGO_INSTALL_DIR   install directory (default: /usr/local/bin, or ~/.local/bin if not writable)
#   OPENALGO_NO_SKILL      set to 1 to skip installing the skill for coding agents
set -eu

REPO="marketcalls/openalgo-cli"
BINARY="openalgo"

err() {
	echo "error: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || err "$1 is required"
}

need uname
need tar
if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL "$1"; }
	download() { curl -fsSL -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -qO- "$1"; }
	download() { wget -qO "$2" "$1"; }
else
	err "curl or wget is required"
fi

# latest_tag resolves the newest release from the github.com/.../releases/latest
# redirect, which is not subject to the GitHub API's 60 requests/hour limit
# for anonymous clients (shared or NAT'd IPs exhaust it quickly). The API is
# the fallback.
latest_tag() {
	tag=""
	if command -v curl >/dev/null 2>&1; then
		url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" 2>/dev/null) || url=""
	else
		url=$(wget -q -O /dev/null --server-response "https://github.com/$REPO/releases/latest" 2>&1 |
			awk '/^ *[Ll]ocation: /{loc=$2} END{print loc}')
	fi
	case "$url" in
	*/releases/tag/*) tag="${url##*/}" ;;
	esac
	if [ -z "$tag" ]; then
		tag=$(fetch "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null |
			sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)
	fi
	printf '%s' "$tag" | tr -d '\r'
}

# check_macos stops where the program would not start. v0.0.3 was the last version for
# macOS 11.
check_macos() {
	case "$num" in 0.0.*) return 0 ;; esac
	macos=$(sw_vers -productVersion 2>/dev/null) || macos=""
	case "${macos%%.*}" in
	"" | *[!0-9]*) return 0 ;; # not known, so the system has to decide
	esac
	[ "${macos%%.*}" -lt 12 ] || return 0
	err "OpenAlgo CLI $version needs macOS 12 or newer, and this is macOS $macos. Nothing was changed.
To install the last version for macOS 11:
  curl -fsSL https://raw.githubusercontent.com/$REPO/main/install.sh | OPENALGO_CLI_VERSION=v0.0.3 sh"
}

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
darwin | linux) ;;
*) err "unsupported OS: $os (on Windows use install.ps1)" ;;
esac

arch=$(uname -m)
case "$arch" in
x86_64 | amd64) arch="amd64" ;;
arm64 | aarch64) arch="arm64" ;;
*) err "unsupported architecture: $arch" ;;
esac
# A terminal that runs translated on Apple silicon calls the computer an Intel one.
if [ "$os/$arch" = darwin/amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
	arch="arm64"
fi

version="${OPENALGO_CLI_VERSION:-}"
if [ -z "$version" ]; then
	version=$(latest_tag)
	[ -n "$version" ] || err "could not determine the latest release; set OPENALGO_CLI_VERSION"
fi
case "$version" in
[0-9]*) version="v$version" ;;
esac
num="${version#v}"
[ "$os" != darwin ] || check_macos

# Before the download, so that a folder that cannot be used costs no time.
dir="${OPENALGO_INSTALL_DIR:-}"
if [ -z "$dir" ]; then
	if [ -w /usr/local/bin ]; then
		dir=/usr/local/bin
	else
		dir="$HOME/.local/bin"
	fi
fi
if ! mkdir -p "$dir" || ! [ -w "$dir" ]; then
	err "cannot write to $dir. Set OPENALGO_INSTALL_DIR to a folder of yours, or run this with sudo"
fi
dir=$(CDPATH="" cd -- "$dir" && pwd)
# mv would put the program into such a folder, under a name nobody looks for. The
# server's own folder is often called openalgo.
if [ -d "$dir/$BINARY" ]; then
	err "$dir/$BINARY is a folder, so the program cannot be installed under that name. Nothing was changed. Set OPENALGO_INSTALL_DIR to another folder, such as $HOME/.local/bin"
fi

archive="openalgo-cli_${num}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$version"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading $BINARY $version ($os/$arch)..."
download "$base/$archive" "$tmp/$archive" || err "download failed: $base/$archive"
download "$base/checksums.txt" "$tmp/checksums.txt" || err "download failed: $base/checksums.txt"

expected=$(grep " $archive\$" "$tmp/checksums.txt" | awk '{print $1}')
[ -n "$expected" ] || err "no checksum for $archive"
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$tmp/$archive" | awk '{print $1}')
else
	actual=$(shasum -a 256 "$tmp/$archive" | awk '{print $1}')
fi
[ "$expected" = "$actual" ] || err "checksum mismatch for $archive"

tar -xzf "$tmp/$archive" -C "$tmp" "$BINARY"

# The new file takes the place of the old one in one step. A window that is still open
# goes on with the old one, and a full disk leaves it as it was.
new="$dir/.$BINARY.new.$$"
trap 'rm -rf "$tmp" "$new"' EXIT
install -m 0755 "$tmp/$BINARY" "$new"
mv -f "$new" "$dir/$BINARY"

echo "Installed $BINARY $version to $dir/$BINARY"

# path_line prints what to run once, so that every new terminal window finds the folder.
path_line() {
	case "${SHELL:-}" in
	*/fish)
		echo "fish_add_path '$dir'"
		return
		;;
	*/zsh) file=.zshrc ;;
	*/bash) if [ "$os" = darwin ]; then file=.bash_profile; else file=.bashrc; fi ;;
	*) file=.profile ;;
	esac
	echo "echo 'export PATH=\"$dir:\$PATH\"' >> ~/$file"
}

# How to start it from this window.
run="$BINARY"
case ":$PATH:" in
*":$dir:"*)
	first=$(command -v "$BINARY" || true)
	if [ -n "$first" ] && [ "$first" != "$dir/$BINARY" ] && ! cmp -s "$first" "$dir/$BINARY"; then
		echo "Note: this shell finds another $BINARY first: $first"
		run="$dir/$BINARY"
	fi
	;;
*)
	echo "Note: $dir is not on your PATH yet. Run this once, then open a new terminal window:"
	echo "  $(path_line)"
	run="$dir/$BINARY"
	;;
esac

# Teach the coding agents on this machine to use the CLI. The install is
# already done, so nothing here may fail it. Releases without the skill
# command are left alone.
if [ "${OPENALGO_NO_SKILL:-0}" = 0 ] && "$dir/$BINARY" skill --help >/dev/null 2>&1 </dev/null; then
	if [ -n "${SUDO_USER:-}" ] && [ "$(id -u)" = 0 ]; then
		echo "Note: to install the skill for coding agents, run this without sudo: $run skill install"
	else
		"$dir/$BINARY" skill install </dev/null ||
			echo "Note: the skill for coding agents was not installed. To try again: $run skill install"
	fi
fi
if [ -d "${OPENALGO_CONFIG_DIR:-$HOME/.config/openalgo}/profiles" ]; then
	echo "What is new: https://github.com/$REPO/releases/tag/$version"
else
	echo "Next: $run profile login"
fi
