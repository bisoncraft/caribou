#!/usr/bin/env bash
# Shared helpers for the release/package-*.sh scripts. Sourced, never run.
#
# Each package script has two halves. The host half parses arguments, exports
# the requested git ref into release/out/<version>/src, stages the XMR
# libraries next to it, and re-invokes the same script inside the
# caribou-builder image with `--stage build`. The container half does the
# build, signing and packaging. Everything the container half needs arrives as
# environment variables, so it never touches git.
#
# Zcash's Rust library is compiled in stages of its own before that
# (zeclib_stages): the build scripts and procedural macros of a few hundred
# crates run there, next to no credential and no other stage's cache, and
# the build stage only copies the finished library into the export.
#
# Directory layout (release/out is gitignored):
#   out/<version>/src/        clean export of the ref being built
#   out/<version>/COMMIT      the exact commit that was exported
#   out/<version>/<os>/       per-platform outputs and staging
#   out/<version>/cli/        command-line archives (package-cli.sh)
#   out/<version>/zeclib/     zeclib's library per target (zeclib_stages)
#   out/<version>/dist/       collected artifacts, SHA256SUMS (release.sh)
#   out/.cache/               Go, npm and Electron caches shared across runs,
#                             and the cargo download cache and zeclib's
#                             target directory, which only the zeclib
#                             stages see
#   out/.gradle/              Gradle's home for one Android build, emptied at its start
#
# Credentials are read from release/.env/env.sh (see env.example). A stage
# sees only the ones its script names (run_stage), and the files among them
# read-only under /secrets.

# Several variables here are consumed by the scripts that source this file.
# shellcheck disable=SC2034

set -euo pipefail

RELEASE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${RELEASE_DIR}/.." && pwd)"
ENV_DIR="${RELEASE_DIR}/.env"
IMAGE=""          # set by select_image; CARIBOU_BUILDER_IMAGE overrides
BASE="${BASE:-}"  # Ubuntu release of the builder image (22.04 or 24.04); the
                  # container half receives it from run_stage's environment
APP="caribou-desktop"
CLI_APP="caribou"
# Oldest macOS the binaries run on: Electron's floor, and the minimum OS
# version of the arm64 XMR dylib.
MACOS_DEPLOYMENT_TARGET="13.0"
GO_VERSION_SYMBOL="github.com/bisoncraft/caribou/wallet/app.Version"
HOMEPAGE="https://github.com/bisoncraft/caribou"

log() { printf '==> %s\n' "$*" >&2; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

in_container() { [[ -n "${CARIBOU_IN_CONTAINER:-}" ]]; }

# Options every package script accepts. Platform-specific flags fall through
# to EXTRA_ARGS for the caller to handle.
common_usage() {
	cat <<USAGE
  vX.Y.Z[-pre]       release tag to build; the version is derived from it
  --ref <commit>     build this commit instead of the tag (or with no tag at
                     all, in which case the version is <nearest tag>-dev.<sha>)
  --dirty            build the working tree, uncommitted changes included
                     (development only; the version gets a .dirty suffix)
  --xmr-libs <dir>   take libmonero_wallet2_api_c from <dir>/<platform>/
                     instead of wallet/asset/xmr/lib/
  --no-sign          skip code signing
  --no-notarize      skip Apple notarization (macOS only)
  --build-image      rebuild the ${IMAGE} docker image first
  --no-xmr           build without Monero support. Pipeline testing only:
                     every release carries the xmr tag
  --no-zec           build without Zcash support, skipping the Rust build
                     of zeclib. Pipeline testing only: every release
                     carries the zec tag
USAGE
}

parse_common_args() {
	TAG="" REF="" DIRTY=0 NO_SIGN=0 NO_NOTARIZE=0 NO_XMR=0 NO_ZEC=0 XMR_LIBS="" BUILD_IMAGE=0
	EXTRA_ARGS=()
	while [[ $# -gt 0 ]]; do
		case "$1" in
		-h | --help) usage; exit 0 ;;
		--ref) REF="$2"; shift 2 ;;
		--dirty) DIRTY=1; REF="${REF:-HEAD}"; shift ;;
		--xmr-libs) XMR_LIBS="$(cd "$2" && pwd)"; shift 2 ;;
		--no-sign) NO_SIGN=1; shift ;;
		--no-notarize) NO_NOTARIZE=1; shift ;;
		--no-xmr) NO_XMR=1; shift ;;
		--no-zec) NO_ZEC=1; shift ;;
		--build-image) BUILD_IMAGE=1; shift ;;
		v[0-9]*)
			# The first tag-shaped argument is the tag. A later one is a value
			# of the caller's own option, such as a notes file named after
			# the release.
			if [[ -z "$TAG" ]]; then TAG="$1"; else EXTRA_ARGS+=("$1"); fi
			shift
			;;
		*) EXTRA_ARGS+=("$1"); shift ;;
		esac
	done
	[[ -n "$TAG" || -n "$REF" ]] || die "a release tag (vX.Y.Z), --ref <commit> or --dirty is required"
	[[ "$DIRTY" == 1 && -n "$TAG" ]] && die "--dirty cannot be combined with a release tag"
	return 0
}

# resolve_version derives every version form from the tag or ref:
#   VERSION      1.2.0-rc1            full semver, stamped into the binaries
#   VERSION_NUM  1.2.0                numeric core (Windows file and product version)
#   PRERELEASE   rc1                  empty for a final release
#   VERSION_DEB  1.2.0~rc1            DEBIAN/control only: dpkg orders ~rc1 before 1.2.0
#   COMMIT       full sha of what is exported
resolve_version() {
	if [[ -n "$TAG" ]]; then
		[[ "$TAG" =~ ^v([0-9]+\.[0-9]+\.[0-9]+)(-[0-9A-Za-z.]+)?$ ]] ||
			die "tag must look like v1.2.0 or v1.2.0-rc1, got $TAG"
		git -C "$REPO_ROOT" rev-parse -q --verify "refs/tags/${TAG}^{commit}" >/dev/null ||
			die "tag $TAG not found in $REPO_ROOT"
		VERSION_NUM="${BASH_REMATCH[1]}"
		PRERELEASE="${BASH_REMATCH[2]#-}"
		VERSION="${TAG#v}"
		: "${REF:=$TAG}"
		COMMIT="$(git -C "$REPO_ROOT" rev-parse "${REF}^{commit}")"
		if [[ "$COMMIT" != "$(git -C "$REPO_ROOT" rev-parse "${TAG}^{commit}")" ]]; then
			# A different commit stamped with the tag's version: mark it as
			# build metadata so the binary says where it really came from.
			VERSION="${VERSION}+g${COMMIT:0:10}"
		fi
	else
		COMMIT="$(git -C "$REPO_ROOT" rev-parse "${REF}^{commit}")" || die "unknown ref $REF"
		local base
		base="$(git -C "$REPO_ROOT" describe --tags --abbrev=0 --match 'v[0-9]*' "$COMMIT" 2>/dev/null || echo v0.0.0)"
		[[ "$base" =~ ^v([0-9]+\.[0-9]+\.[0-9]+) ]] || die "cannot parse nearest tag $base"
		VERSION_NUM="${BASH_REMATCH[1]}"
		PRERELEASE="dev.${COMMIT:0:10}"
		[[ "$DIRTY" == 1 ]] && PRERELEASE+=".dirty"
		VERSION="${VERSION_NUM}-${PRERELEASE}"
	fi
	VERSION_DEB="${VERSION/-/\~}"
	OUT_DIR="${RELEASE_DIR}/out/${VERSION}"
	SRC_DIR="${OUT_DIR}/src"
	log "version ${VERSION} from ${REF} (${COMMIT:0:10})"
}

# lock_version: take the lock on out/<version>, held by this shell for the
# rest of the run. Whatever writes to that directory, or reads artifacts out
# of it to send them somewhere, holds it.
lock_version() {
	mkdir -p "$OUT_DIR"
	exec 9>"${OUT_DIR}/.lock"
	flock -n 9 || die "another build or upload of ${VERSION} is running in ${OUT_DIR}"
}

export_source() {
	# The package scripts share out/<version>/src, so two of them building the
	# same version at once would clobber each other (release.sh runs the
	# platforms in sequence).
	lock_version
	rm -rf "$SRC_DIR"
	mkdir -p "$SRC_DIR"
	if [[ "$DIRTY" == 1 ]]; then
		# Tracked plus untracked-but-not-ignored files, as they are on disk.
		# A tracked file deleted from the working tree is still in the index,
		# so the list is filtered to paths that exist.
		log "exporting the working tree (dirty) to ${SRC_DIR}"
		git -C "$REPO_ROOT" ls-files -z --cached --others --exclude-standard |
			(cd "$REPO_ROOT" && while IFS= read -r -d '' f; do
				if [[ -e "$f" || -L "$f" ]]; then printf '%s\0' "$f"; fi
			done) |
			tar -C "$REPO_ROOT" --null -T - -cf - | tar -x -C "$SRC_DIR"
		printf '%s (dirty)\n' "$COMMIT" >"${OUT_DIR}/COMMIT"
		return 0
	fi
	log "exporting ${COMMIT:0:10} to ${SRC_DIR}"
	git -C "$REPO_ROOT" archive --format=tar "$COMMIT" | tar -x -C "$SRC_DIR"
	printf '%s\n' "$COMMIT" >"${OUT_DIR}/COMMIT"
}

# check_xmr_lib <platform> <file> <sums>: find the prebuilt monero_c library
# <platform>/<file> and verify it against the SHA256SUMS file <sums>. Sets
# XMR_LIB_SRC to the library's path.
check_xmr_lib() {
	local platform="$1" file="$2" sums="$3"
	XMR_LIB_SRC="${XMR_LIBS:-${REPO_ROOT}/wallet/asset/xmr/lib}/${platform}/${file}"
	[[ -f "$XMR_LIB_SRC" ]] || die "XMR library not found: $XMR_LIB_SRC
Build or fetch it (wallet/asset/xmr/lib/README.md) or pass --xmr-libs <dir>."
	local want got
	want="$(awk -v p="${platform}/${file}" '$2 == p { print $1 }' "$sums")"
	got="$(sha256sum "$XMR_LIB_SRC" | cut -d' ' -f1)"
	if [[ -z "$want" ]]; then
		warn "SHA256SUMS at ${REF} has no entry for ${platform}/${file}; using it unverified"
	elif [[ "$want" != "$got" ]]; then
		die "${platform}/${file} does not match SHA256SUMS at ${REF}
  want ${want}
  got  ${got}"
	else
		log "XMR library ${platform}/${file} verified"
	fi
}

# stage_xmr_libs <platform> <file>: copy the prebuilt monero_c library into the
# export, verifying it against the SHA256SUMS committed at the ref being built.
# That file is the trust anchor for the libraries (see wallet/asset/xmr/lib/
# README.md); a release binary must not link a library the tree does not pin.
stage_xmr_libs() {
	local platform="$1" file="$2"
	if [[ "$NO_XMR" == 1 ]]; then
		warn "building without XMR (--no-xmr)"
		return 0
	fi
	check_xmr_lib "$platform" "$file" "${SRC_DIR}/wallet/asset/xmr/lib/SHA256SUMS"
	install -Dm644 "$XMR_LIB_SRC" "${SRC_DIR}/wallet/asset/xmr/lib/${platform}/${file}"
}

load_env() {
	# shellcheck disable=SC1091
	[[ -f "${ENV_DIR}/env.sh" ]] && source "${ENV_DIR}/env.sh"
	return 0
}

version_le() { [[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -1)" == "$1" ]]; }

# linux_base_for_lib <libmonero_wallet2_api_c.so>...: the oldest Ubuntu base
# whose glibc and libstdc++ can link every given prebuilt library. The
# libraries set the Linux packages' floor, so the binaries are built on the
# oldest base able to link them, and the floor falls on its own once
# libraries built against an older glibc arrive. readelf reads the symbol
# versions of an ELF file for any architecture; the host's objdump reads only
# its own. Prints the base; diagnostics go to stderr.
linux_base_for_lib() {
	local syms glibc cxx
	syms="$(for so in "$@"; do readelf --dyn-syms -W "$so"; done)"
	glibc="$(grep -oE 'GLIBC_[0-9.]+' <<<"$syms" | sort -Vu | tail -1)"
	cxx="$(grep -oE 'GLIBCXX_[0-9.]+' <<<"$syms" | sort -Vu | tail -1)"
	glibc="${glibc#GLIBC_}"; cxx="${cxx#GLIBCXX_}"
	log "XMR library needs glibc ${glibc:-?} and libstdc++ ${cxx:-(none)}"
	if version_le "${glibc:-0}" 2.35 && version_le "${cxx:-0}" 3.4.30; then
		echo 22.04
	elif version_le "${glibc:-0}" 2.39 && version_le "${cxx:-0}" 3.4.33; then
		echo 24.04
	else
		die "the XMR library needs glibc ${glibc} / libstdc++ ${cxx}, newer than any supported builder base"
	fi
}

# select_image [base]: choose the builder image. The Linux package dictates
# the base (linux_base_for_lib); the other platforms take whatever labeled
# builder image already exists, or 22.04, since their toolchains do not
# depend on it. CARIBOU_BUILDER_IMAGE overrides everything.
select_image() {
	local want="${1:-}"
	if [[ -n "${CARIBOU_BUILDER_IMAGE:-}" ]]; then
		IMAGE="$CARIBOU_BUILDER_IMAGE"; BASE="${want:-22.04}"
		return 0
	fi
	if [[ -z "$want" ]]; then
		want="$(docker image ls --filter label=caribou.builder=1 --format '{{.Tag}}' 2>/dev/null | sort -V | tail -1)"
		want="${want:-22.04}"
	fi
	BASE="$want"
	IMAGE="caribou-builder:${BASE}"
}

build_image() {
	# The build context is the Xcode staging directory, not the repo: the image
	# needs nothing from the tree except a staged xip, and the scripts are
	# mounted at run time so they never go stale inside the image.
	# CARIBOU_XCODE_DIR points it at another checkout's staging directory, so
	# a worktree can build against a xip staged once in the main clone.
	local ctx="${CARIBOU_XCODE_DIR:-${REPO_ROOT}/wallet/asset/xmr/xcode}"
	# A rebuild under the same tag leaves the previous image untagged, where
	# the label listing below no longer finds it, so note it first.
	local previous
	previous="$(docker image inspect --format '{{.Id}}' "$IMAGE" 2>/dev/null || true)"
	log "building docker image ${IMAGE} on ubuntu:${BASE} (Xcode staging dir: ${ctx})"
	docker build -f "${RELEASE_DIR}/Dockerfile" -t "$IMAGE" \
		--build-arg "UBUNTU=${BASE}" --label caribou.builder=1 --label "caribou.base=${BASE}" "$ctx"
	# One builder image at a time: remove the ones these scripts built on
	# other bases, and the one this build replaced, only after the new one
	# exists. The label keeps every other image on the machine out of reach.
	local id other
	id="$(docker image inspect --format '{{.Id}}' "$IMAGE")"
	for other in $(printf '%s\n' "$previous" $(docker image ls -q --no-trunc --filter label=caribou.builder=1) | grep . | sort -u); do
		[[ "$other" == "$id" ]] && continue
		log "removing superseded builder image ${other#sha256:}"
		docker rmi -f "$other" >/dev/null || warn "could not remove ${other}"
	done
}

ensure_image() {
	[[ -n "$IMAGE" ]] || select_image ""
	if [[ "$BUILD_IMAGE" == 1 ]] || ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
		build_image
	fi
}

# Variables forwarded into the container verbatim.
CONTAINER_VARS=(VERSION VERSION_NUM VERSION_DEB PRERELEASE TAG REF COMMIT NO_SIGN NO_NOTARIZE NO_XMR NO_ZEC BASE)
# Variables forwarded only when set on the host: cargo refuses an empty
# CARGO_BUILD_JOBS. It bounds the parallelism of the zeclib build, and with
# it the memory the build takes.
OPTIONAL_CONTAINER_VARS=(CARGO_BUILD_JOBS)

# run_stage <name> [args...]: re-invoke the calling script inside the builder
# image. /release is the live scripts directory, with release/.env hidden,
# /work is out/<version>, and /cache persists toolchain caches across runs.
#
# A stage receives no credential unless its script names the ones it needs
# before the call. These settings, like the others below, hold for the
# script's later stages until they are changed:
#   stage_credentials none
#       no credential variable and no credential file. The default.
#   stage_credentials only <VAR>... [-- <file>...]
#       just the named variables, when set, and the named files: paths under
#       release/.env, which appear at the same paths under /secrets. A file
#       named twice is mounted once.
#   signing_credentials <set>...
#       stage_credentials only, with what the named signing sets need (see
#       below).
#   stage_private
#       none of the shared caches, which earlier stages can write to.
#   stage_cargo rw|ro|off
#       the cargo caches, writable or read-only, in place of every other
#       cache: the download cache, linked into a cargo home of the stage's
#       own (cargo_home), and zeclib's target directory, always writable.
#       No stage without this setting sees them. off, the default, ends it.
#   stage_offline
#       no network.
#   stage_workspace [<dir>[:ro]...]
#       only the named directories of out/<version>, at /work/<dir>, instead
#       of all of it at /work; read-only with :ro. Without arguments, all of
#       it again.
#   stage_mount <host dir> <path>
#       also <host dir>, writable, at <path>. Without arguments, nothing
#       extra.
STAGE_SECRETS=none STAGE_PRIVATE=0 STAGE_OFFLINE=0 STAGE_CARGO=off
STAGE_SECRET_VARS=() STAGE_SECRET_FILES=() STAGE_WORKSPACE=() STAGE_MOUNT=()
stage_credentials() {
	STAGE_SECRETS="$1"; shift
	STAGE_SECRET_VARS=() STAGE_SECRET_FILES=()
	while [[ $# -gt 0 && "$1" != -- ]]; do STAGE_SECRET_VARS+=("$1"); shift; done
	[[ $# -gt 0 ]] && shift
	STAGE_SECRET_FILES=("$@")
}
stage_private() { STAGE_PRIVATE=1; }
stage_offline() { STAGE_OFFLINE=1; }
stage_cargo() {
	case "$1" in
	rw | ro | off) STAGE_CARGO="$1" ;;
	*) die "stage_cargo: rw, ro or off, not $1" ;;
	esac
}
stage_workspace() { STAGE_WORKSPACE=("$@"); }
stage_mount() { STAGE_MOUNT=("$@"); }

# signing_credentials <set>...: the credentials of the named signing sets, and
# nothing else, with --no-sign none at all. The sets follow the choices the
# signing helpers below make:
#   windows  Azure Artifact Signing when ACS_ACCOUNT is set, otherwise the
#            PKCS#12 keystore WINDOWS_PFX (sign_windows_file)
#   apple    the Developer ID identity, a PKCS#12 file or a PEM pair
#            (apple_key_args), and the App Store Connect API key unless
#            --no-notarize (notarize_macos)
signing_credentials() {
	local -a vars=() files=()
	local set key
	if [[ "$NO_SIGN" == 1 ]]; then set --; fi
	for set in "$@"; do
		case "$set" in
		windows)
			if [[ -n "${ACS_ACCOUNT:-}" ]]; then
				vars+=(AZURE_TENANT_ID AZURE_CLIENT_ID AZURE_CLIENT_SECRET ACS_ENDPOINT ACS_ACCOUNT ACS_PROFILE)
			elif [[ -n "${WINDOWS_PFX:-}" ]]; then
				vars+=(WINDOWS_PFX WINDOWS_PFX_PASSWORD)
				files+=("$WINDOWS_PFX")
			fi
			;;
		apple)
			vars+=(APPLE_TEAM_ID)
			if [[ -n "${APPLE_P12:-}" ]]; then
				vars+=(APPLE_P12 APPLE_P12_PASSWORD)
				files+=("$APPLE_P12")
			elif [[ -n "${APPLE_KEY_FILE:-}" && -n "${APPLE_CERT_FILE:-}" ]]; then
				vars+=(APPLE_KEY_FILE APPLE_CERT_FILE)
				files+=("$APPLE_KEY_FILE" "$APPLE_CERT_FILE")
			fi
			if [[ "$NO_NOTARIZE" != 1 ]]; then
				key="${ASC_KEY_JSON:-apple/asc-key.json}"
				[[ -f "${ENV_DIR}/${key}" ]] ||
					die "App Store Connect API key ${key} not found under release/.env (see env.example), or pass --no-notarize"
				vars+=(ASC_KEY_JSON)
				files+=("$key")
			fi
			;;
		*) die "unknown signing set: ${set}" ;;
		esac
	done
	stage_credentials only "${vars[@]+"${vars[@]}"}" -- "${files[@]+"${files[@]}"}"
}

run_stage() {
	local stage="$1"; shift
	local cache="${RELEASE_DIR}/out/.cache"
	mkdir -p "$cache"/{gomod,gocache,npm,electron,zeclib} "$cache"/cargo/{registry/index,registry/cache,git/db} "$OUT_DIR"
	local args=(run --rm --init
		--user "$(id -u):$(id -g)"
		-e CARIBOU_IN_CONTAINER=1
		-v "${RELEASE_DIR}:/release:ro"
		-w /work/src)
	local v dir
	if [[ ${#STAGE_WORKSPACE[@]} -gt 0 ]]; then
		for v in "${STAGE_WORKSPACE[@]}"; do
			dir="${v%:ro}"
			mkdir -p "${OUT_DIR}/${dir}"
			if [[ "$v" == *:ro ]]; then
				args+=(-v "${OUT_DIR}/${dir}:/work/${dir}:ro")
			else
				args+=(-v "${OUT_DIR}/${dir}:/work/${dir}")
			fi
		done
	else
		args+=(-v "${OUT_DIR}:/work")
	fi
	if [[ ${#STAGE_MOUNT[@]} -gt 0 ]]; then
		mkdir -p "${STAGE_MOUNT[0]}"
		args+=(-v "${STAGE_MOUNT[0]}:${STAGE_MOUNT[1]}")
	fi
	[[ "$STAGE_OFFLINE" == 1 ]] && args+=(--network none)
	# Every stage gets a home directory of its own, gone when the stage ends.
	# Tools read configuration from there (Go its go/env, npm its .npmrc, curl
	# its .curlrc), and a home kept across runs would carry what one stage
	# wrote there into every later stage. Only the toolchain caches persist,
	# each mounted by itself.
	args+=(--tmpfs /home/stage:mode=1777 -e HOME=/home/stage -e XDG_CACHE_HOME=/home/stage/.cache
		-e XDG_CONFIG_HOME=/home/stage/.config)
	# Cargo reads its configuration, which can name a compiler wrapper, a
	# linker or a replacement registry, from its home. That home is the
	# stage's own, and only the download cache under it is shared.
	if [[ "$STAGE_CARGO" != off ]]; then
		local mode=""
		[[ "$STAGE_CARGO" == ro ]] && mode=":ro"
		args+=(-v "${cache}/cargo:/cache/cargo${mode}" -v "${cache}/zeclib:/cache/zeclib"
			-e CARGO_HOME=/home/stage/.cargo -e CARGO_TARGET_DIR=/cache/zeclib)
	elif [[ "$STAGE_PRIVATE" != 1 ]]; then
		for dir in gomod gocache npm electron; do args+=(-v "${cache}/${dir}:/cache/${dir}"); done
		args+=(-e GOMODCACHE=/cache/gomod -e GOCACHE=/cache/gocache
			-e npm_config_cache=/cache/npm -e ELECTRON_CACHE=/cache/electron)
	fi
	# release/.env sits inside the directory mounted at /release, so it is
	# covered with an empty filesystem there.
	[[ -d "$ENV_DIR" && ! -L "$ENV_DIR" ]] && args+=(--tmpfs /release/.env)
	local -a secrets=() mounted=()
	local f seen
	case "$STAGE_SECRETS" in
	none) ;;
	only)
		secrets=("${STAGE_SECRET_VARS[@]+"${STAGE_SECRET_VARS[@]}"}")
		for v in "${STAGE_SECRET_FILES[@]+"${STAGE_SECRET_FILES[@]}"}"; do
			seen=0
			for f in "${mounted[@]+"${mounted[@]}"}"; do
				if [[ "$f" == "$v" ]]; then seen=1; fi
			done
			if [[ "$seen" == 1 ]]; then continue; fi
			[[ -f "${ENV_DIR}/${v}" ]] || die "${v} not found under release/.env"
			args+=(-v "${ENV_DIR}/${v}:/secrets/${v}:ro")
			mounted+=("$v")
		done
		;;
	*) die "unknown STAGE_SECRETS: ${STAGE_SECRETS}" ;;
	esac
	for v in "${CONTAINER_VARS[@]}"; do args+=(-e "${v}=${!v:-}"); done
	for v in "${OPTIONAL_CONTAINER_VARS[@]}"; do
		[[ -n "${!v:-}" ]] && args+=(-e "${v}=${!v}")
	done
	# A credential is passed by name alone: docker then takes the value from
	# its own environment, which keeps it out of the docker command line.
	local -a forward=()
	for v in "${secrets[@]+"${secrets[@]}"}"; do
		[[ -n "${!v:-}" ]] && { args+=(-e "$v"); forward+=("$v"); }
	done
	[[ -t 0 && -t 1 ]] && args+=(-t)
	(
		for v in "${forward[@]+"${forward[@]}"}"; do export "${v?}"; done
		exec docker "${args[@]}" "$IMAGE" bash "/release/$(basename "$0")" --stage "$stage" "$@"
	)
}

# ---------------------------------------------------------------------------
# Container-side helpers. Everything below assumes cwd=/work/src.

go_ldflags() { printf -- '-s -w -buildid= -X %s=%s %s' "$GO_VERSION_SYMBOL" "$VERSION" "${1:-}"; }
# go_tags [tag...] fills GO_TAGS with the build tags for this build: the
# given ones, plus xmr unless --no-xmr and zec unless --no-zec.
go_tags() {
	local tags=("$@")
	[[ "$NO_XMR" == 1 ]] || tags+=(xmr)
	[[ "$NO_ZEC" == 1 ]] || tags+=(zec)
	GO_TAGS=()
	if [[ ${#tags[@]} -gt 0 ]]; then GO_TAGS=(-tags "$(IFS=,; echo "${tags[*]}")"); fi
}
with_xmr() { [[ "$NO_XMR" != 1 ]]; }
with_zec() { [[ "$NO_ZEC" != 1 ]]; }

# need_rust: inside the container, stop with the remedy when the image
# predates the Rust layer. select_image rebuilds the image only when it is
# missing or --build-image is passed, so an image built before Rust was
# added to release/Dockerfile otherwise fails deep in the build.
need_rust() {
	command -v cargo >/dev/null ||
		die "the builder image has no Rust toolchain: rebuild it with --build-image"
}

# need_go: inside the container, stop when the image's Go is not the version
# release/Dockerfile pins. An image built before the pin changed is otherwise
# reused, and the release ships the old standard library.
need_go() {
	local want have
	want="$(sed -n 's/^ARG GO_VERSION=//p' "${RELEASE_DIR}/Dockerfile")"
	have="$(go env GOVERSION)"; have="${have#go}"
	[[ -n "$want" && "$have" == "$want" ]] ||
		die "the builder image has Go ${have}, the release is pinned to ${want}: rebuild it with --build-image"
}

# zeclib_stages <goos/goarch>...: on the host, compile zeclib's static
# library for each target into out/<version>/zeclib/<goos>-<goarch>/, where
# install_zeclib takes it from. Nothing with --no-zec.
#
# Compiling runs the build scripts and procedural macros of every crate in
# rust/Cargo.lock, so it gets stages of its own, with no credential and with
# the cargo caches and no other. zecfetch downloads the crates Cargo.lock
# pins, which cargo checks against their checksums, and runs no crate's code.
# zeclib compiles them with no network, a read-only export, the download
# cache read-only, and out/<version>/zeclib the one place it writes besides
# the target directory. The caller's stage settings are restored afterwards,
# so a script calls this just before the stage that installs the library.
zeclib_stages() {
	with_zec || return 0
	local secret_mode="$STAGE_SECRETS" private="$STAGE_PRIVATE" offline="$STAGE_OFFLINE" cargo="$STAGE_CARGO"
	local -a vars=("${STAGE_SECRET_VARS[@]+"${STAGE_SECRET_VARS[@]}"}")
	local -a files=("${STAGE_SECRET_FILES[@]+"${STAGE_SECRET_FILES[@]}"}")
	local -a workspace=("${STAGE_WORKSPACE[@]+"${STAGE_WORKSPACE[@]}"}")
	local -a mount=("${STAGE_MOUNT[@]+"${STAGE_MOUNT[@]}"}")
	rm -rf "${OUT_DIR}/zeclib"
	stage_credentials none
	STAGE_MOUNT=()
	stage_workspace src:ro
	stage_cargo rw
	STAGE_OFFLINE=0
	run_stage zecfetch
	stage_workspace src:ro zeclib
	stage_cargo ro
	stage_offline
	run_stage zeclib "$@"
	STAGE_SECRETS="$secret_mode" STAGE_PRIVATE="$private" STAGE_OFFLINE="$offline" STAGE_CARGO="$cargo"
	STAGE_SECRET_VARS=("${vars[@]+"${vars[@]}"}") STAGE_SECRET_FILES=("${files[@]+"${files[@]}"}")
	STAGE_WORKSPACE=("${workspace[@]+"${workspace[@]}"}") STAGE_MOUNT=("${mount[@]+"${mount[@]}"}")
}

ZECLIB_DIR=wallet/asset/zec/zeclib
ZECLIB_MANIFEST="${ZECLIB_DIR}/rust/Cargo.toml"

# cargo_home: link the shared download cache into the stage's cargo home,
# which starts empty with the stage (run_stage). The crates are unpacked
# there afresh, from the cached archives.
cargo_home() {
	local d
	for d in registry/index registry/cache git/db; do
		mkdir -p "${CARGO_HOME}/$(dirname "$d")"
		ln -sfn "/cache/cargo/${d}" "${CARGO_HOME}/${d}"
	done
}

# stage_zecfetch: download the crates rust/Cargo.lock pins (zeclib_stages).
stage_zecfetch() {
	need_rust
	cargo_home
	log "fetching zeclib's crates"
	cargo fetch --locked --manifest-path "$ZECLIB_MANIFEST"
}

# stage_zeclib <goos/goarch>...: compile zeclib for each target
# (zeclib_stages).
stage_zeclib() {
	need_rust
	cargo_home
	export CARGO_NET_OFFLINE=true
	local target
	for target in "$@"; do build_zeclib "${target%/*}" "${target#*/}"; done
}

# build_zeclib <goos> <goarch>: compile zeclib's static library for one
# target from the export into /work/zeclib/<goos>-<goarch>/ (zeclib/build.sh
# --target --out). The bundled SQLite and libsecp256k1 are C, so the cc crate
# gets the target's compiler and archiver: the same cross compilers the Go
# build uses, and for Android the NDK's at the API level wallet/android/bind.sh
# binds for. The target directory persists across runs (run_stage); cargo
# rebuilds what the export changed.
build_zeclib() {
	local goos="$1" goarch="$2"
	local -a env=()
	case "${goos}/${goarch}" in
	linux/amd64) env=(TARGET_CC=gcc TARGET_AR=ar) ;;
	linux/arm64) env=(TARGET_CC=aarch64-linux-gnu-gcc TARGET_AR=aarch64-linux-gnu-ar) ;;
	windows/amd64) env=(TARGET_CC=x86_64-w64-mingw32-gcc TARGET_AR=x86_64-w64-mingw32-ar) ;;
	darwin/amd64 | darwin/arm64)
		[[ -e /opt/osxcross/.no-sdk ]] && die "the builder image has no macOS toolchain (see release/README.md)"
		local cc=o64-clang
		[[ "$goarch" == arm64 ]] && cc=oa64-clang
		# osxcross's wrappers know the SDK; SDKROOT tells the cc crate where
		# it is, which it otherwise asks xcrun, absent here.
		local -a sdks=(/opt/osxcross/SDK/MacOSX*.sdk)
		env=(PATH="/opt/osxcross/bin:$PATH" TARGET_CC="$cc" TARGET_AR=llvm-ar SDKROOT="${sdks[0]}"
			MACOSX_DEPLOYMENT_TARGET="$MACOS_DEPLOYMENT_TARGET")
		;;
	android/arm64)
		local ndkbin="${ANDROID_NDK_HOME:-/nonexistent}/toolchains/llvm/prebuilt/linux-x86_64/bin" api
		api="$(sed -n 's/^androidapi=//p' wallet/android/bind.sh)"
		[[ "$api" =~ ^[0-9]+$ ]] || die "cannot read androidapi from wallet/android/bind.sh"
		[[ -x "${ndkbin}/aarch64-linux-android${api}-clang" ]] ||
			die "the builder image has no NDK clang for API ${api}; rerun with --build-image"
		env=(TARGET_CC="${ndkbin}/aarch64-linux-android${api}-clang" TARGET_AR="${ndkbin}/llvm-ar"
			LLVM_OBJCOPY="${ndkbin}/llvm-objcopy" LLVM_AR="${ndkbin}/llvm-ar")
		;;
	*) die "no zeclib build for ${goos}/${goarch}" ;;
	esac
	log "building zeclib for ${goos}/${goarch}"
	env "${env[@]}" "${ZECLIB_DIR}/build.sh" --target "${goos}/${goarch}" --out "/work/zeclib/${goos}-${goarch}"
}

# install_zeclib <goos> <goarch>: in a build stage, put the library a zeclib
# stage built for the target, and its stamp, where internal/ffi links them
# from. It runs before every Go build that carries the zec tag.
install_zeclib() {
	with_zec || return 0
	local goos="$1" goarch="$2"
	local from="/work/zeclib/${goos}-${goarch}" stamp="libstamp_${goos}_${goarch}.go"
	[[ -f "${from}/libzeclib.a" && -f "${from}/${stamp}" ]] || die "no zeclib build for ${goos}/${goarch} in out/${VERSION}/zeclib"
	mkdir -p "${ZECLIB_DIR}/lib/${goos}-${goarch}"
	cp "${from}/libzeclib.a" "${ZECLIB_DIR}/lib/${goos}-${goarch}/"
	cp "${from}/${stamp}" "${ZECLIB_DIR}/internal/ffi/"
}

# carries_zec <file>: whether the Go binary or library <file> was built with
# the zec tag. The tag adds the cgo package that links zeclib, and Go keeps
# the names of its functions in every binary, stripped or not.
carries_zec() {
	LC_ALL=C grep -aqF 'github.com/bisoncraft/caribou/wallet/asset/zec/zeclib/internal/ffi.' "$1"
}

# write_build_tags <dir>: record in <dir>/BUILD-TAGS the optional backends
# this build carries, one per line. release.sh publishes a platform's
# artifacts only when they carry all of them, also when a skipped platform
# left them from an earlier run.
write_build_tags() {
	{
		with_xmr && echo xmr
		with_zec && echo zec
		true
	} >"$1/BUILD-TAGS"
}

build_ui() {
	log "building web UI"
	(cd wallet/appserver && npm ci --no-audit --no-fund && npm run build --workspace=desktop)
}

# windows_resources <app> <arch>: regenerate wallet/cmd/<app>'s icon and
# version resources stamped with this release's version. The checked-in .syso
# objects carry whatever version was current when they were generated, and
# Explorer's Details tab should match the binary.
windows_resources() {
	log "generating Windows resources for $1 ${VERSION}"
	(cd "wallet/cmd/$1" && go-winres make --in winres.json --arch "$2" \
		--product-version "$VERSION" --file-version "${VERSION_NUM}.0")
}

# xmr_import_lib <arch>: MinGW cannot link against a .dll directly, so make an
# import library for the XMR one. It is named .a rather than .dll.a because
# webview_go links with -static, which makes the linker skip .dll.a files.
xmr_import_lib() {
	with_xmr || return 0
	log "generating import library for libmonero_wallet2_api_c.dll"
	(cd "wallet/asset/xmr/lib/windows-$1" &&
		gendef libmonero_wallet2_api_c.dll >/dev/null &&
		x86_64-w64-mingw32-dlltool -d libmonero_wallet2_api_c.def -l libmonero_wallet2_api_c.a -D libmonero_wallet2_api_c.dll)
}

# sign_windows_file <file>: Authenticode-sign a PE file with jsign. Azure
# Artifact Signing (formerly Trusted Signing, which is still jsign's name for
# the backend) when the ACS_* variables are set, otherwise a local PKCS#12
# keystore (self-signed certificates for pipeline testing). Every signature is
# RFC 3161 timestamped: Artifact Signing certificates are valid for three
# days, so the timestamp is what keeps the signature valid.
sign_windows_file() {
	local f="$1"
	if [[ "$NO_SIGN" == 1 ]]; then
		warn "not signing $(basename "$f") (--no-sign)"
		return 0
	fi
	if [[ -n "${ACS_ACCOUNT:-}" ]]; then
		log "signing $(basename "$f") with Azure Artifact Signing ${ACS_ACCOUNT}/${ACS_PROFILE}"
		# jsign's TRUSTEDSIGNING backend takes a bearer token as the store
		# password (newer jsign releases also accept tenant|client|secret, 7.5
		# does not), so exchange the service principal's client credentials for
		# one here. Tokens last about an hour; one is fetched per file.
		local token
		token="$(curl -fsS -X POST "https://login.microsoftonline.com/${AZURE_TENANT_ID}/oauth2/v2.0/token" \
			-d client_id="${AZURE_CLIENT_ID}" --data-urlencode client_secret="${AZURE_CLIENT_SECRET}" \
			-d scope="https://codesigning.azure.net/.default" -d grant_type=client_credentials |
			jq -r '.access_token // empty')"
		[[ -n "$token" ]] || die "could not obtain an Azure access token for Artifact Signing (check AZURE_TENANT_ID / AZURE_CLIENT_ID / AZURE_CLIENT_SECRET)"
		jsign --storetype TRUSTEDSIGNING --keystore "$ACS_ENDPOINT" \
			--storepass "$token" \
			--alias "${ACS_ACCOUNT}/${ACS_PROFILE}" \
			--tsaurl http://timestamp.acs.microsoft.com --tsmode RFC3161 --alg SHA-256 \
			--name Caribou --url "$HOMEPAGE" "$f"
	elif [[ -n "${WINDOWS_PFX:-}" ]]; then
		log "signing $(basename "$f") with PKCS#12 keystore ${WINDOWS_PFX}"
		jsign --storetype PKCS12 --keystore "/secrets/${WINDOWS_PFX}" \
			--storepass "${WINDOWS_PFX_PASSWORD:-}" \
			--tsaurl http://timestamp.digicert.com --tsmode RFC3161 --alg SHA-256 \
			--name Caribou --url "$HOMEPAGE" "$f"
	else
		die "no Windows signing credentials (ACS_* or WINDOWS_PFX in release/.env/env.sh); pass --no-sign to build unsigned"
	fi
}

# verify_windows_file <file>: check an Authenticode signature and its
# timestamp with osslsigncode. Only meaningful for Artifact Signing output,
# whose chain roots at the pinned Microsoft root; a self-signed test
# certificate has no anchor to verify against and is skipped.
verify_windows_file() {
	local f="$1"
	if [[ "$NO_SIGN" == 1 || -z "${ACS_ACCOUNT:-}" ]]; then
		return 0
	fi
	local root=/release/windows/microsoft-identity-verification-root-2020.pem
	log "verifying signature on $(basename "$f")"
	osslsigncode verify -CAfile "$root" -TSA-CAfile "$root" "$f" >/dev/null 2>&1 ||
		die "signature verification failed for $f (osslsigncode verify -CAfile $root -TSA-CAfile $root)"
}

# apple_key_args: fills APPLE_KEY_ARGS with rcodesign credential flags from
# the Apple identity in /secrets: a PEM key+certificate pair, or a PKCS#12
# export from a Mac keychain.
apple_key_args() {
	if [[ -n "${APPLE_P12:-}" ]]; then
		APPLE_KEY_ARGS=(--p12-file "/secrets/${APPLE_P12}" --p12-password "${APPLE_P12_PASSWORD:-}")
	elif [[ -n "${APPLE_KEY_FILE:-}" && -n "${APPLE_CERT_FILE:-}" ]]; then
		APPLE_KEY_ARGS=(--pem-file "/secrets/${APPLE_KEY_FILE}" --pem-file "/secrets/${APPLE_CERT_FILE}")
	else
		die "no Apple signing identity (APPLE_KEY_FILE+APPLE_CERT_FILE or APPLE_P12 in release/.env/env.sh); pass --no-sign to build unsigned"
	fi
}

# macos_nested_scopes <bundle>: bundle-relative paths of every nested bundle
# and every loose Mach-O executable inside an .app, one per line. rcodesign
# applies scoped settings only to the main entity unless a setting is scoped
# to a nested path explicitly (its `@main` scope reaches the main executable
# alone, whatever the help text says), so signing a bundle with the hardened
# runtime means naming each helper, framework and embedded binary.
macos_nested_scopes() {
	local bundle="$1"
	(
		cd "$bundle"
		find Contents/Frameworks -mindepth 1 -maxdepth 1 \( -name '*.app' -o -name '*.framework' \) 2>/dev/null
		find Contents/Frameworks -mindepth 3 -maxdepth 3 -path '*.framework/Versions/*' -type d 2>/dev/null
		# Loose Mach-O executables; a nested bundle's own Contents/MacOS is
		# covered by the bundle scope above. Identified by magic number.
		find Contents -type f -perm -u+x ! -path '*/Contents/MacOS/*' ! -name '*.dylib' -print0 2>/dev/null |
			while IFS= read -r -d '' f; do
				case "$(head -c4 "$f" | od -An -tx1 | tr -d ' \n')" in
				cffaedfe | cefaedfe | cafebabe | bebafeca) printf '%s\n' "$f" ;;
				esac
			done
	) | sort -u
}

# sign_macos <path> [entitlements.plist]: Developer ID signature with the
# hardened runtime on the target and, for a bundle, on every nested bundle
# and executable (see macos_nested_scopes). The entitlements, when given, go
# on the target and on nested .app bundles, the helpers that run as their own
# processes; frameworks and loose executables get the hardened runtime alone.
# A .dmg gets a plain signature.
#
# With --no-sign the target is ad-hoc signed instead of left alone: fuse
# flipping and the integrity digest patch the Electron Framework binary, and
# Apple Silicon refuses to launch a binary whose signature no longer matches.
# An ad-hoc signature is enough to run a test build locally (after clearing
# the quarantine attribute); it is not enough for Gatekeeper.
sign_macos() {
	local target="$1" entitlements="${2:-}"
	local -a args=()
	if [[ "$target" != *.dmg ]]; then
		args+=(--code-signature-flags runtime)
		[[ -n "$entitlements" ]] && args+=(--entitlements-xml-file "$entitlements")
		if [[ -d "$target" ]]; then
			local p
			while IFS= read -r p; do
				args+=(--code-signature-flags "${p}:runtime")
				[[ -n "$entitlements" && "$p" == *.app ]] && args+=(--entitlements-xml-file "${p}:${entitlements}")
			done < <(macos_nested_scopes "$target")
		fi
	fi
	if [[ "$NO_SIGN" == 1 ]]; then
		warn "ad-hoc signing $(basename "$target") (--no-sign)"
		rcodesign sign "${args[@]}" "$target"
		return 0
	fi
	apple_key_args
	local -a team=()
	[[ -n "${APPLE_TEAM_ID:-}" ]] && team=(--team-name "$APPLE_TEAM_ID")
	log "signing $(basename "$target")"
	rcodesign sign "${APPLE_KEY_ARGS[@]}" "${team[@]}" "${args[@]}" "$target"
}

# verify_macos_runtime <bundle>: fail unless every Mach-O executable in the
# bundle carries the hardened-runtime flag, the check the notary service
# makes first. Catches a scoping mistake before a submission is spent on it.
verify_macos_runtime() {
	local bundle="$1" f flags bad=0
	while IFS= read -r -d '' f; do
		case "$(head -c4 "$f" | od -An -tx1 | tr -d ' \n')" in
		cffaedfe | cefaedfe | cafebabe | bebafeca) ;;
		*) continue ;;
		esac
		flags="$(rcodesign print-signature-info "$f" 2>/dev/null | grep -E '^\s+flags:' | head -1)"
		if [[ "$flags" != *RUNTIME* ]]; then
			warn "no hardened runtime on ${f#"$bundle"/}: ${flags:-unsigned}"
			bad=1
		fi
	done < <(find "$bundle/Contents" -type f -perm -u+x ! -name '*.dylib' -print0)
	[[ "$bad" == 0 ]] || die "hardened runtime missing on executables in $(basename "$bundle")"
	log "hardened runtime present on every executable in $(basename "$bundle")"
}

# notarize_macos <path> [--no-staple]: submit to Apple's notary service and
# staple the ticket. A zip cannot hold a stapled ticket, so with --no-staple
# the submission is only waited on, and Gatekeeper fetches the ticket online
# instead. Needs the App Store Connect API key encoded by
# `rcodesign encode-app-store-connect-api-key` (ASC_KEY_JSON, default
# apple/asc-key.json under release/.env).
notarize_macos() {
	local target="$1"
	local -a mode=(--staple)
	[[ "${2:-}" == --no-staple ]] && mode=(--wait)
	if [[ "$NO_SIGN" == 1 || "$NO_NOTARIZE" == 1 ]]; then
		warn "not notarizing $(basename "$target")"
		return 0
	fi
	local key="/secrets/${ASC_KEY_JSON:-apple/asc-key.json}"
	[[ -f "$key" ]] || die "App Store Connect API key not found at $key (see release/env.example)"
	log "notarizing $(basename "$target")"
	# rcodesign gives up after 600 s by default. Apple usually answers within
	# minutes, but a team's first submissions have sat in the queue for over
	# an hour, and giving up leaves the build unstapled even if the ticket is
	# issued later. Wait up to six hours; NOTARY_WAIT_SECONDS overrides.
	rcodesign notary-submit --api-key-file "$key" \
		--max-wait-seconds "${NOTARY_WAIT_SECONDS:-21600}" "${mode[@]}" "$target"
}
