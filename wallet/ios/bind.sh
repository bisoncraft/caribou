#!/usr/bin/env bash
# Builds the gomobile-bound framework from wallet/mobile into
# Frameworks/Mobile.xcframework, consumed by the Xcode project (project.yml).
#
# Must run on macOS (the iOS toolchain is Xcode-only).
#
# Prereqs:
#   - Xcode + command line tools.
# gomobile and gobind need no install: they are built from go.mod (see below).
#
# Environment:
#   CARIBOU_XMR=1             include Monero (see below)
#   CARIBOU_ZEC=1             include Zcash (see below); needs Rust with the
#                             targets aarch64-apple-ios, aarch64-apple-ios-sim
#                             and x86_64-apple-ios (rustup target add ...)
#   CARIBOU_SKIP_WEB_BUILD=1  do not rebuild the web bundle first
#   CARIBOU_GO_LDFLAGS        extra Go linker flags; the release scripts use it
#                             to stamp the version
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$here/../.." && pwd)"
out="$here/Frameworks/Mobile.xcframework"

# gomobile shells out to `go` for `go mod tidy` and the build. The root go.mod
# requires a recent Go; with the default GOTOOLCHAIN=auto, a `go` on PATH older
# than that requirement tries to *download* the matching toolchain, which fails
# with a confusing "toolchain not available" error when offline. Pin
# GOTOOLCHAIN=local (unless the caller set one) so the bind uses the installed
# toolchain directly, and fail early with a clear message if it is too old.
: "${GOTOOLCHAIN:=local}"
export GOTOOLCHAIN
need="$(awk '/^go [0-9]/{print $2; exit}' "$repo_root/go.mod")"
have="$(go env GOVERSION)"; have="${have#go}"
if [[ -n "$need" && "$(printf '%s\n%s\n' "$need" "$have" | sort -V | head -1)" != "$need" ]]; then
    echo "error: go.mod requires Go >= $need but 'go' is ${have:-unknown}." >&2
    echo "Install/select a newer Go, or set GOTOOLCHAIN=auto to fetch it (needs network)." >&2
    exit 1
fi

# The Go binary embeds wallet/appserver/mobile/dist (the built JS/CSS bundle).
# This script does not run webpack, so build the web bundle first; otherwise the
# embed picks up only the committed `placeholder` file and the app serves a
# blank page. Set CARIBOU_SKIP_WEB_BUILD=1 to skip (e.g. you just built it).
if [[ "${CARIBOU_SKIP_WEB_BUILD:-}" != "1" ]]; then
    echo "Building web bundle (npm run build in wallet/appserver)..." >&2
    (cd "$repo_root/wallet/appserver" && npm run build)
fi

mkdir -p "$here/Frameworks"
# gomobile refuses to overwrite an existing xcframework directory; clear it.
rm -rf "$out"

cd "$repo_root"

# XMR is opt-in: it links the native libmonero_wallet2_api_c, which must be
# built for the two iOS triples first (wallet/asset/xmr/build-ios.sh) and staged
# as per-triple dylibs. Default builds omit it so a plain ./bind.sh always works.
# Enable with CARIBOU_XMR=1.
#
# Note the split from Android: gomobile binds the Go core as a c-archive, which
# does not resolve -l libraries at bind time (the monero symbols are resolved by
# Xcode when it links the app). So bind.sh does NOT hand the monero library to
# gomobile; it only (a) adds the xmr build tag and (b) assembles the monero
# dylibs into Monero.xcframework so the Xcode project (project.xmr.yml) can embed
# and sign it. See wallet/asset/xmr/cxmr/cgo_ios.go.
tags="mobile"
if [[ "${CARIBOU_ZEC:-}" == "1" ]]; then
    tags="$tags zec"
fi
if [[ "${CARIBOU_XMR:-}" == "1" ]]; then
    tags="$tags xmr"
    xmrlibdir="$repo_root/wallet/asset/xmr/lib"
    dev="$xmrlibdir/ios-arm64/libmonero_wallet2_api_c.dylib"
    sim="$xmrlibdir/ios-arm64-simulator/libmonero_wallet2_api_c.dylib"
    for f in "$dev" "$sim"; do
        if [[ ! -f "$f" ]]; then
            echo "error: CARIBOU_XMR=1 but $f is missing." >&2
            echo "Build the iOS monero libs first: wallet/asset/xmr/build-ios.sh" >&2
            echo "(needs macOS + the Apple SDK provisioned into simplybs)." >&2
            exit 1
        fi
    done

    # Wrap a dylib as a minimal Monero.framework: copy the dylib to the bundle's
    # executable name, retarget its install id to @rpath so the embedded copy is
    # found at runtime, and drop a minimal Info.plist. xcodebuild -create-
    # xcframework then packs the device + simulator frameworks into one bundle
    # and Xcode selects the right slice per destination.
    wrap_framework() { # $1=dylib  $2=out framework dir  $3=SupportedPlatform
        local dylib="$1" fw="$2" platform="$3"
        rm -rf "$fw"; mkdir -p "$fw"
        cp "$dylib" "$fw/Monero"
        install_name_tool -id "@rpath/Monero.framework/Monero" "$fw/Monero"
        # Keep XML comments OUT of the <dict> below. App Store Connect's
        # server-side ingest parser pairs a dict's children positionally (key,
        # value, key, value, ...) and counts a comment node as a child, so each
        # comment shifts the pairing by one and the key after an odd number of
        # them becomes invisible. Nothing local catches it: xcodebuild, plutil
        # and `altool --validate-app` all read the file correctly and the upload
        # reports success. The build then FAILS processing, never reaches
        # TestFlight, and the only place the reason surfaces is
        # `altool --build-status`:
        #   90057 The bundle 'Monero.framework' is missing plist key ...
        #         missing the required key: CFBundleShortVersionString
        #   90056 This bundle Monero.framework is invalid ... missing the
        #         required key: CFBundleVersion
        # The annotations that used to sit inline live here instead:
        #
        # CFBundleShortVersionString is three components maximum. Upstream
        # monero is 0.18.4.6, but validation rejects the fourth: "The value for
        # key CFBundleShortVersionString '0.18.4.6' ... must be a
        # period-separated list of at most three non-negative integers" (409,
        # VALIDATION_ERROR). MoneroUpstreamVersion preserves the exact pin; iOS
        # does not read it, but it keeps the real version discoverable in the
        # shipped bundle. It matches the PIN in ../asset/xmr/build-ios.sh.
        cat > "$fw/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleDevelopmentRegion</key><string>en</string>
  <key>CFBundleExecutable</key><string>Monero</string>
  <key>CFBundleIdentifier</key><string>com.bisoncraft.Monero</string>
  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
  <key>CFBundleName</key><string>Monero</string>
  <key>CFBundlePackageType</key><string>FMWK</string>
  <key>CFBundleShortVersionString</key><string>0.18.4</string>
  <key>CFBundleVersion</key><string>1</string>
  <key>MoneroUpstreamVersion</key><string>0.18.4.6</string>
  <key>MinimumOSVersion</key><string>15.0</string>
  <key>CFBundleSupportedPlatforms</key><array><string>$platform</string></array>
</dict></plist>
PLIST
        # Enforce the rule above rather than trusting it: rediscovering this
        # costs a full archive, upload and processing cycle. (The DOCTYPE is a
        # declaration, not a comment, so it does not match.)
        if grep -q -- '<!--' "$fw/Info.plist"; then
            echo "error: $fw/Info.plist contains an XML comment. App Store" >&2
            echo "processing mis-pairs every key after it; keep comments in" >&2
            echo "bind.sh instead of the plist." >&2
            exit 1
        fi
        plutil -lint "$fw/Info.plist" >/dev/null
    }

    stage="$here/Frameworks/.monero-staging"
    rm -rf "$stage"; mkdir -p "$stage/device" "$stage/sim"
    wrap_framework "$dev" "$stage/device/Monero.framework" "iPhoneOS"
    wrap_framework "$sim" "$stage/sim/Monero.framework" "iPhoneSimulator"

    monoxc="$here/Frameworks/Monero.xcframework"
    rm -rf "$monoxc"
    xcodebuild -create-xcframework \
        -framework "$stage/device/Monero.framework" \
        -framework "$stage/sim/Monero.framework" \
        -output "$monoxc"
    rm -rf "$stage"
    echo "XMR enabled: assembled Monero.xcframework (device + simulator)." >&2
fi

# gomobile and gobind are built from the versions the tool directives in go.mod
# pin, so a bind never depends on whatever happens to be installed. gomobile
# runs gobind from PATH, so both go into a scratch directory placed first on it.
tooldir="$(mktemp -d)"
trap 'rm -rf "$tooldir"' EXIT
go build -o "$tooldir/" golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
PATH="$tooldir:$PATH"

# Device (ios) + Simulator (iossimulator) so the dev loop works on both real
# devices and the Simulator; gomobile packs the slices into one .xcframework.
# arm64 covers modern devices and Apple-silicon simulators.
gomobile bind \
    -target=ios,iossimulator \
    -trimpath \
    -tags "$tags" \
    ${CARIBOU_GO_LDFLAGS:+-ldflags="$CARIBOU_GO_LDFLAGS"} \
    -o "$out" \
    ./wallet/mobile

# Zcash is opt-in as well. zeclib's static library has to reach the app link
# like the monero library, for the same reason (the c-archive leaves its
# symbols undefined), and cgo cannot select it anyway: the device and the
# arm64 simulator builds have the same GOOS and GOARCH. Being static, it is
# merged into the archive of each slice of Mobile.xcframework instead of being
# shipped as a framework of its own, so the Xcode project is the same with or
# without it. The libraries are built for the iOS version project.yml targets.
if [[ "${CARIBOU_ZEC:-}" == "1" ]]; then
    zeclib="$repo_root/wallet/asset/zec/zeclib"
    iosmin="$(awk '/deploymentTarget:/ { f = 1 } f && /iOS:/ { gsub(/"/, "", $2); print $2; exit }' "$here/project.yml")"
    [[ -n "$iosmin" ]] || { echo "error: no iOS deploymentTarget in project.yml" >&2; exit 1; }
    for t in ios/arm64 iossimulator/arm64 iossimulator/amd64; do
        IPHONEOS_DEPLOYMENT_TARGET="$iosmin" "$zeclib/build.sh" --target "$t"
    done
    merged=0
    while IFS= read -r -d '' bin; do
        # The slice directory names the platform: ios-arm64 or
        # ios-arm64_x86_64-simulator.
        plat=ios
        [[ "$bin" == *-simulator/* ]] && plat=iossimulator
        work="$(mktemp -d)"
        thin=()
        for arch in $(lipo -archs "$bin"); do
            case "$arch" in
            arm64) goarch=arm64 ;;
            x86_64) goarch=amd64 ;;
            *) echo "error: unexpected architecture $arch in $bin" >&2; exit 1 ;;
            esac
            lib="$zeclib/lib/${plat}-${goarch}/libzeclib.a"
            lipo "$bin" -thin "$arch" -output "$work/go-$arch.a"
            libtool -static -o "$work/$arch.a" "$work/go-$arch.a" "$lib"
            thin+=("$work/$arch.a")
        done
        lipo -create "${thin[@]}" -output "$bin"
        rm -rf "$work"
        merged=$((merged + 1))
    done < <(find "$out" -path '*/Mobile.framework/Mobile' -type f -print0)
    [[ "$merged" -gt 0 ]] || { echo "error: no Mobile.framework binary found in $out" >&2; exit 1; }
    echo "ZEC enabled: merged zeclib into $merged Mobile.xcframework slices." >&2
fi

echo "Wrote $out"
if [[ "${CARIBOU_XMR:-}" == "1" ]]; then
    echo "XMR: generate the project with the XMR overlay so Xcode links monero:" >&2
    echo "  xcodegen generate --spec project.xmr.yml" >&2
fi
