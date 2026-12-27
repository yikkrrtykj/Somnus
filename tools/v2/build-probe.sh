#!/usr/bin/env bash
# Builds somnus-probe and somnus-snmp (probe/) for the offline package.
#
#   tools/v2/build-probe.sh --arch amd64|arm64 --out DIR [--version V] [--cache DIR]
#
# Static musl binaries: the compiler is the one probe/rust-toolchain.toml
# pins, the libraries are those of probe/Cargo.lock, and the C parts of the
# cryptography library are compiled with the Zig toolchain pinned in
# deploy/v2/components.env. Built in a fixed path, so it is reproducible.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source-path=SCRIPTDIR
# shellcheck source=../../deploy/v2/components.env
source "${ROOT}/deploy/v2/components.env"
# shellcheck source-path=SCRIPTDIR
# shellcheck source=fetch-zig.sh
source "${ROOT}/tools/v2/fetch-zig.sh"

ARCH=""
OUT=""
VERSION="dev"
CACHE="${TMPDIR:-/tmp}/monitor-v2-components-cache"
while [ $# -gt 0 ]; do
  case "$1" in
    --arch) ARCH="${2:?}"; shift 2 ;;
    --out) OUT="${2:?}"; shift 2 ;;
    --version) VERSION="${2:?}"; shift 2 ;;
    --cache) CACHE="${2:?}"; shift 2 ;;
    *) printf 'unknown option: %s\n' "$1" >&2; exit 2 ;;
  esac
done
case "$ARCH" in
  amd64) CPU=x86_64 ;;
  arm64) CPU=aarch64 ;;
  *) printf -- '--arch must be amd64 or arm64\n' >&2; exit 2 ;;
esac
[ -n "$OUT" ] || { printf -- '--out is required\n' >&2; exit 2; }
command -v cargo >/dev/null 2>&1 || { printf 'cargo is required (rustup installs the pinned version by itself)\n' >&2; exit 1; }

work="/tmp/monitor-v2-probe-build-${ARCH}"
rm -rf -- "$work"
mkdir -p "$work"
zig="$(fetch_zig "$CACHE" "$work")"
export ZIG_GLOBAL_CACHE_DIR="${work}/zig-cache" ZIG_LOCAL_CACHE_DIR="${work}/zig-cache"
# The C compiler as the build of a library calls it. It names the target the
# way Rust does, which Zig does not know.
# shellcheck disable=SC2016
printf '#!/usr/bin/env bash\nargs=()\nfor a in "$@"; do case "$a" in --target=*) ;; *) args+=("$a") ;; esac; done\nexec %q cc -target %s-linux-musl "${args[@]}"\n' "$zig" "$CPU" >"${work}/cc"
printf '#!/usr/bin/env bash\nexec %q ar "$@"\n' "$zig" >"${work}/ar"
chmod +x "${work}/cc" "${work}/ar"

cp -R "${ROOT}/probe" "${work}/probe"
rm -rf -- "${work}/probe/target"
target="${CPU}-unknown-linux-musl"
cargo_home="${CARGO_HOME:-${HOME}/.cargo}"
(
  cd "${work}/probe"
  export SOMNUS_VERSION="$VERSION" CARGO_TARGET_DIR="${work}/target"
  export "CC_${target//-/_}=${work}/cc" "AR_${target//-/_}=${work}/ar"
  export "CFLAGS_${target//-/_}=-ffile-prefix-map=${cargo_home}=cargo"
  export CARGO_ENCODED_RUSTFLAGS="-Clinker=rust-lld"$'\x1f'"--remap-path-prefix=${cargo_home}=cargo"$'\x1f'"--remap-path-prefix=${work}/probe=probe"
  cargo build --quiet --locked --release --target "$target"
  cargo build --quiet --locked --profile snmp -p somnus-snmp --target "$target"
)
install -D -m 0755 "${work}/target/${target}/release/somnus-probe" "${OUT}/somnus-probe"
install -D -m 0755 "${work}/target/${target}/snmp/somnus-snmp" "${OUT}/somnus-snmp"
rm -rf -- "$work"
printf 'built %s/somnus-probe, somnus-snmp (%s, %s)\n' "$OUT" "$target" "$VERSION"
