// This code is available on the terms of the project LICENSE.md file,
// also available online at https://blueoakcouncil.org/license/1.0.0.

//go:build zec

package ffi

// The Rust backend is linked statically, so a binary built with it has no
// extra shared library to ship. Each platform's library is built and staged
// by build.sh --target, and the system libraries after it are the ones rustc
// lists for that target's static library (build.sh prints them:
// native-static-libs).
//
// GOOS=android satisfies the linux constraint, so the Linux lines exclude it.
// iOS has no line: gomobile binds it as a static archive, which leaves these
// symbols for the app link, and wallet/ios/bind.sh merges the library into
// that archive.

/*
#cgo CFLAGS: -I${SRCDIR}
#cgo linux,!android,amd64 LDFLAGS: ${SRCDIR}/../../lib/linux-amd64/libzeclib.a
#cgo linux,!android,arm64 LDFLAGS: ${SRCDIR}/../../lib/linux-arm64/libzeclib.a
#cgo linux,!android LDFLAGS: -lgcc_s -lutil -lrt -lpthread -lm -ldl
#cgo android,arm64 LDFLAGS: ${SRCDIR}/../../lib/android-arm64/libzeclib.a
#cgo android,amd64 LDFLAGS: ${SRCDIR}/../../lib/android-amd64/libzeclib.a
#cgo android LDFLAGS: -ldl -llog -lunwind -lm -lc
#cgo darwin,!ios,amd64 LDFLAGS: ${SRCDIR}/../../lib/darwin-amd64/libzeclib.a
#cgo darwin,!ios,arm64 LDFLAGS: ${SRCDIR}/../../lib/darwin-arm64/libzeclib.a
#cgo darwin,!ios LDFLAGS: -liconv -lSystem -lc -lm
#cgo windows,amd64 LDFLAGS: ${SRCDIR}/../../lib/windows-amd64/libzeclib.a
#cgo windows LDFLAGS: -lbcrypt -ladvapi32 -lkernel32 -lntdll -luserenv -lws2_32 -ldbghelp
*/
import "C"
