#!/bin/sh
# Install hac (Harness as Code) from GitHub Releases.
#
#   curl -fsSL https://github.com/ArtemyKessler/harness-as-a-code/releases/latest/download/install.sh | sh
#   curl -fsSL .../install.sh | sh -s -- --version v0.1.0 --dir ~/.local/bin
#
# Options (or environment variables):
#   --version <tag>  HAC_VERSION      release tag to install (default: the latest release)
#   --dir <path>     HAC_INSTALL_DIR  where to put hac (default: /usr/local/bin if writable, else ~/.local/bin)
#
# The binary is checked against the release's SHA256SUMS before it is installed.
set -eu

REPO="ArtemyKessler/harness-as-a-code"
version="${HAC_VERSION:-}"
dir="${HAC_INSTALL_DIR:-}"

say() { printf 'hac-install: %s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }

while [ $# -gt 0 ]; do
	case "$1" in
	--version) [ $# -ge 2 ] || die "--version needs a value"; version="$2"; shift 2 ;;
	--version=*) version="${1#*=}"; shift ;;
	--dir) [ $# -ge 2 ] || die "--dir needs a value"; dir="$2"; shift 2 ;;
	--dir=*) dir="${1#*=}"; shift ;;
	-h|--help)
		cat <<'EOF'
Install hac from GitHub Releases.
  --version <tag>  (HAC_VERSION)      release tag to install (default: the latest release)
  --dir <path>     (HAC_INSTALL_DIR)  install directory (default: /usr/local/bin if writable, else ~/.local/bin)
EOF
		exit 0 ;;
	*) die "unknown option: $1" ;;
	esac
done

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) die "unsupported OS $(uname -s): hac runs on Linux and macOS (on Windows, use WSL 2)" ;;
esac
case "$(uname -m)" in
x86_64|amd64) arch=amd64 ;;
aarch64|arm64) arch=arm64 ;;
*) die "unsupported architecture $(uname -m): hac is built for amd64 and arm64" ;;
esac

# HAC_DOWNLOAD_URL: a mirror of the release assets (a directory URL holding hac-<os>-<arch> and SHA256SUMS).
releases="https://github.com/$REPO/releases"
if [ -n "$version" ]; then
	case "$version" in v*) ;; *) version="v$version" ;; esac
fi
if [ -n "${HAC_DOWNLOAD_URL:-}" ]; then
	base="${HAC_DOWNLOAD_URL%/}"
elif [ -z "$version" ]; then
	base="$releases/latest/download"
else
	base="$releases/download/$version"
fi

# https only (redirects included), unless a mirror is given explicitly
if command -v curl >/dev/null 2>&1; then
	if [ -n "${HAC_DOWNLOAD_URL:-}" ]; then
		fetch() { curl -fsSL -o "$2" "$1"; }
	else
		fetch() { curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 -o "$2" "$1"; }
	fi
elif command -v wget >/dev/null 2>&1; then
	if [ -n "${HAC_DOWNLOAD_URL:-}" ]; then
		fetch() { wget -q -O "$2" "$1"; }
	else
		fetch() { wget -q --https-only -O "$2" "$1"; }
	fi
else
	die "curl or wget is required"
fi
if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	die "sha256sum or shasum is required to verify the download"
fi

tmp="$(mktemp -d 2>/dev/null || mktemp -d -t hac-install)"
trap 'rm -rf "$tmp"' EXIT INT TERM

asset="hac-$os-$arch"
say "downloading $asset (${version:-latest})"
fetch "$base/$asset" "$tmp/$asset" || die "download failed: $base/$asset"
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || die "download failed: $base/SHA256SUMS"

want="$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")"
[ -n "$want" ] || die "$asset is not listed in SHA256SUMS"
got="$(sha256 "$tmp/$asset")"
[ "$want" = "$got" ] || die "checksum mismatch for $asset: expected $want, got $got"
chmod 0755 "$tmp/$asset"

if [ -z "$dir" ]; then
	if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		dir=/usr/local/bin
	else
		dir="$HOME/.local/bin"
	fi
fi
mkdir -p "$dir" || die "cannot create $dir"
[ -w "$dir" ] || die "$dir is not writable: pass --dir, or run with sudo"
mv -f "$tmp/$asset" "$dir/hac"
say "installed $("$dir/hac" version | head -n 1) to $dir/hac"

case ":$PATH:" in
*":$dir:"*) ;;
*) say "note: $dir is not on PATH; add it, e.g. export PATH=\"$dir:\$PATH\"" ;;
esac

if ! command -v docker >/dev/null 2>&1; then
	say "note: Docker 26 or newer is needed for the sandbox (hac up); docker was not found"
else
	dv="$(docker version -f '{{.Server.Version}}' 2>/dev/null || true)"
	case "$dv" in
	"") say "note: the Docker daemon is not reachable; start it before hac up" ;;
	[0-9].*|1[0-9].*|2[0-5].*) say "note: Docker $dv is too old for the sandbox: hac needs Docker 26 or newer" ;;
	esac
fi
