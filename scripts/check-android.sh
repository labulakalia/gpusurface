#!/bin/sh
# Compile the backend and Go platform tests with the Android NDK. The library
# has no cgo source; purego v0.11.3's Android loader itself requires cgo.
set -eu
ndk_dir=${1:-${ANDROID_NDK_HOME:-${ANDROID_NDK_ROOT:-}}}
if [ -z "$ndk_dir" ]; then
    echo 'Usage: check-android.sh /path/to/android-ndk (or set ANDROID_NDK_HOME)' >&2
    exit 1
fi
case $(uname -s) in
    Linux) host_tag=linux-x86_64 ;;
    Darwin) host_tag=darwin-x86_64 ;;
    *) echo 'Use an NDK Linux or macOS host.' >&2; exit 1 ;;
esac
repo_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
check_dir=$(mktemp -d "${TMPDIR:-/tmp}/gpusurface-android.XXXXXX")
trap 'rm -rf "$check_dir"' EXIT HUP INT TERM
cd "$repo_dir"
for arch in arm64 amd64; do
    case $arch in
        arm64) target=aarch64-linux-android26 ;;
        amd64) target=x86_64-linux-android26 ;;
    esac
    compiler="$ndk_dir/toolchains/llvm/prebuilt/$host_tag/bin/$target-clang"
    if [ ! -x "$compiler" ]; then
        echo "NDK compiler not found: $compiler" >&2
        exit 1
    fi
    CC="$compiler" GOOS=android GOARCH=$arch CGO_ENABLED=1 go build ./...
    CC="$compiler" GOOS=android GOARCH=$arch CGO_ENABLED=1 go test -c -o "$check_dir/tests-$arch" .
    echo "PASS: Android API 26 / $arch backend and Go tests compiled (not executed)"
done
