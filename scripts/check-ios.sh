#!/bin/sh
# Compile the purego iOS backend and Go platform tests on macOS.
# No gpusurface C/Objective-C source is compiled. purego v0.11.3 still needs
# CGO_ENABLED=1 for the Go iOS runtime. This script does not run device tests.
set -eu
if [ "$(uname -s)" != Darwin ]; then
    echo 'iOS compilation requires macOS with Xcode and Apple SDKs.' >&2
    exit 1
fi
repo_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
check_dir=$(mktemp -d "${TMPDIR:-/tmp}/gpusurface-ios.XXXXXX")
trap 'rm -rf "$check_dir"' EXIT HUP INT TERM
cat > "$check_dir/cc" <<'CC'
#!/bin/sh
exec xcrun --sdk "$GS_IOS_SDK" clang -target "$GS_IOS_TARGET" -isysroot "$GS_IOS_SYSROOT" "$@"
CC
chmod +x "$check_dir/cc"
cd "$repo_dir"
for sdk in iphoneos iphonesimulator; do
    GS_IOS_SDK=$sdk
    GS_IOS_SYSROOT=$(xcrun --sdk "$sdk" --show-sdk-path)
    if [ "$sdk" = iphoneos ]; then
        GS_IOS_TARGET=arm64-apple-ios13.0
    else
        GS_IOS_TARGET=arm64-apple-ios13.0-simulator
    fi
    export GS_IOS_SDK GS_IOS_SYSROOT GS_IOS_TARGET
    CC="$check_dir/cc" GOOS=ios GOARCH=arm64 CGO_ENABLED=1 go build .
    CC="$check_dir/cc" GOOS=ios GOARCH=arm64 CGO_ENABLED=1 go test -c -o "$check_dir/tests-$sdk" .
    echo "PASS: iOS/arm64 $sdk purego package and Go platform tests compiled"
done
