#!/usr/bin/env bash
# Sourced by the builds that need a C compiler for musl: the pinned Zig
# toolchain (ZIG_* of deploy/v2/components.env).

# fetch_pinned URL SHA256 FILE downloads a file once and checks it.
fetch_pinned() {
  local url sha dest tmp
  url="$1"
  sha="$2"
  dest="$3"
  mkdir -p "$(dirname "$dest")"
  if [ -f "$dest" ] && printf '%s  %s\n' "$sha" "$dest" | sha256sum -c - >/dev/null 2>&1; then
    return 0
  fi
  tmp="${dest}.tmp.$$"
  curl -fsSL --retry 3 --retry-delay 2 -o "$tmp" "$url"
  if ! printf '%s  %s\n' "$sha" "$tmp" | sha256sum -c - >/dev/null 2>&1; then
    printf 'SHA-256 mismatch for %s: pinned %s, got %s\n' "$url" "$sha" "$(sha256sum "$tmp" | cut -d' ' -f1)" >&2
    rm -f -- "$tmp"
    return 1
  fi
  mv -f -- "$tmp" "$dest"
}

# fetch_zig CACHE DIR unpacks the toolchain into DIR and prints its program.
# A new download must also have the checksum upstream publishes.
fetch_zig() {
  local txz published
  [ "$(uname -m)" = "x86_64" ] || { printf 'the build host must be x86_64 (pinned Zig toolchain)\n' >&2; return 1; }
  txz="$1/zig-linux-x86_64-${ZIG_VERSION}.tar.xz"
  if [ ! -f "$txz" ]; then
    published="$(curl -fsSL --retry 3 https://ziglang.org/download/index.json |
      python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]]["x86_64-linux"]["shasum"])' "$ZIG_VERSION")"
    [ "$published" = "$ZIG_SHA256" ] || { printf 'zig pin %s differs from upstream %s\n' "$ZIG_SHA256" "$published" >&2; return 1; }
  fi
  fetch_pinned "$ZIG_URL" "$ZIG_SHA256" "$txz" || return 1
  tar -xJf "$txz" -C "$2" || return 1
  printf '%s/zig-linux-x86_64-%s/zig\n' "$2" "$ZIG_VERSION"
}
