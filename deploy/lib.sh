#!/usr/bin/env bash
# Shared deployment library for Somnus (install, upgrade, rollback,
# scrape-profile, uninstall). Keep dependencies limited to standard POSIX/GNU
# coreutils, flock, tar, sha256sum, curl, and optional systemd tools.

ROOT="${ROOT:-}"
PREFIX="${PREFIX:-/opt/somnus}"
ETC_DIR="${ETC_DIR:-/etc/somnus}"
DATA_DIR="${DATA_DIR:-/var/lib/somnus}"
UNIT_NAME="${UNIT_NAME:-somnus.service}"
# Not somnus, which may be a person's.
SERVICE_USER="${SERVICE_USER:-_somnus}"
# The folder of the Prometheus history below DATA_DIR (somnus-prometheus.service).
HISTORY_DIR=prometheus-v3
# Where the install command of the README unpacks its downloads.
PACKAGES_DIR="${PACKAGES_DIR:-/opt/somnus-packages}"
UNIT_DIR="${UNIT_DIR:-/etc/systemd/system}"
# Web address of the console. Empty: DEFAULT_LISTEN, the venue LAN.
LISTEN="${LISTEN:-}"
DEFAULT_LISTEN=0.0.0.0:8088
PROM_LISTEN="${PROM_LISTEN:-127.0.0.1:19090}"
PROBE_LISTEN="${PROBE_LISTEN:-127.0.0.1:19115}"
SNMP_LISTEN="${SNMP_LISTEN:-127.0.0.1:19116}"
# somnus-snmp, beside the SNMP Exporter; the System health page says which of
# the two reads.
SOMNUS_SNMP_LISTEN="${SOMNUS_SNMP_LISTEN:-127.0.0.1:19117}"
# Counters of the pings of Somnus, scraped by the local Prometheus.
PING_LISTEN="${PING_LISTEN:-127.0.0.1:19120}"
PROM_LISTEN_SET=0
PROBE_LISTEN_SET=0
SNMP_LISTEN_SET=0
SOMNUS_SNMP_LISTEN_SET=0
PING_LISTEN_SET=0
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
  printf '[somnus] %s\n' "$*" >&2
}

die() {
  printf '[somnus] ERROR: %s\n' "$*" >&2
  exit 1
}

record() {
  local data_dir
  printf '[somnus] %s\n' "$*"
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
      --probe-listen)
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
        # The one there is, still taken from commands written down earlier.
        [ "${2:-}" = "standalone" ] || die "invalid --mode: ${2:-} (there is only standalone)"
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

somnus_bin() {
  printf '%s/current/bin/somnus\n' "$(p "$PREFIX")"
}

# unit PART names a service beside the main one.
unit() {
  printf 'somnus-%s.service\n' "$1"
}

run_somnus() {
  local bin data_override
  bin="$1"
  data_override="$2"
  shift 2
  if [ -n "$data_override" ]; then
    as_service env "SOMNUS_DATA_DIR=${data_override}" "$bin" "$@"
  elif [ -n "$ROOT" ]; then
    as_service env "SOMNUS_DATA_DIR=$(p "$DATA_DIR")" "$bin" "$@"
  else
    as_service "$bin" "$@"
  fi
}

somnus_cmd() {
  local bin
  bin="${SOMNUS_BIN:-$(somnus_bin)}"
  run_somnus "$bin" "" "$@"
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

# check_listen ADDR refuses an address the program would reject, before
# anything is written or stopped. The package's own program has the last word,
# so a saved address always starts.
check_listen() {
  local addr port probe out
  addr="$1"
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
  probe="$(mktemp -d)"
  register_temp_path "$probe"
  printf '{"listen": "%s"}\n' "$addr" >"${probe}/config.json"
  # The database path does not exist: only the configuration is checked.
  out="$(env SOMNUS_LISTEN= SOMNUS_DATA_DIR="${probe}/absent" "${PKG}/bin/somnus" schema-check -allow-missing -config "${probe}/config.json" 2>&1)" ||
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

# require_free_port ADDR: another program on the port would answer the
# readiness check in our place, so an occupied port stops the operation early.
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
    printf '\n[somnus] 网页地址 / Open: http://%s （只有这台服务器自己能打开 / this server only）\n' "$addr"
    printf '[somnus] 让别的电脑也能打开 / To serve the LAN:\n'
    printf '    sudo %s/current/deploy/install.sh --listen %s\n' "$(p "$PREFIX")" "$DEFAULT_LISTEN"
    return 0
  fi
  printf '\n[somnus] 网页地址 / Open:\n'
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
  printf '[somnus] 网页没有加密，只在现场内网用 / Plain HTTP: use it on the venue LAN only.\n'
  if [ -n "$public" ]; then
    printf '[somnus] 注意 / WARNING: %s 是公网地址，请用防火墙挡住外网访问 %s 端口 / public address: block port %s from the Internet.\n' "$public" "$port" "$port"
  fi
  [ "$DRY_RUN" = "0" ] && [ -z "$ROOT" ] || return 0
  if command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1 &&
    ! firewall-cmd --query-port="${port}/tcp" >/dev/null 2>&1; then
    printf '[somnus] 防火墙开着，没看到这个端口的放行规则，别的电脑打不开时运行 / Firewall is on without a rule for this port; if other computers cannot open it:\n'
    printf '    sudo firewall-cmd --permanent --add-port=%s/tcp && sudo firewall-cmd --reload\n' "$port"
  elif command -v ufw >/dev/null 2>&1 && LC_ALL=C ufw status 2>/dev/null | grep -q '^Status: active' &&
    ! LC_ALL=C ufw status 2>/dev/null | grep -Eq "^${port}(/tcp)?[[:space:]]+ALLOW"; then
    printf '[somnus] 防火墙开着，没看到这个端口的放行规则，别的电脑打不开时运行 / Firewall is on without a rule for this port; if other computers cannot open it:\n'
    printf '    sudo ufw allow %s/tcp\n' "$port"
  fi
}

resolve_package() {
  if [ -z "$PKG" ] && [ -x "${LIB_DIR}/../bin/somnus" ] && [ -f "${LIB_DIR}/../SHA256SUMS" ]; then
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
  [ -x "${PKG}/bin/somnus" ] || die "package missing executable bin/somnus: $PKG"
}

package_version() {
  local pkg rel ver
  pkg="$1"
  rel="${pkg}/docs/RELEASE"
  ver=""
  if [ -f "$rel" ]; then
    ver="$(sed -n -e 's/^version=[[:space:]]*//p' -e 's/^Version:[[:space:]]*//p' "$rel" | head -n1 | tr -d '[:space:]')"
  fi
  if [ -z "$ver" ] && [ -x "${pkg}/bin/somnus" ]; then
    ver="$("${pkg}/bin/somnus" version 2>/dev/null | head -n1 | tr -d '[:space:]' || true)"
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

# has_all_programs REL: complete, and of 2.3.2 or later.
has_all_programs() {
  local rel_dir name
  rel_dir="$1"
  for name in somnus prometheus promtool somnus-probe somnus-snmp snmp_exporter; do
    [ -x "${rel_dir}/bin/${name}" ] || return 1
  done
  pkg_has_asset "$rel_dir" "standalone/snmp-upstream.yml" >/dev/null
}

# older_release prints where something of 2.3.1 or earlier is on this server.
# Those releases have other names (monitor-v2, bin/monitor, monitor.db), which
# 2.3.2 changes and this one does not know. Where 2.3.2 kept a data disk
# mounted under the old name, /var/lib/somnus points to it.
older_release() {
  local data cur old
  data="$(p "$DATA_DIR")"
  cur="$(p "$PREFIX")/current"
  old="$(p /var/lib/monitor-v2)"
  if [ -f "$(p "$UNIT_DIR")/monitor-v2.service" ]; then
    printf '%s\n' "$(p "$UNIT_DIR")/monitor-v2.service"
  elif [ -L "$(p /opt/monitor-v2)/current" ]; then
    printf '%s\n' "$(p /opt/monitor-v2)"
  elif [ -f "$(p /etc/monitor-v2)/config.json" ]; then
    printf '%s\n' "$(p /etc/monitor-v2)"
  elif [ -e "${old}/monitor.db" ] || { [ -e "${old}/somnus.db" ] && [ ! "$old" -ef "$data" ]; }; then
    printf '%s\n' "$old"
  elif [ -e "${data}/monitor.db" ]; then
    printf '%s\n' "${data}/monitor.db"
  elif [ -x "${cur}/bin/monitor" ] && [ ! -x "${cur}/bin/somnus" ]; then
    readlink -f "$cur"
  else
    return 1
  fi
}

# refuse_older stops at a server of 2.3.1 or earlier, before anything is
# written or stopped.
refuse_older() {
  local found
  found="$(older_release)" || return 0
  log "这台服务器上有 2.3.1 或更早版本：${found}"
  log "先用 2.3.2 的安装包升级，再升级到这个版本。不要旧数据、想全新安装，就先卸载旧版本，再把 /etc/monitor-v2 和 /var/lib/monitor-v2 改个名。"
  die "Somnus 2.3.1 or earlier is on this server (${found}): upgrade to 2.3.2 first, then to this release. To start anew instead, uninstall it and rename /etc/monitor-v2 and /var/lib/monitor-v2. Nothing was changed"
}

# One EnvironmentFile= is one path, even when it contains spaces. Expand
# only known unit specifiers, then glob without shell evaluation or splitting.
check_environment_file() {
  local service="$1" where="$2" path="$3" optional=0 prefix="" files file IFS=''
  local hint="${where}: 无法核对 EnvironmentFile，请直接写可读的绝对路径或通配符，外层不加引号，可选文件前加 -。Use an absolute path or glob without wrapping quotes; service left running"
  if [[ "$path" == -* ]]; then
    optional=1
    path="${path#-}"
  fi
  # Unlike Environment=, systemd treats quotes here as part of the name.
  while [[ "$path" == *%* ]]; do
    prefix+="${path%%\%*}"
    path="${path#*%}"
    case "$path" in
      %*) prefix+="%" ;;
      n*) prefix+="$service" ;;
      N*|p*) prefix+="${service%.service}" ;;
      E*) prefix+="/etc" ;;
      t*) prefix+="/run" ;;
      *) die "$hint" ;;
    esac
    path="${path:1}"
  done
  path="${prefix}${path}"
  case "$path/" in
    */../*|*\\*) die "$hint" ;;
  esac
  [[ "$path" == /* ]] || die "$hint"
  # Keep ROOT literal. Empty IFS allows only filename expansion.
  # shellcheck disable=SC2206
  files=( "${ROOT%/}"$path )
  if (( optional == 0 && ${#files[@]} == 0 )); then die "$hint"; fi
  for file in "${files[@]}"; do
    if [[ ! -e "$file" && "$optional" == 1 ]]; then continue; fi
    [[ -f "$file" && -r "$file" ]] || die "$hint"
    awk -F= -v key="$old_key" '
      NF > 1 && $1 ~ ("^[[:space:]]*" key "[[:space:]]*$") {
        gsub(/[[:space:]]/, "", $1)
        print FILENAME ":" FNR ": " $1
      }' "$file" || die "$hint"
  done
}

# With --root or --no-systemd, follow systemd's unit_file_find_dropin_paths
# for the installed (non-template) service names. Within each search path
# try the exact name then successively shorter dash prefixes. Type-wide
# directories come last, even when the type-wide file lives in /etc.
offline_dropins() {
  local service="$1" base stem dir file
  local -a dirs=() roots=(
    /etc/systemd/system.control /run/systemd/system.control /run/systemd/transient
    /run/systemd/generator.early "$UNIT_DIR" /etc/systemd/system.attached
    /run/systemd/system /run/systemd/system.attached /run/systemd/generator
    /usr/local/lib/systemd/system /usr/lib/systemd/system /lib/systemd/system
    /run/systemd/generator.late
  )
  for base in "${roots[@]}"; do
    dirs+=("$base/$service.d")
    stem="${service%.service}"
    while [[ "$stem" == *-* ]]; do
      stem="${stem%-*}"
      dirs+=("$base/$stem-.service.d")
    done
  done
  for base in "${roots[@]}"; do dirs+=("$base/service.d"); done
  for dir in "${dirs[@]}"; do
    dir="${ROOT%/}$dir"
    [[ -e "$dir" || -L "$dir" ]] || continue
    [[ -d "$dir" && -r "$dir" && -x "$dir" ]] || die "cannot inspect drop-in directory $dir"
    [[ -z "$ROOT" || "$(realpath -e -- "$dir")" == "${stage_root%/}"/* ]] || die "drop-in directory outside staging root: $dir"
    for file in "$dir"/*.conf; do
      [[ "$file" != *[[:cntrl:]]* ]] || die "unsupported drop-in filename in $dir"
      printf '%s\t%s\n' "${file##*/}" "$file"
    done
  done
}

# On a live host use the manager's list, including aliases and custom
# search paths. Don't trust a stale list: start_services reloads the units.
service_dropins() {
  local service="$1" properties line loaded=0 current=0 listed=0
  local -a files=()
  if [[ -n "$ROOT" || "$USE_SYSTEMD" == 0 ]]; then
    # Keep the first occurrence of each basename, then apply in byte order.
    offline_dropins "$service" | LC_ALL=C sort -s -u -t $'\t' -k1,1 | cut -f2-
    return
  fi
  properties="$(systemctl show --all -p LoadState -p NeedDaemonReload -p DropInPaths -- "$service")" || return 1
  while IFS= read -r line; do
    case "$line" in
      LoadState=loaded) loaded=1 ;;
      NeedDaemonReload=no) current=1 ;;
      DropInPaths=*) read -r -a files <<< "${line#*=}"; listed=1 ;;
      *) return 1 ;;
    esac
  done <<< "$properties"
  (( loaded && current && listed )) || return 1
  # systemctl quotes complex names. Never evaluate its output as shell code.
  for line in "${files[@]}"; do
    [[ "$line" == /*.conf ]] || return 1
    printf '%s\n' "$line"
  done
}

# Drop-ins are read in filename order. Empty assignments reset the list
# for this unit, including entries from earlier drop-ins.
old_unit_settings() {
  local service="$1" list f line section number value i directive
  local -a sources=() paths=() settings=() passed=()
  local word="^(\"([^\"\\\\]|\\\\.)*\"|'[^']*'|[^[:space:]]+)[[:space:]]*"
  list="$(service_dropins "$service")" || die "无法核对 $service 的附加配置，请检查文件名和读取权限。Cannot verify drop-ins for $service; check file names and permissions, run systemctl daemon-reload if stale, then retry; service left running"
  [ -n "$list" ] || return 0
  while IFS= read -r f; do
    [[ -L "$f" && "$f" -ef /dev/null ]] && continue
    [[ -f "$f" && -r "$f" ]] || die "cannot read drop-in $f; service left running"
    [[ -z "$ROOT" || "$(realpath -e -- "$f")" == "${stage_root%/}"/* ]] || die "drop-in outside staging root: $f"
    number=0
    section=""
    while IFS= read -r line || [ -n "$line" ]; do
      ((number+=1))
      if [[ "$line" =~ ^[[:space:]]*\[([^]]+)\] ]]; then
        section="${BASH_REMATCH[1]}"
        continue
      fi
      [[ "$section" == Service && "$line" =~ ^[[:space:]]*(EnvironmentFile|Environment|PassEnvironment)[[:space:]]*=[[:space:]]*(.*)$ ]] || continue
      directive="${BASH_REMATCH[1]}"
      value="${BASH_REMATCH[2]}"
      value="${value%"${value##*[![:space:]]}"}"
      if [ "$directive" = EnvironmentFile ]; then
        if [ -z "$value" ]; then
          paths=()
          sources=()
        else
          paths+=("$value")
          sources+=("$f:$number")
        fi
      else
        if [ -z "$value" ]; then
          if [ "$directive" = Environment ]; then settings=(); else passed=(); fi
        fi
        [[ "$value" != *\\ ]] || die "$f:$number: write $directive on one line before upgrading; service left running"
        while [[ "$value" =~ $word ]]; do
          line="${BASH_REMATCH[1]}"
          value="${value:${#BASH_REMATCH[0]}}"
          if [[ "$line" =~ ^[\"\']?($old_key)= ]]; then
            settings+=("$f:$number: ${BASH_REMATCH[1]}")
          elif [[ "$directive" == PassEnvironment && "$line" =~ ^[\"\']?($old_key)[\"\']?$ ]]; then
            passed+=("$f:$number: ${BASH_REMATCH[1]}")
          fi
        done
      fi
    done < "$f" || die "cannot read $f; service left running"
  done <<< "$list"
  if (( ${#settings[@]} + ${#passed[@]} )); then printf '%s\n' "${settings[@]}" "${passed[@]}"; fi
  for i in "${!paths[@]}"; do
    check_environment_file "$service" "${sources[i]}" "${paths[i]}" || return 1
  done
}

# refuse_old_settings stops before an upgrade when the operator's own settings
# of the services still have a name from before 2.3.2, which that release read
# and this one does not.
refuse_old_settings() {
  local LC_ALL=C service found stage_root=""
  local old_key='MONITOR_(LISTEN|DATA_DIR|PING_LISTEN|PROBE|PROMETHEUS|SOMNUS_SNMP|SNMP_EXPORTER|SNMP_AUTH_FILE|V1_SNMP_COMMUNITY)'
  if [[ -n "$ROOT" ]]; then stage_root="$(realpath -e -- "$ROOT")" || die "cannot resolve staging root"; fi
  found="$(
    # Apply the same glob rules to drop-ins and environment files.
    unset GLOBIGNORE
    set +f
    shopt -u dotglob globstar extglob nocaseglob failglob
    shopt -s nullglob
    grep -HnoE -e "\\b${old_key}\\b" -e '"monitor_(enabled|file|refresh_interval|custom_target_dir|player_target_dir|infra_target_dir)"' "$(config_path)" |
      sed -E 's/^([^:]*:[0-9]+:)/\1 /' || [ "$?" -eq 1 ] || exit 1
    for service in "$UNIT_NAME" somnus-{probe,prometheus,snmp-exporter,snmp}.service; do
      old_unit_settings "$service" || exit 1
    done
  )" || die "cannot verify service settings; service left running"
  [ -n "$found" ] || return 0
  log "这些设置还是 2.3.1 的旧名字，这个版本不认："
  printf '%s\n' "$found" | sed 's/^/[somnus]   /' >&2
  log "把 MONITOR_ 开头改成 SOMNUS_（MONITOR_V1_SNMP_COMMUNITY 改成 SOMNUS_SNMP_COMMUNITY，MONITOR_SOMNUS_SNMP 改成 SOMNUS_SNMP），monitor_ 开头改成 ping_，再升级。"
  die "settings with names from before 2.3.2 (listed above): change MONITOR_ to SOMNUS_ (MONITOR_V1_SNMP_COMMUNITY to SOMNUS_SNMP_COMMUNITY, MONITOR_SOMNUS_SNMP to SOMNUS_SNMP) and monitor_ to ping_, then upgrade again; service left running"
}

# write_units REL installs the service units of a release.
write_units() {
  local rel_dir unit_dir name history
  rel_dir="$1"
  unit_dir="$(p "$UNIT_DIR")"
  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: render systemd units into ${unit_dir}"
    return 0
  fi
  mkdir -p "$unit_dir"
  render_template "$(pkg_asset "$rel_dir" "systemd/somnus.service")" "${unit_dir}/${UNIT_NAME}"
  chmod 0644 "${unit_dir}/${UNIT_NAME}"
  # The unit may write there and does not start without it.
  history="$(p "$DATA_DIR")/${HISTORY_DIR}"
  if [ ! -d "$history" ]; then
    mkdir -p -- "$history"
    if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
      chown "${SERVICE_USER}:${SERVICE_USER}" "$history"
    fi
  fi
  for name in probe prometheus snmp-exporter snmp; do
    render_template "$(pkg_asset "$rel_dir" "systemd/$(unit "$name")")" "${unit_dir}/$(unit "$name")"
    chmod 0644 "${unit_dir}/$(unit "$name")"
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
  systemctl_do stop "$UNIT_NAME" || true
  systemctl_do stop "$(unit prometheus)" "$(unit snmp-exporter)" "$(unit snmp)" "$(unit probe)" || true
}

# start_stack starts what Somnus reads from and waits until it answers.
start_stack() {
  systemctl_do enable --now "$(unit probe)" "$(unit snmp-exporter)" "$(unit snmp)" "$(unit prometheus)" || return 1
  wait_http_url "http://${PROBE_LISTEN}/-/healthy" 30
  wait_http_url "http://${SNMP_LISTEN}/-/healthy" 30
  wait_http_url "http://${SOMNUS_SNMP_LISTEN}/-/healthy" 30
  wait_http_url "http://${PROM_LISTEN}/-/ready" 45
}

start_services() {
  systemctl_do daemon-reload
  start_stack || return 1
  systemctl_do enable --now "$UNIT_NAME"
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
    val="$(unit_listen_addr "${unit_dir}/$(unit prometheus)" || true)"
    if [ -n "$val" ]; then
      PROM_LISTEN="$val"
    fi
  fi

  if [ "$PROBE_LISTEN_SET" = "0" ]; then
    val="$(unit_listen_addr "${unit_dir}/$(unit probe)" || true)"
    if [ -n "$val" ]; then
      PROBE_LISTEN="$val"
    fi
  fi

  if [ "$SNMP_LISTEN_SET" = "0" ]; then
    val="$(unit_listen_addr "${unit_dir}/$(unit snmp-exporter)" || true)"
    if [ -n "$val" ]; then
      SNMP_LISTEN="$val"
    fi
  fi

  if [ "$SOMNUS_SNMP_LISTEN_SET" = "0" ]; then
    val="$(unit_listen_addr "${unit_dir}/$(unit snmp)" || true)"
    if [ -n "$val" ]; then
      SOMNUS_SNMP_LISTEN="$val"
    fi
  fi

  if [ "$PING_LISTEN_SET" = "0" ]; then
    val="$(sed -n 's/^Environment=SOMNUS_PING_LISTEN=//p' "${unit_dir}/${UNIT_NAME}" 2>/dev/null | head -n1 || true)"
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
  [ -x "$bin" ] || die "somnus binary missing or not executable: $bin"
  args=(schema-check -config "$cfg")
  if [ "$allow_missing" = "1" ]; then
    args+=(-allow-missing)
  fi
  out="$(run_somnus "$bin" "$data_override" "${args[@]}" 2>&1)" || {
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
  kill_point "$1"
}

# kill_point NAME is the fault injection of the interruption tests: the
# operation dies exactly as a power loss or kill -9 at this point leaves it.
kill_point() {
  if [ "${SOMNUS_DEPLOY_KILL_AT:-}" = "$1" ]; then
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
  local op prev phase rel script
  op="$1"
  [ -f "$(journal_file)" ] || return 0
  prev="$(journal_get op || true)"
  phase="$(journal_get phase || true)"
  if [ "$op" = "rollback" ] || { [ "$op" = "install" ] && [ "$prev" = "install" ]; }; then
    log "resuming after interrupted ${prev} (phase=${phase})"
    return 0
  fi
  log "an earlier ${prev} was interrupted at phase=${phase}:"
  sed 's/^/[somnus]   /' "$(journal_file)" >&2
  # With the script of the release that was cut off: it knows what it did.
  rel="$(journal_get new || true)"
  [ -n "$rel" ] || rel="$(journal_get from || true)"
  script="$(p "$PREFIX")/releases/${rel:-none}/deploy/rollback.sh"
  [ -f "$script" ] || script="${LIB_DIR}/rollback.sh"
  die "recover first: sudo ${script} --level program --to <old release>, or the same with --level data --backup <backup> --with-program --to <old release> (both clear the journal on success)"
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
  out="$(env SOMNUS_DATA_DIR="$(state_dir)/.probe-absent-$$" "${rel}/bin/somnus" schema-check -allow-missing 2>/dev/null || true)"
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
    out="$(run_somnus "$bin" "$data_override" schema-check -config "$cfg" 2>/dev/null || true)"
    v="$(json_int_from_text "$out" "schema_version" || true)"
    if [ -n "$v" ]; then
      printf '%s\n' "$v"
      return 0
    fi
  done
  if [ -n "$data_override" ]; then
    dbfile="${data_override}"
  else
    dbfile="$(p "$DATA_DIR")"
  fi
  sqlite_header_user_version "${dbfile}/somnus.db"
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
  for f in config.json ping.json infra.json prometheus/prometheus.yml prometheus/somnus.rules.yml \
    snmp/upstream.yml snmp/modules.yml; do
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
