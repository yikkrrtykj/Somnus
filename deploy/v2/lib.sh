#!/usr/bin/env bash
# Shared deployment library for Monitor V2 (install, upgrade, rollback,
# scrape-profile, uninstall). Keep dependencies limited to standard POSIX/GNU
# coreutils, flock, tar, sha256sum, curl, and optional systemd tools.

ROOT="${ROOT:-}"
PREFIX="${PREFIX:-/opt/monitor-v2}"
ETC_DIR="${ETC_DIR:-/etc/monitor-v2}"
DATA_DIR="${DATA_DIR:-/var/lib/monitor-v2}"
# Where the install command of the README unpacks its downloads.
PACKAGES_DIR="${PACKAGES_DIR:-/opt/somnus-packages}"
SERVICE_USER="${SERVICE_USER:-monitor-v2}"
UNIT_NAME="${UNIT_NAME:-monitor-v2.service}"
UNIT_DIR="${UNIT_DIR:-/etc/systemd/system}"
# Web address of the console. Empty: the mode's default (default_listen).
LISTEN="${LISTEN:-}"
PROM_LISTEN="${PROM_LISTEN:-127.0.0.1:19090}"
# somnus-probe, at the address Blackbox had before 2.2.9.
PROBE_LISTEN="${PROBE_LISTEN:-127.0.0.1:19115}"
SNMP_LISTEN="${SNMP_LISTEN:-127.0.0.1:19116}"
# somnus-snmp, beside the SNMP Exporter; the System health page says which of
# the two reads.
SOMNUS_SNMP_LISTEN="${SOMNUS_SNMP_LISTEN:-127.0.0.1:19117}"
# Counters of the monitor's own pings, scraped by the local Prometheus.
PING_LISTEN="${PING_LISTEN:-127.0.0.1:19120}"
PROM_LISTEN_SET=0
PROBE_LISTEN_SET=0
SNMP_LISTEN_SET=0
SOMNUS_SNMP_LISTEN_SET=0
PING_LISTEN_SET=0
DEPLOY_MODE="${DEPLOY_MODE:-}"
USE_SYSTEMD="${USE_SYSTEMD:-1}"
MANAGE_USER="${MANAGE_USER:-1}"
DRY_RUN="${DRY_RUN:-0}"
PKG="${PKG:-}"

LIB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEPLOY_LOCK_FD=9
# shellcheck disable=SC2034
REST=()
TEMP_PATHS=()

log() {
  printf '[monitor-v2] %s\n' "$*" >&2
}

die() {
  printf '[monitor-v2] ERROR: %s\n' "$*" >&2
  exit 1
}

record() {
  local data_dir
  printf '[monitor-v2] %s\n' "$*"
  data_dir="$(p "$DATA_DIR")"
  if [ "$DRY_RUN" = "0" ] && [ -d "$data_dir" ]; then
    printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >>"${data_dir}/deploy.log"
  fi
}

cleanup_temp_paths() {
  local path
  for path in "${TEMP_PATHS[@]}"; do
    if [ -n "$path" ] && [ -e "$path" ]; then
      rm -rf -- "$path"
    fi
  done
}

register_temp_path() {
  TEMP_PATHS+=("$1")
  trap cleanup_temp_paths EXIT
}

p() {
  local target
  target="$1"
  if [ -z "$ROOT" ]; then
    printf '%s\n' "$target"
  else
    printf '%s/%s\n' "${ROOT%/}" "${target#/}"
  fi
}

parse_common() {
  local d
  REST=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --package|--pkg)
        [ $# -ge 2 ] || die "$1 requires a path argument"
        PKG="$2"
        shift 2
        ;;
      --root)
        [ $# -ge 2 ] || die "$1 requires a directory argument"
        ROOT="$2"
        shift 2
        ;;
      --prefix)
        [ $# -ge 2 ] || die "$1 requires a path argument"
        PREFIX="$2"
        shift 2
        ;;
      --etc|--etc-dir)
        [ $# -ge 2 ] || die "$1 requires a path argument"
        ETC_DIR="$2"
        shift 2
        ;;
      --data|--data-dir)
        [ $# -ge 2 ] || die "$1 requires a path argument"
        DATA_DIR="$2"
        shift 2
        ;;
      --user|--service-user)
        [ $# -ge 2 ] || die "$1 requires a username"
        SERVICE_USER="$2"
        shift 2
        ;;
      --unit)
        [ $# -ge 2 ] || die "$1 requires a systemd unit name"
        UNIT_NAME="$2"
        shift 2
        ;;
      --unit-dir)
        [ $# -ge 2 ] || die "$1 requires a directory path"
        UNIT_DIR="$2"
        shift 2
        ;;
      --listen)
        [ $# -ge 2 ] || die "$1 requires host:port"
        LISTEN="$2"
        shift 2
        ;;
      --prom-listen)
        [ $# -ge 2 ] || die "$1 requires host:port"
        PROM_LISTEN="$2"
        PROM_LISTEN_SET=1
        shift 2
        ;;
      --probe-listen|--blackbox-listen)
        [ $# -ge 2 ] || die "$1 requires host:port"
        PROBE_LISTEN="$2"
        PROBE_LISTEN_SET=1
        shift 2
        ;;
      --snmp-listen)
        [ $# -ge 2 ] || die "$1 requires host:port"
        SNMP_LISTEN="$2"
        SNMP_LISTEN_SET=1
        shift 2
        ;;
      --somnus-snmp-listen)
        [ $# -ge 2 ] || die "$1 requires host:port"
        SOMNUS_SNMP_LISTEN="$2"
        SOMNUS_SNMP_LISTEN_SET=1
        shift 2
        ;;
      --ping-listen)
        [ $# -ge 2 ] || die "$1 requires host:port"
        PING_LISTEN="$2"
        PING_LISTEN_SET=1
        shift 2
        ;;
      --mode)
        [ $# -ge 2 ] || die "$1 requires shadow or standalone"
        case "$2" in
          shadow|standalone) DEPLOY_MODE="$2" ;;
          *) die "invalid --mode: $2 (expected shadow or standalone)" ;;
        esac
        shift 2
        ;;
      --no-systemd)
        USE_SYSTEMD=0
        shift
        ;;
      --no-user)
        MANAGE_USER=0
        shift
        ;;
      --dry-run)
        DRY_RUN=1
        shift
        ;;
      *)
        REST+=("$1")
        shift
        ;;
    esac
  done

  case "${PREFIX}${ETC_DIR}${DATA_DIR}" in
    *librenms+grafana*) die "V2 paths must not be inside the V1 deployment" ;;
  esac
  for d in "$PREFIX" "$ETC_DIR" "$DATA_DIR"; do
    case "$d" in
      /*) ;;
      *) die "paths must be absolute: $d" ;;
    esac
  done
}

require_root() {
  if [ "$DRY_RUN" = "1" ] || [ -n "$ROOT" ] || [ "$(id -u)" -eq 0 ]; then
    return 0
  fi
  die "this command requires root privileges (or --root for staging)"
}

acquire_deploy_lock() {
  if [ "$DRY_RUN" = "1" ]; then
    log "dry-run: acquire deploy lock $(p "$DATA_DIR")/.deploy.lock"
    return 0
  fi
  local lock_dir lock_file
  lock_dir="$(p "$DATA_DIR")"
  mkdir -p "$lock_dir"
  chmod 0700 "$lock_dir"
  lock_file="${lock_dir}/.deploy.lock"
  command -v flock >/dev/null 2>&1 || die "flock command is required for deploy lock"
  exec 9>"$lock_file"
  flock -n "$DEPLOY_LOCK_FD" || die "another install/upgrade/rollback/uninstall holds $lock_file"
}

release_deploy_lock() {
  if [ "$DRY_RUN" = "1" ]; then
    return 0
  fi
  flock -u "$DEPLOY_LOCK_FD" >/dev/null 2>&1 || true
  exec 9>&- || true
}

as_service() {
  if [ "$DRY_RUN" = "1" ]; then
    log "dry-run as ${SERVICE_USER}: $*"
    return 0
  fi
  if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
    runuser -u "$SERVICE_USER" -- "$@"
  else
    "$@"
  fi
}

# service_blocked_at PATH prints the first part of an absolute PATH the service
# account cannot open: a folder it cannot enter, or the program itself.
service_blocked_at() {
  local rest part
  rest="${1#/}/"
  part=""
  while [ -n "$rest" ]; do
    part="${part}/${rest%%/*}"
    rest="${rest#*/}"
    if ! as_service test -x "$part"; then
      printf '%s\n' "$part"
      return 0
    fi
  done
  return 1
}

monitor_bin() {
  printf '%s/current/bin/monitor\n' "$(p "$PREFIX")"
}

run_monitor_bin() {
  local bin data_override
  bin="$1"
  data_override="$2"
  shift 2
  if [ -n "$data_override" ]; then
    as_service env "MONITOR_DATA_DIR=${data_override}" "$bin" "$@"
  elif [ -n "$ROOT" ]; then
    as_service env "MONITOR_DATA_DIR=$(p "$DATA_DIR")" "$bin" "$@"
  else
    as_service "$bin" "$@"
  fi
}

monitor_cmd() {
  local bin
  bin="${MONITOR_BIN:-$(monitor_bin)}"
  run_monitor_bin "$bin" "" "$@"
}

# Standalone serves the venue LAN on V1's port, so the same address works
# after the change-over (V1 and V2 never share a server in Standalone).
# Shadow runs beside V1 and stays on loopback.
default_listen() {
  if [ "$1" = "standalone" ]; then
    printf '0.0.0.0:8088\n'
  else
    printf '127.0.0.1:8080\n'
  fi
}

listen_host() {
  local host
  host="${1%:*}"
  host="${host#[}"
  printf '%s\n' "${host%]}"
}

listen_port() {
  printf '%s\n' "${1##*:}"
}

is_loopback_listen() {
  case "$(listen_host "$1")" in
    127.*|::1) return 0 ;;
    *) return 1 ;;
  esac
}

# check_listen MODE ADDR refuses an address the program would reject, before
# anything is written or stopped. The package's own program has the last word,
# so a saved address always starts.
check_listen() {
  local mode addr port probe shadow out
  mode="$1"
  addr="$2"
  port="$(listen_port "$addr")"
  case "$addr" in
    *[!0-9A-Fa-f.:]*)
      case "$addr" in
        \[*\]:*) ;;
        *) die "--listen must be IP:port, for example 0.0.0.0:8088 (got ${addr})" ;;
      esac
      ;;
    *:*) ;;
    *) die "--listen must be IP:port, for example 0.0.0.0:8088 (got ${addr})" ;;
  esac
  case "$port" in
    ''|*[!0-9]*) die "--listen must be IP:port, for example 0.0.0.0:8088 (got ${addr})" ;;
  esac
  [ -n "$(listen_host "$addr")" ] || die "--listen must be IP:port, for example 0.0.0.0:8088 (got ${addr})"
  if [ "$mode" != "standalone" ] && ! is_loopback_listen "$addr"; then
    die "shadow mode listens on loopback only (got --listen ${addr}); use --mode standalone to serve the LAN"
  fi
  shadow=true
  [ "$mode" != "standalone" ] || shadow=false
  probe="$(mktemp -d)"
  register_temp_path "$probe"
  printf '{"deploy_mode": "%s", "shadow_mode": %s, "listen": "%s"}\n' "$mode" "$shadow" "$addr" >"${probe}/config.json"
  # The database path does not exist: only the configuration is checked.
  out="$(MONITOR_LISTEN='' MONITOR_DATA_DIR="${probe}/absent" "${PKG}/bin/monitor" schema-check -allow-missing -config "${probe}/config.json" 2>&1)" ||
    die "--listen ${addr} is not usable: ${out}"
}

# local_addr ADDR is where this host reaches a listener: a wildcard address
# is reached over loopback.
local_addr() {
  case "$(listen_host "$1")" in
    0.0.0.0) printf '127.0.0.1:%s\n' "$(listen_port "$1")" ;;
    ::) printf '[::1]:%s\n' "$(listen_port "$1")" ;;
    *) printf '%s\n' "$1" ;;
  esac
}

# require_free_port ADDR: V1 left running on 8088 would answer the readiness
# check in V2's place, so an occupied port stops the operation early.
require_free_port() {
  local addr host port
  if [ "$USE_SYSTEMD" = "0" ] || [ "$DRY_RUN" = "1" ]; then
    return 0
  fi
  addr="$(local_addr "$1")"
  host="$(listen_host "$addr")"
  port="$(listen_port "$addr")"
  # shellcheck disable=SC2016
  if timeout 2 bash -c 'exec 3<>"/dev/tcp/$1/$2"' _ "$host" "$port" 2>/dev/null; then
    die "port ${port} is already in use. Stop that program, or choose another port with --listen 0.0.0.0:<port>"
  fi
}

# set_config_listen CONFIG ADDR changes only the listen address and keeps the
# file's owner and mode.
set_config_listen() {
  local cfg addr tmp
  cfg="$1"
  addr="$2"
  tmp="${cfg}.listen.$$"
  cp -p -- "$cfg" "$tmp"
  if json_string_field "$cfg" "listen" >/dev/null; then
    sed "s|\(\"listen\"[[:space:]]*:[[:space:]]*\)\"[^\"]*\"|\1\"$(sed_escape "$addr")\"|" "$cfg" >"$tmp"
  else
    sed "0,/{/s|{|{\n  \"listen\": \"$(sed_escape "$addr")\",|" "$cfg" >"$tmp"
  fi
  mv -f -- "$tmp" "$cfg"
}

# lan_addresses prints this host's IPv4 addresses on real networks, the one
# of the default route first. Container and VM bridges are left out.
lan_addresses() {
  local all primary
  if ! command -v ip >/dev/null 2>&1; then
    hostname -I 2>/dev/null | tr ' ' '\n' | grep -E '^[0-9]+(\.[0-9]+){3}$' || true
    return 0
  fi
  primary="$(ip -4 route show default 2>/dev/null | sed -n 's/.* dev \([^ ]*\).*/\1/p' | head -n1 || true)"
  all="$(ip -4 -o addr show scope global up 2>/dev/null |
    awk '$2 !~ /^(docker|br-|veth|virbr|cni|flannel|cali|lxc|podman)/ { sub(/\/.*/, "", $4); print $2, $4 }' || true)"
  {
    printf '%s\n' "$all" | awk -v d="$primary" 'd != "" && $1 == d { print $2 }'
    printf '%s\n' "$all" | awk -v d="$primary" '$1 != d && NF == 2 { print $2 }'
  }
}

is_private_ipv4() {
  case "$1" in
    10.*|192.168.*|169.254.*|172.1[6-9].*|172.2[0-9].*|172.3[01].*|100.6[4-9].*|100.[7-9][0-9].*|100.1[01][0-9].*|100.12[0-7].*) return 0 ;;
    *) return 1 ;;
  esac
}

# print_open_hint tells the operator which address to open. It only prints:
# firewall rules are the operator's.
print_open_hint() {
  local addr host port ip first public
  addr="$(effective_listen)"
  host="$(listen_host "$addr")"
  port="$(listen_port "$addr")"
  if is_loopback_listen "$addr"; then
    printf '\n[monitor-v2] 网页地址 / Open: http://%s （只有这台服务器自己能打开 / this server only）\n' "$addr"
    if [ "$(installed_deploy_mode)" = "standalone" ]; then
      printf '[monitor-v2] 让别的电脑也能打开 / To serve the LAN:\n'
      printf '    sudo %s/current/deploy/install.sh --mode standalone --listen 0.0.0.0:8088\n' "$(p "$PREFIX")"
    fi
    return 0
  fi
  printf '\n[monitor-v2] 网页地址 / Open:\n'
  first=""
  public=""
  case "$host" in
    0.0.0.0|::)
      while IFS= read -r ip; do
        [ -n "$ip" ] || continue
        [ -n "$first" ] || first="$ip"
        is_private_ipv4 "$ip" || public="$ip"
        printf '    http://%s:%s\n' "$ip" "$port"
      done < <(lan_addresses)
      [ -n "$first" ] || printf '    http://<服务器IP / server IP>:%s\n' "$port"
      ;;
    *)
      printf '    http://%s\n' "$addr"
      case "$host" in *:*) ;; *) is_private_ipv4 "$host" || public="$host" ;; esac
      ;;
  esac
  printf '[monitor-v2] 网页没有加密，只在现场内网用 / Plain HTTP: use it on the venue LAN only.\n'
  if [ -n "$public" ]; then
    printf '[monitor-v2] 注意 / WARNING: %s 是公网地址，请用防火墙挡住外网访问 %s 端口 / public address: block port %s from the Internet.\n' "$public" "$port" "$port"
  fi
  [ "$DRY_RUN" = "0" ] && [ -z "$ROOT" ] || return 0
  if command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1 &&
    ! firewall-cmd --query-port="${port}/tcp" >/dev/null 2>&1; then
    printf '[monitor-v2] 防火墙开着，没看到这个端口的放行规则，别的电脑打不开时运行 / Firewall is on without a rule for this port; if other computers cannot open it:\n'
    printf '    sudo firewall-cmd --permanent --add-port=%s/tcp && sudo firewall-cmd --reload\n' "$port"
  elif command -v ufw >/dev/null 2>&1 && LC_ALL=C ufw status 2>/dev/null | grep -q '^Status: active' &&
    ! LC_ALL=C ufw status 2>/dev/null | grep -Eq "^${port}(/tcp)?[[:space:]]+ALLOW"; then
    printf '[monitor-v2] 防火墙开着，没看到这个端口的放行规则，别的电脑打不开时运行 / Firewall is on without a rule for this port; if other computers cannot open it:\n'
    printf '    sudo ufw allow %s/tcp\n' "$port"
  fi
}

resolve_package() {
  if [ -z "$PKG" ] && [ -x "${LIB_DIR}/../bin/monitor" ] && [ -f "${LIB_DIR}/../SHA256SUMS" ]; then
    PKG="$(cd "${LIB_DIR}/.." && pwd)"
  fi
  [ -n "$PKG" ] || die "--package is required"
  if [ -f "$PKG" ]; then
    local stage_dir sub
    stage_dir="$(mktemp -d)"
    register_temp_path "$stage_dir"
    tar -xzf "$PKG" -C "$stage_dir" || die "failed to extract package archive: $PKG"
    if [ -f "${stage_dir}/SHA256SUMS" ]; then
      PKG="$stage_dir"
    else
      sub="$(find "$stage_dir" -mindepth 1 -maxdepth 1 -type d | head -n1 || true)"
      if [ -z "$sub" ] || [ ! -f "${sub}/SHA256SUMS" ]; then
        die "package archive missing SHA256SUMS: $PKG"
      fi
      PKG="$sub"
    fi
  fi
}

verify_package() {
  resolve_package
  [ -d "$PKG" ] || die "package directory not found: $PKG"
  [ -f "${PKG}/SHA256SUMS" ] || die "package checksum file missing SHA256SUMS: $PKG"
  if grep -qE '(^|[[:space:]]|/)\.\.(/|$)' "${PKG}/SHA256SUMS"; then
    die "package checksum manifest contains forbidden path traversal"
  fi
  (cd "$PKG" && sha256sum --quiet --strict -c SHA256SUMS >/dev/null) || die "package checksum verification failed: $PKG"
  [ -x "${PKG}/bin/monitor" ] || die "package missing executable bin/monitor: $PKG"
}

package_version() {
  local pkg rel ver
  pkg="$1"
  rel="${pkg}/docs/RELEASE"
  ver=""
  if [ -f "$rel" ]; then
    ver="$(sed -n -e 's/^version=[[:space:]]*//p' -e 's/^Version:[[:space:]]*//p' "$rel" | head -n1 | tr -d '[:space:]')"
  fi
  if [ -z "$ver" ] && [ -x "${pkg}/bin/monitor" ]; then
    ver="$("${pkg}/bin/monitor" version 2>/dev/null | head -n1 | tr -d '[:space:]' || true)"
  fi
  if [ -z "$ver" ] && [ -f "${pkg}/VERSION" ]; then
    ver="$(head -n1 "${pkg}/VERSION" | tr -d '[:space:]')"
  fi
  case "$ver" in
    ''|*/*|*' '*|.*) die "invalid package version: ${ver:-<empty>}" ;;
  esac
  printf '%s\n' "$ver"
}

pkg_has_asset() {
  local pkg relpath candidate
  pkg="$1"
  relpath="$2"
  for candidate in \
    "${pkg}/deploy/v2/${relpath}" \
    "${pkg}/deploy/${relpath}" \
    "${pkg}/${relpath}"; do
    if [ -e "$candidate" ]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  return 1
}

pkg_asset() {
  local found
  found="$(pkg_has_asset "$1" "$2" || true)"
  [ -n "$found" ] || die "package missing asset: $2"
  printf '%s\n' "$found"
}

has_standalone_binaries() {
  local rel_dir
  rel_dir="$1"
  [ -x "${rel_dir}/bin/monitor" ] &&
    [ -x "${rel_dir}/bin/prometheus" ] &&
    [ -x "${rel_dir}/bin/promtool" ] &&
    { [ -x "${rel_dir}/bin/somnus-probe" ] || [ -x "${rel_dir}/bin/blackbox_exporter" ]; } &&
    [ -x "${rel_dir}/bin/snmp_exporter" ] &&
    { [ -x "${rel_dir}/bin/somnus-snmp" ] || ! has_somnus_snmp "$rel_dir"; } &&
    pkg_has_asset "$rel_dir" "standalone/snmp-upstream.yml" >/dev/null
}

# has_somnus_snmp REL: the release has somnus-snmp (2.3.0 on).
has_somnus_snmp() {
  pkg_has_asset "$1" "systemd/monitor-v2-snmp.service" >/dev/null
}

# somnus_snmp_unit prints its service when it is installed.
somnus_snmp_unit() {
  if [ -f "$(p "$UNIT_DIR")/monitor-v2-snmp.service" ]; then
    printf 'monitor-v2-snmp.service\n'
  fi
}

# release_probe_unit REL names the service of a release that asks the devices:
# somnus-probe, and Blackbox before 2.2.9.
release_probe_unit() {
  if pkg_has_asset "$1" "systemd/monitor-v2-blackbox.service" >/dev/null; then
    printf 'monitor-v2-blackbox.service\n'
  else
    printf 'monitor-v2-probe.service\n'
  fi
}

# probe_unit names the one that is installed.
probe_unit() {
  if [ -f "$(p "$UNIT_DIR")/monitor-v2-blackbox.service" ]; then
    printf 'monitor-v2-blackbox.service\n'
  else
    printf 'monitor-v2-probe.service\n'
  fi
}

# write_units REL MODE installs the service units of a release. Going from
# 2.2.8 to 2.2.9 Blackbox leaves for somnus-probe, going back it returns.
write_units() {
  local rel_dir mode unit_dir name src probe history
  rel_dir="$1"
  mode="$2"
  unit_dir="$(p "$UNIT_DIR")"
  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: render systemd units into ${unit_dir} (mode=${mode})"
    return 0
  fi
  mkdir -p "$unit_dir"
  src="$(pkg_asset "$rel_dir" "systemd/monitor-v2.service")"
  render_template "$src" "${unit_dir}/${UNIT_NAME}"
  chmod 0644 "${unit_dir}/${UNIT_NAME}"
  [ "$mode" = "standalone" ] || return 0
  probe="$(release_probe_unit "$rel_dir")"
  for name in monitor-v2-blackbox.service monitor-v2-probe.service; do
    if [ "$name" != "$probe" ] && [ -f "${unit_dir}/${name}" ]; then
      systemctl_do disable --now "$name" || true
      rm -f -- "${unit_dir:?}/${name}"
    fi
  done
  # Back to a release without it: Prometheus asks the SNMP Exporter again,
  # because the prometheus.yml of that release knows nothing else.
  if ! has_somnus_snmp "$rel_dir" && [ -f "${unit_dir}/monitor-v2-snmp.service" ]; then
    systemctl_do disable --now monitor-v2-snmp.service || true
    rm -f -- "${unit_dir:?}/monitor-v2-snmp.service"
  fi
  # The unit may write there and does not start without it.
  history="$(release_history_dir "$rel_dir")"
  if [ -n "$history" ] && [ ! -d "$(p "$DATA_DIR")/${history}" ]; then
    mkdir -p -- "$(p "$DATA_DIR")/${history}"
    if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
      chown "${SERVICE_USER}:${SERVICE_USER}" "$(p "$DATA_DIR")/${history}"
    fi
  fi
  for name in "$probe" monitor-v2-prometheus.service monitor-v2-snmp-exporter.service monitor-v2-snmp.service; do
    [ "$name" != "monitor-v2-snmp.service" ] || has_somnus_snmp "$rel_dir" || continue
    src="$(pkg_asset "$rel_dir" "systemd/${name}")"
    render_template "$src" "${unit_dir}/${name}"
    chmod 0644 "${unit_dir}/${name}"
  done
}

# check_probe REL: before anything is stopped, the programs run on this server
# and their addresses are ones they accept.
check_probe() {
  "$1/bin/somnus-snmp" --version >/dev/null || die "somnus-snmp does not run on this server"
  is_loopback_listen "$SOMNUS_SNMP_LISTEN" || die "somnus-snmp listens on loopback only (got ${SOMNUS_SNMP_LISTEN}); name another address with --somnus-snmp-listen"
  "$1/bin/somnus-probe" --version >/dev/null || die "somnus-probe does not run on this server"
  is_loopback_listen "$PROBE_LISTEN" || die "somnus-probe listens on loopback only (got ${PROBE_LISTEN}); name another address with --probe-listen"
}

stop_services() {
  local own
  systemctl_do stop "$UNIT_NAME" || true
  if [ "$1" = "standalone" ]; then
    own="$(somnus_snmp_unit)"
    systemctl_do stop monitor-v2-prometheus.service monitor-v2-snmp-exporter.service ${own:+"$own"} "$(probe_unit)" || true
  fi
}

# start_stack starts what Somnus reads from and waits until it answers.
start_stack() {
  local own
  own="$(somnus_snmp_unit)"
  # Enabled as well: after an upgrade or a rollback the probe may be another.
  systemctl_do enable --now "$(probe_unit)" monitor-v2-snmp-exporter.service ${own:+"$own"} monitor-v2-prometheus.service || return 1
  wait_http_url "http://${PROBE_LISTEN}/-/healthy" 30
  wait_http_url "http://${SNMP_LISTEN}/-/healthy" 30
  [ -z "$own" ] || wait_http_url "http://${SOMNUS_SNMP_LISTEN}/-/healthy" 30
  wait_http_url "http://${PROM_LISTEN}/-/ready" 45
}

start_services() {
  systemctl_do daemon-reload
  if [ "$1" = "standalone" ]; then
    start_stack || return 1
  fi
  systemctl_do start "$UNIT_NAME"
}

# release_history_dir REL names the folder below DATA_DIR in which the
# Prometheus of a release keeps the history. 2.3.2 brought Prometheus 3 and a
# folder of its own (prometheus-v3): Prometheus 2.53 is not made to read what
# version 3 wrote, so the folder of the older releases (prometheus) is left as
# it was. Going back to one of them, by whichever script, finds it there.
release_history_dir() {
  local unit
  unit="$(pkg_has_asset "$1" "systemd/monitor-v2-prometheus.service" || true)"
  [ -n "$unit" ] || return 0
  sed -n 's|^ExecStart=.*--storage\.tsdb\.path=@DATA@/\([^[:space:]]*\).*|\1|p' "$unit" | head -n1
}

# check_history_space FROM: carrying the history over takes hardly any room at
# first, but the files the two folders share become separate ones over the
# weeks. There has to be room for that before anything is stopped.
check_history_space() {
  local dir need free
  dir="$(p "$DATA_DIR")/$1"
  [ -d "$dir" ] || return 0
  # Prometheus is running: a file that goes while they are counted is no error.
  need="$(du -sk -- "${dir}/" 2>/dev/null | cut -f1 || true)"
  need=$((${need:-0} / 1024 + 1024))
  free=$(($(df -Pk -- "$(p "$DATA_DIR")" | awk 'NR == 2 { print $4 }') / 1024))
  if [ "$free" -lt "$need" ]; then
    log "历史曲线要留一份给退回用，需要 ${need} MB 空间，现在只剩 ${free} MB。先腾出空间再升级。"
    die "not enough disk space to keep the history for a rollback: ${need} MB needed, ${free} MB free; service left running"
  fi
}

# carry_history FROM TO gives the folder TO the history of FROM, which stays as
# it is. Prometheus never changes a finished block, so blocks are linked, not
# copied; the last hours (WAL and head) are copied. An earlier TO is replaced;
# blocks only it has (from before a rollback) are kept. Prometheus is stopped.
carry_history() {
  local from to tmp item name
  from="$(p "$DATA_DIR")/$1"
  to="$(p "$DATA_DIR")/$2"
  tmp="${to}.tmp"
  rm -rf -- "$tmp" || return 1
  mkdir -- "$tmp" || return 1
  chown --reference="$from" -- "$tmp" && chmod --reference="$from" -- "$tmp" || return 1
  for item in "$from"/* "$to"/*; do
    name="$(basename "$item")"
    if [ -f "${item}/meta.json" ]; then
      [ ! -e "${tmp}/${name}" ] || continue
      cp -al -- "$item" "${tmp}/${name}" 2>/dev/null && continue
      # Another file system, or one without links.
      rm -rf -- "${tmp:?}/${name}"
    elif [ "$(dirname "$item")" != "$from" ] || [ ! -e "$item" ]; then
      continue
    else
      case "$name" in lock | queries.active | *.tmp*) continue ;; esac
    fi
    cp -a -- "$item" "${tmp}/${name}" || return 1
  done
  sync -f "$tmp" || return 1
  rm -rf -- "$to" && mv -T -- "$tmp" "$to" || return 1
  record "history carried over from $1 to $2; $1 stays as it is for a rollback"
}

switch_link() {
  local target link tmp_link
  target="$1"
  link="$2"
  tmp_link="${link}.tmp.$$"
  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: ln -sfn $target $link"
    return 0
  fi
  ln -sfn -- "$target" "$tmp_link"
  mv -Tf -- "$tmp_link" "$link"
}

systemctl_do() {
  if [ "$DRY_RUN" = "1" ]; then
    log "dry-run: systemctl $*"
    return 0
  fi
  if [ "$USE_SYSTEMD" = "0" ]; then
    log "systemd disabled (--no-systemd): skipped systemctl $*"
    return 0
  fi
  systemctl "$@"
}

service_active() {
  [ "$USE_SYSTEMD" = "1" ] && [ "$DRY_RUN" = "0" ] && systemctl is-active --quiet "$UNIT_NAME"
}

config_path() {
  printf '%s/config.json\n' "$(p "$ETC_DIR")"
}

json_string_field() {
  local file key match
  file="$1"
  key="$2"
  [ -f "$file" ] || return 1
  match="$(grep -o "\"${key}\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" "$file" | head -n1 || true)"
  [ -n "$match" ] || return 1
  printf '%s\n' "$match" | sed -n 's/.*:[[:space:]]*"\([^"]*\)"/\1/p'
}

json_bool_field() {
  local file key match
  file="$1"
  key="$2"
  [ -f "$file" ] || return 1
  match="$(grep -o "\"${key}\"[[:space:]]*:[[:space:]]*\(true\|false\)" "$file" | head -n1 || true)"
  [ -n "$match" ] || return 1
  printf '%s\n' "$match" | sed -n 's/.*:[[:space:]]*\(true\|false\)/\1/p'
}

json_str_from_text() {
  local text key match
  text="$1"
  key="$2"
  match="$(printf '%s\n' "$text" | grep -o "\"${key}\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" | head -n1 || true)"
  [ -n "$match" ] || return 1
  printf '%s\n' "$match" | sed -n 's/.*:[[:space:]]*"\([^"]*\)"/\1/p'
}

json_int_from_text() {
  local text key match
  text="$1"
  key="$2"
  match="$(printf '%s\n' "$text" | grep -o "\"${key}\"[[:space:]]*:[[:space:]]*[0-9][0-9]*" | head -n1 || true)"
  [ -n "$match" ] || return 1
  printf '%s\n' "$match" | sed -n 's/.*:[[:space:]]*\([0-9][0-9]*\)/\1/p'
}

json_bool_from_text() {
  local text key match
  text="$1"
  key="$2"
  match="$(printf '%s\n' "$text" | grep -o "\"${key}\"[[:space:]]*:[[:space:]]*\(true\|false\)" | head -n1 || true)"
  [ -n "$match" ] || return 1
  printf '%s\n' "$match" | sed -n 's/.*:[[:space:]]*\(true\|false\)/\1/p'
}

unit_listen_addr() {
  local unit_file
  unit_file="$1"
  [ -f "$unit_file" ] || return 1
  sed -n 's/^ExecStart=.*--\(web\.listen-address=\|listen \)\([^[:space:]]*\).*/\2/p' "$unit_file" | head -n1
}

load_installed_listens() {
  local cfg prom_cfg unit_dir val
  cfg="$(config_path)"
  unit_dir="$(p "$UNIT_DIR")"

  if [ "$PROM_LISTEN_SET" = "0" ]; then
    if [ -f "$cfg" ]; then
      prom_cfg="$(json_string_field "$cfg" "prometheus_url" || true)"
      if [ -n "$prom_cfg" ]; then
        prom_cfg="${prom_cfg#http://}"
        prom_cfg="${prom_cfg#https://}"
        prom_cfg="${prom_cfg%%/*}"
        if [ -n "$prom_cfg" ]; then
          PROM_LISTEN="$prom_cfg"
        fi
      fi
    fi
    val="$(unit_listen_addr "${unit_dir}/monitor-v2-prometheus.service" || true)"
    if [ -n "$val" ]; then
      PROM_LISTEN="$val"
    fi
  fi

  if [ "$PROBE_LISTEN_SET" = "0" ]; then
    val="$(unit_listen_addr "${unit_dir}/$(probe_unit)" || true)"
    if [ -n "$val" ]; then
      PROBE_LISTEN="$val"
    fi
  fi

  if [ "$SNMP_LISTEN_SET" = "0" ]; then
    val="$(unit_listen_addr "${unit_dir}/monitor-v2-snmp-exporter.service" || true)"
    if [ -n "$val" ]; then
      SNMP_LISTEN="$val"
    fi
  fi

  if [ "$SOMNUS_SNMP_LISTEN_SET" = "0" ]; then
    val="$(unit_listen_addr "${unit_dir}/monitor-v2-snmp.service" || true)"
    if [ -n "$val" ]; then
      SOMNUS_SNMP_LISTEN="$val"
    fi
  fi

  if [ "$PING_LISTEN_SET" = "0" ]; then
    val="$(sed -n 's/^Environment=MONITOR_PING_LISTEN=//p' "${unit_dir}/${UNIT_NAME}" 2>/dev/null | head -n1 || true)"
    if [ -n "$val" ]; then
      PING_LISTEN="$val"
    fi
  fi
}

effective_listen() {
  local cfg parsed
  cfg="$(config_path)"
  if [ -f "$cfg" ]; then
    parsed="$(json_string_field "$cfg" "listen" || true)"
    if [ -n "$parsed" ]; then
      printf '%s\n' "$parsed"
      return 0
    fi
  fi
  # The program's own default when the file names no address.
  printf '127.0.0.1:18090\n'
}

effective_prom_listen() {
  local cfg parsed
  cfg="$(config_path)"
  if [ -f "$cfg" ]; then
    parsed="$(json_string_field "$cfg" "prometheus_url" || true)"
    if [ -n "$parsed" ]; then
      parsed="${parsed#http://}"
      parsed="${parsed#https://}"
      parsed="${parsed%%/*}"
      if [ -n "$parsed" ]; then
        printf '%s\n' "$parsed"
        return 0
      fi
    fi
  fi
  printf '%s\n' "$PROM_LISTEN"
}

installed_deploy_mode() {
  local cfg mode shadow
  cfg="$(config_path)"
  if [ -f "$cfg" ]; then
    mode="$(json_string_field "$cfg" "deploy_mode" || true)"
    if [ "$mode" = "standalone" ] || [ "$mode" = "shadow" ]; then
      printf '%s\n' "$mode"
      return 0
    fi
    shadow="$(json_bool_field "$cfg" "shadow_mode" || true)"
    if [ "$shadow" = "false" ]; then
      printf 'standalone\n'
      return 0
    fi
    printf 'shadow\n'
    return 0
  fi
  if [ -f "$(p "$ETC_DIR")/prometheus/prometheus.yml" ] || [ -f "$(p "$UNIT_DIR")/monitor-v2-prometheus.service" ]; then
    printf 'standalone\n'
  else
    printf 'shadow\n'
  fi
}

# READINESS records whether readiness was actually verified. Without systemd
# the scripts do not start the services, so readiness is NOT VERIFIED and is
# recorded as such instead of being reported as passed.
# shellcheck disable=SC2034 # read by the sourcing scripts
READINESS="verified"

wait_http_url() {
  local url timeout deadline now code
  url="$1"
  timeout="${2:-60}"
  if [ "$DRY_RUN" = "1" ]; then
    return 0
  fi
  if [ "$USE_SYSTEMD" = "0" ]; then
    # shellcheck disable=SC2034
    READINESS="not_verified"
    log "readiness NOT VERIFIED for ${url}: --no-systemd, services were not started by this script"
    return 0
  fi
  command -v curl >/dev/null 2>&1 || die "curl is required to verify readiness of $url"
  deadline=$(( $(date +%s) + timeout ))
  while :; do
    code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 2 "$url" || true)"
    if [ "$code" = "200" ]; then
      return 0
    fi
    now="$(date +%s)"
    if [ "$now" -ge "$deadline" ]; then
      die "timed out waiting for HTTP 200 at $url (last code=$code)"
    fi
    sleep 1
  done
}

wait_ready() {
  local timeout addr
  timeout="${1:-60}"
  addr="$(local_addr "$(effective_listen)")"
  wait_http_url "http://${addr}/readyz" "$timeout"
}

schema_check_ro() {
  local bin cfg allow_missing data_override out compatible args
  bin="$1"
  cfg="$2"
  allow_missing="${3:-0}"
  data_override="${4:-}"
  [ -x "$bin" ] || die "monitor binary missing or not executable: $bin"
  args=(schema-check -config "$cfg")
  if [ "$allow_missing" = "1" ]; then
    args+=(-allow-missing)
  fi
  out="$(run_monitor_bin "$bin" "$data_override" "${args[@]}" 2>&1)" || {
    log "schema-check failed for ${bin}: ${out}"
    return 1
  }
  compatible="$(json_bool_from_text "$out" "compatible" || true)"
  if [ "$compatible" != "true" ]; then
    log "schema-check reported incompatible schema for ${bin}: ${out}"
    return 1
  fi
  printf '%s\n' "$out"
}

schema_version_ro() {
  local bin cfg allow_missing data_override out ver
  bin="$1"
  cfg="$2"
  allow_missing="${3:-0}"
  data_override="${4:-}"
  out="$(schema_check_ro "$bin" "$cfg" "$allow_missing" "$data_override")" || return 1
  ver="$(json_int_from_text "$out" "schema_version" || true)"
  [ -n "$ver" ] || die "schema-check output missing schema_version: $out"
  printf '%s\n' "$ver"
}

sed_escape() {
  printf '%s' "$1" | sed 's/[&|\\]/\\&/g'
}

render_template() {
  local src dst esc_prefix esc_etc esc_data esc_user esc_listen esc_prom esc_probe esc_snmp esc_own esc_ping esc_targets
  src="$1"
  dst="$2"
  esc_prefix="$(sed_escape "$(p "$PREFIX")")"
  esc_etc="$(sed_escape "$(p "$ETC_DIR")")"
  esc_data="$(sed_escape "$(p "$DATA_DIR")")"
  esc_user="$(sed_escape "$SERVICE_USER")"
  esc_listen="$(sed_escape "$LISTEN")"
  esc_prom="$(sed_escape "$PROM_LISTEN")"
  esc_probe="$(sed_escape "$PROBE_LISTEN")"
  esc_snmp="$(sed_escape "$SNMP_LISTEN")"
  esc_own="$(sed_escape "$SOMNUS_SNMP_LISTEN")"
  esc_ping="$(sed_escape "$PING_LISTEN")"
  esc_targets="$(sed_escape "$(p "$DATA_DIR")/targets")"
  sed \
    -e "s|@PREFIX@|${esc_prefix}|g" \
    -e "s|@ETC@|${esc_etc}|g" \
    -e "s|@DATA@|${esc_data}|g" \
    -e "s|@TARGETS@|${esc_targets}|g" \
    -e "s|@USER@|${esc_user}|g" \
    -e "s|@LISTEN@|${esc_listen}|g" \
    -e "s|@PROM_LISTEN@|${esc_prom}|g" \
    -e "s|@PROBE_LISTEN@|${esc_probe}|g" \
    -e "s|@BLACKBOX_LISTEN@|${esc_probe}|g" \
    -e "s|@SNMP_LISTEN@|${esc_snmp}|g" \
    -e "s|@SOMNUS_SNMP_LISTEN@|${esc_own}|g" \
    -e "s|@PING_LISTEN@|${esc_ping}|g" \
    "$src" >"$dst"
}

# ---------------------------------------------------------------------------
# Deploy state: interruption journal, schema registry and config snapshots.
# Everything lives under DATA_DIR/deploy-state (0700) and survives upgrades.

state_dir() {
  printf '%s/deploy-state\n' "$(p "$DATA_DIR")"
}

journal_file() {
  printf '%s/inflight\n' "$(state_dir)"
}

# journal_begin OP KEY=VALUE... records an operation that changes the running
# system. It is removed only when the operation finishes (successfully or
# with a completed automatic recovery); an interrupted operation leaves it,
# and the next run refuses to continue until it is recovered.
journal_begin() {
  local op dir
  op="$1"
  shift
  [ "$DRY_RUN" = "1" ] && return 0
  dir="$(state_dir)"
  install -d -m 0700 "$dir"
  {
    printf 'op=%s\n' "$op"
    printf 'started=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    printf 'pid=%s\n' "$$"
    printf '%s\n' "$@"
    printf 'phase=started\n'
  } >"$(journal_file).tmp"
  mv -f -- "$(journal_file).tmp" "$(journal_file)"
}

journal_phase() {
  [ "$DRY_RUN" = "1" ] && return 0
  [ -f "$(journal_file)" ] || return 0
  printf 'phase=%s\n' "$1" >>"$(journal_file)"
  record "journal phase=$1"
  # Fault injection for the interruption tests: the operation dies exactly
  # as a power loss or kill -9 at this phase would leave it.
  if [ -n "${MONITOR_V2_DEPLOY_KILL_AT:-}" ] && [ "${MONITOR_V2_DEPLOY_KILL_AT}" = "$1" ]; then
    kill -9 "$$"
  fi
}

journal_end() {
  [ "$DRY_RUN" = "1" ] && return 0
  rm -f -- "$(journal_file)"
}

journal_get() {
  local key
  key="$1"
  [ -f "$(journal_file)" ] || return 1
  sed -n "s/^${key}=//p" "$(journal_file)" | tail -n1
}

# check_journal OP: refuses when an earlier operation was interrupted, unless
# OP is allowed to resume it (install resumes install; rollback is the
# recovery path for everything).
check_journal() {
  local op prev phase
  op="$1"
  [ -f "$(journal_file)" ] || return 0
  prev="$(journal_get op || true)"
  phase="$(journal_get phase || true)"
  if [ "$op" = "rollback" ] || { [ "$op" = "install" ] && [ "$prev" = "install" ]; }; then
    log "resuming after interrupted ${prev} (phase=${phase})"
    return 0
  fi
  log "an earlier ${prev} was interrupted at phase=${phase}:"
  sed 's/^/[monitor-v2]   /' "$(journal_file)" >&2
  die "recover first: rollback.sh --level program --to <old release>, or rollback.sh --level data --backup <backup> --with-program --to <old release> (both clear the journal on success)"
}

registry_file() {
  printf '%s/schema-registry\n' "$(state_dir)"
}

# registry_set VERSION SCHEMA remembers the highest schema a release runs on.
registry_set() {
  local ver schema f
  ver="$1"
  schema="$2"
  [ "$DRY_RUN" = "1" ] && return 0
  install -d -m 0700 "$(state_dir)"
  f="$(registry_file)"
  touch "$f"
  grep -v "^${ver} " "$f" >"${f}.tmp" || true
  printf '%s %s\n' "$ver" "$schema" >>"${f}.tmp"
  mv -f -- "${f}.tmp" "$f"
}

registry_get() {
  local f
  f="$(registry_file)"
  [ -f "$f" ] || return 1
  awk -v v="$1" '$1 == v { print $2 }' "$f" | tail -n1
}

# release_max_schema REL prints the newest schema the release's program can
# open: its own schema-check, else the release metadata, else the registry.
# Unknown is an error: callers refuse instead of guessing.
release_max_schema() {
  local rel out v
  rel="$1"
  # Probe the program against a database path that does not exist: no file
  # is created and only binary_schema is of interest.
  out="$(MONITOR_DATA_DIR="$(state_dir)/.probe-absent-$$" "${rel}/bin/monitor" schema-check -allow-missing 2>/dev/null || true)"
  v="$(json_int_from_text "$out" "binary_schema" || true)"
  if [ -z "$v" ] && [ -f "${rel}/docs/RELEASE" ]; then
    v="$(sed -n 's/^schema\(_version\)\{0,1\}=\([0-9][0-9]*\)$/\2/p' "${rel}/docs/RELEASE" | head -n1)"
  fi
  if [ -z "$v" ]; then
    v="$(registry_get "$(basename "$rel")" || true)"
  fi
  [ -n "$v" ] || return 1
  printf '%s\n' "$v"
}

# sqlite_header_user_version FILE reads PRAGMA user_version from the database
# header without opening it (offset 60, big-endian). Only valid when no WAL
# holds newer pages: a non-empty -wal file makes it unknown.
sqlite_header_user_version() {
  local db wal
  db="$1"
  wal="${db}-wal"
  [ -f "$db" ] || return 1
  if [ -s "$wal" ]; then
    return 1
  fi
  od -An -tu1 -j60 -N4 "$db" | awk 'NF == 4 { print $1 * 16777216 + $2 * 65536 + $3 * 256 + $4 }'
}

# db_schema_version CFG [DATA_OVERRIDE] [BIN...] prints the schema of the
# database read-only: through the first given binary that has schema-check,
# else from the file header. Never runs migrate.
db_schema_version() {
  local cfg data_override bin out v dbfile
  cfg="$1"
  data_override="$2"
  shift 2
  for bin in "$@"; do
    [ -x "$bin" ] || continue
    out="$(run_monitor_bin "$bin" "$data_override" schema-check -config "$cfg" 2>/dev/null || true)"
    v="$(json_int_from_text "$out" "schema_version" || true)"
    if [ -n "$v" ]; then
      printf '%s\n' "$v"
      return 0
    fi
  done
  if [ -n "$data_override" ]; then
    dbfile="${data_override}/monitor.db"
  else
    dbfile="$(p "$DATA_DIR")/monitor.db"
  fi
  sqlite_header_user_version "$dbfile"
}

# snapshot_etc VERSION copies the configuration a release runs with, so a
# rollback to that release restores it (an older program may reject newer
# config fields). SNMP credentials are not copied.
snapshot_etc() {
  local ver etc dst f
  ver="$1"
  [ "$DRY_RUN" = "1" ] && return 0
  etc="$(p "$ETC_DIR")"
  dst="$(state_dir)/etc-${ver}"
  install -d -m 0700 "$(state_dir)"
  rm -rf -- "${dst}.tmp"
  install -d -m 0700 "${dst}.tmp"
  for f in config.json monitor.json infra.json v2-scrape.env prometheus/prometheus.yml prometheus/monitor-v2.rules.yml \
    blackbox/config.yml snmp/upstream.yml snmp/modules.yml; do
    if [ -f "${etc}/${f}" ]; then
      install -d -m 0700 "$(dirname "${dst}.tmp/${f}")"
      cp -p -- "${etc}/${f}" "${dst}.tmp/${f}"
    fi
  done
  rm -rf -- "$dst"
  mv -T -- "${dst}.tmp" "$dst"
  share_etc_snapshot "$ver"
}

# share_etc_snapshot VERSION lets the service account read the snapshot: a
# rollback runs the target program as that account, with that configuration.
# It may enter the folders and change nothing; the files keep their modes.
share_etc_snapshot() {
  local dir
  dir="$(state_dir)/etc-${1}"
  [ "$DRY_RUN" = "1" ] && return 0
  if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
    chgrp -- "$SERVICE_USER" "$(state_dir)"
    chmod g+x -- "$(state_dir)"
    find "$dir" -type d -exec chown "root:${SERVICE_USER}" {} + -exec chmod 0750 {} +
  fi
}

has_etc_snapshot() {
  [ -f "$(state_dir)/etc-${1}/config.json" ]
}

# restore_etc VERSION puts the snapshot of VERSION back (the current files
# were snapshotted under the current version first by the caller).
restore_etc() {
  local ver etc src f
  ver="$1"
  [ "$DRY_RUN" = "1" ] && return 0
  etc="$(p "$ETC_DIR")"
  src="$(state_dir)/etc-${ver}"
  (cd "$src" && find . -type f) | while IFS= read -r f; do
    f="${f#./}"
    install -d "$(dirname "${etc}/${f}")"
    cp -p -- "${src}/${f}" "${etc}/${f}.restore.$$"
    mv -f -- "${etc}/${f}.restore.$$" "${etc}/${f}"
  done
}
