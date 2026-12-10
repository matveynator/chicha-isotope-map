#!/bin/sh
set -eu

fail() { printf '%s\n' "$*" >&2; exit 1; }

[ "$(id -u)" -eq 0 ] || fail "Run this installer as root."

case "$(uname -s)" in
    Linux) platform=linux ;;
    Darwin) platform=darwin ;;
    FreeBSD) platform=freebsd ;;
    OpenBSD) platform=openbsd ;;
    NetBSD) platform=netbsd ;;
    *) fail "No release build for $(uname -s)." ;;
esac
machine=$(uname -m)
if [ "$platform" = darwin ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
    machine=arm64
fi
case "$machine" in
    x86_64|amd64) architecture=amd64 ;;
    aarch64|arm64|evbarm) architecture=arm64 ;;
    i386|i486|i586|i686) architecture=386 ;;
    *) fail "No release build for $platform/$machine." ;;
esac

download() {
    if command -v curl >/dev/null 2>&1; then
        curl -fLsS --proto '=https' --proto-redir '=https' "$1" -o "$2"
    elif command -v fetch >/dev/null 2>&1; then
        fetch -q -o "$2" "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -q -O "$2" "$1"
    elif command -v ftp >/dev/null 2>&1; then
        ftp -o "$2" "$1"
    else
        fail "Install curl, fetch, wget or ftp to download the release."
    fi
}

checksum() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum < "$1" | awk 'NR == 1 {print $1}'
    elif command -v sha256 >/dev/null 2>&1; then
        sha256 -q "$1"
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 < "$1" | awk 'NR == 1 {print $1}'
    else
        fail "A SHA-256 checksum utility is required."
    fi
}

umask 077
workdir=$(mktemp -d "${TMPDIR:-/tmp}/chicha-install.XXXXXXXX")
trap 'rm -rf "$workdir"' 0
trap 'exit 1' HUP INT TERM
release=https://github.com/matveynator/chicha-isotope-map/releases/download/stable-release
asset=chicha-isotope-map_${platform}_${architecture}
download "$release/SHA256SUMS" "$workdir/SHA256SUMS"
expected=$(awk -v asset="$asset" '$2 == asset {print $1; matches++} END {if (matches != 1) exit 1}' "$workdir/SHA256SUMS") ||
    fail "This release does not contain $platform/$architecture."
[ "${#expected}" -eq 64 ] || fail "Invalid checksum in the release manifest."
download "$release/$asset" "$workdir/$asset"
actual=$(checksum "$workdir/$asset")
[ "$expected" = "$actual" ] || fail "SHA-256 verification failed for $asset."
chmod 700 "$workdir/$asset"

case "${1-}" in
    --uninstall|-uninstall) "$workdir/$asset" "$@" ;;
    *)
        # A shell reading this script from a pipe needs a separate input for the wizard.
        if ( : </dev/tty ) 2>/dev/null; then
            "$workdir/$asset" --install "$@" </dev/tty
        else
            "$workdir/$asset" --install "$@"
        fi
        ;;
esac
