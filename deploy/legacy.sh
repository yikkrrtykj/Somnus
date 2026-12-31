#!/usr/bin/env bash
# The names of releases up to 2.3.1, and the way from them to the ones of now
# and back. Sourced by lib.sh; nothing else in the installer knows them.
# shellcheck disable=SC2034 # read by the sourcing scripts
#
#   up to 2.3.1                      since 2.3.2
#   monitor-v2[-probe ...].service   somnus[-probe ...].service
#   /opt, /etc, /var/lib/monitor-v2  /opt, /etc, /var/lib/somnus
#   account monitor-v2               account _somnus (somnus may be a person's)
#   bin/monitor                      bin/somnus
#   prometheus/monitor-v2.rules.yml  prometheus/somnus.rules.yml
#   targets/*/v2-<job>-*.json        targets/*/somnus-<job>-*.json
#   monitor.db (-wal, -shm)          somnus.db
#   /etc: monitor.json               /etc: ping.json
#   config.json: monitor_*           config.json: ping_*
#   environment: MONITOR_*           environment: SOMNUS_*
#
# An installation has one set of names, LAYOUT. An upgrade over the old set
# renames it after the services have stopped, a rollback to a release of that
# time renames it back. Folders are renamed, not copied: it takes no room and
# no time, and owners and modes stay.

NEW=somnus
OLD=monitor-v2
OLD_TARGET_PREFIX=v2-
OLD_DB=monitor.db
NEW_DB=somnus.db
OLD_PING_FILE=monitor.json
NEW_PING_FILE=ping.json
# Variables of the program an installer or a service sets.
OLD_DATA_ENV=MONITOR_DATA_DIR
OLD_LISTEN_ENV=MONITOR_LISTEN
OLD_PING_ENV=MONITOR_PING_LISTEN
# Files of a configuration only older releases read; a rollback brings them back.
OLD_ETC_FILES=("$OLD_PING_FILE" v2-scrape.env blackbox/config.yml)
# Every service there was, after the name of the main one.
UNIT_SUFFIXES=("" -prometheus -snmp-exporter -snmp -probe -blackbox)

layout_account() {
  case "$1" in "$OLD") printf '%s\n' "$OLD" ;; *) printf '_somnus\n' ;; esac
}

# use_layout NAME sets every path and name the operator did not choose.
use_layout() {
  LAYOUT="$1"
  [ -n "$PREFIX_SET" ] || PREFIX="/opt/$1"
  [ -n "$ETC_SET" ] || ETC_DIR="/etc/$1"
  [ -n "$DATA_SET" ] || DATA_DIR="/var/lib/$1"
  [ -n "$UNIT_SET" ] || UNIT_NAME="$1.service"
  [ -n "$USER_SET" ] || SERVICE_USER="$(layout_account "$1")"
}

# release_layout REL: the names a release is installed under.
release_layout() {
  if pkg_has_asset "$1" "systemd/${OLD}.service" >/dev/null; then
    printf '%s\n' "$OLD"
  else
    printf '%s\n' "$NEW"
  fi
}

# db_name is the file of the database under the names in use.
db_name() {
  if [ "$LAYOUT" = "$OLD" ]; then printf '%s\n' "$OLD_DB"; else printf '%s\n' "$NEW_DB"; fi
}

# release_bin REL is its main program.
release_bin() {
  if [ ! -x "$1/bin/somnus" ] && [ -x "$1/bin/monitor" ]; then
    printf '%s/bin/monitor\n' "$1"
  else
    printf '%s/bin/somnus\n' "$1"
  fi
}

same_place() {
  [ -e "$1" ] && [ -e "$2" ] && [ "$(readlink -f "$1")" = "$(readlink -f "$2")" ]
}

# has_layout NAME: something of an installation is here under that name.
has_layout() {
  local data
  data="$(p "/var/lib/$1")"
  [ -f "$(p "$UNIT_DIR")/$1.service" ] ||
    { [ -z "$ETC_SET" ] && [ -f "$(p "/etc/$1")/config.json" ]; } ||
    { [ -z "$PREFIX_SET" ] && [ -L "$(p "/opt/$1")/current" ]; } ||
    { [ -z "$DATA_SET" ] && { [ -f "${data}/${NEW_DB}" ] || [ -f "${data}/${OLD_DB}" ]; } &&
      { [ "$1" = "$NEW" ] || ! same_place "$data" "$(p "/var/lib/${NEW}")"; }; }
}

# detect_layout finds the names this server uses. MOVING is set when a rename
# was cut off: the names it was on the way to.
detect_layout() {
  local name
  for name in "$OLD" "$NEW"; do
    use_layout "$name"
    MOVING="$(journal_get phase | sed -n 's/^moving://p' || true)"
    [ -z "$MOVING" ] || return 0
  done
  has_layout "$OLD" || return 0
  if has_layout "$NEW"; then
    log "这台服务器上有两套：${OLD} 和 ${NEW}。先确认用的是哪一套，把另一套的 /etc、/var/lib 目录改个名，再运行一次。"
    die "both ${OLD} and ${NEW} are installed here; rename /etc and /var/lib of the one not in use and run this again; nothing changed"
  fi
  use_layout "$OLD"
}

# finish_move completes a rename that was cut off; the operation that called
# it goes on from there.
finish_move() {
  [ -n "$MOVING" ] || return 0
  log "finishing the rename that was interrupted"
  move_layout "$MOVING" || die "cannot finish the rename to ${MOVING}; see the message above"
  MOVING=""
}

# check_move TO refuses before anything is stopped.
check_move() {
  local base dir left db ping
  [ "$LAYOUT" != "$1" ] || return 0
  db="$NEW_DB" ping="$NEW_PING_FILE"
  [ "$1" = "$NEW" ] || { db="$OLD_DB" ping="$OLD_PING_FILE"; }
  for dir in "$(p "$DATA_DIR")/${db}" "$(p "$ETC_DIR")/${ping}"; do
    [ ! -e "$dir" ] || {
      log "已经有 ${dir}，新版要用这个文件名。先把它改个名再运行一次。"
      die "${dir} is in the way: rename it and run this again; service left running"
    }
  done
  for base in "/opt:$PREFIX_SET" "/etc:$ETC_SET" "/var/lib:$DATA_SET"; do
    [ -z "${base#*:}" ] || continue
    dir="$(p "${base%%:*}/$1")"
    if [ ! -e "$dir" ] || same_place "$dir" "$(p "${base%%:*}/${LAYOUT}")"; then continue; fi
    left="$(find "$dir" -mindepth 1 ! -name .deploy.lock -print -quit 2>/dev/null || true)"
    if [ ! -d "$dir" ] || [ -n "$left" ]; then
      log "${dir} 已经有内容，新版要用这个目录。先把它改个名再运行一次。"
      die "${dir} is in the way: rename it and run this again; service left running"
    fi
  done
}

# renamed_text FROM TO <in >out: paths, services, account, main program,
# environment variables and settings, as a configuration or a drop-in names
# them.
renamed_text() {
  local from to paths main_from main_to names
  from="$1"
  to="$2"
  # The variables and settings that have the same name after the first word.
  names=(
    -e 's#\bMONITOR_V1_SNMP_COMMUNITY\b#SOMNUS_SNMP_COMMUNITY#g'
    -e 's#\bMONITOR_SOMNUS_SNMP\b#SOMNUS_SNMP#g'
    -e 's#\bMONITOR_(LISTEN|DATA_DIR|PING_LISTEN|PROBE|PROMETHEUS|SNMP_EXPORTER|SNMP_AUTH_FILE)\b#SOMNUS_\1#g'
    -e 's#"monitor_(enabled|file|refresh_interval|custom_target_dir|player_target_dir|infra_target_dir)"#"ping_\1"#g'
  )
  main_from=monitor main_to=somnus
  if [ "$from" != "$OLD" ]; then
    main_from=somnus main_to=monitor
    names=(
      -e 's#\bSOMNUS_SNMP_COMMUNITY\b#MONITOR_V1_SNMP_COMMUNITY#g'
      -e 's#\bSOMNUS_SNMP\b#MONITOR_SOMNUS_SNMP#g'
      -e 's#\bSOMNUS_(LISTEN|DATA_DIR|PING_LISTEN|PROBE|PROMETHEUS|SNMP_EXPORTER|SNMP_AUTH_FILE)\b#MONITOR_\1#g'
      -e 's#"ping_(enabled|file|refresh_interval|custom_target_dir|player_target_dir|infra_target_dir)"#"monitor_\1"#g'
    )
  fi
  paths=""
  [ -n "$PREFIX_SET" ] || paths="${paths}|/opt"
  [ -n "$ETC_SET" ] || paths="${paths}|/etc"
  [ -n "$DATA_SET" ] || paths="${paths}|/var/lib"
  sed -E \
    ${paths:+-e "s#(${paths#|})/${from}([^A-Za-z0-9._-]|\$)#\\1/${to}\\2#g"} \
    -e "s#(/(current|previous|releases/[^/[:space:]]+)/bin)/${main_from}([^A-Za-z0-9._-]|\$)#\\1/${main_to}\\3#g" \
    -e "s#(^|[^A-Za-z0-9._/-])${from}((-[a-z-]+)?\.service)#\\1${to}\\2#g" \
    -e "s#^((User|Group)=)$(layout_account "$from")\$#\\1$(layout_account "$to")#" \
    "${names[@]}"
}

rename_text() {
  local file tmp
  file="$1"
  tmp="${file}.rename.$$"
  [ -f "$file" ] || return 0
  cp -p -- "$file" "$tmp" && renamed_text "$2" "$3" <"$file" >"$tmp" && mv -f -- "$tmp" "$file"
}

# move_files renames the database, with what SQLite keeps beside it, and the
# list of ping targets the configuration names.
move_files() {
  local db_from db_to ping_from ping_to dir ext escaped tmp
  db_from="$OLD_DB" db_to="$NEW_DB" ping_from="$OLD_PING_FILE" ping_to="$NEW_PING_FILE"
  [ "$1" = "$NEW" ] || { db_from="$NEW_DB" db_to="$OLD_DB" ping_from="$NEW_PING_FILE" ping_to="$OLD_PING_FILE"; }
  dir="$(p "$DATA_DIR")"
  for ext in -wal -shm -journal ""; do
    [ ! -e "${dir}/${db_from}${ext}" ] || mv -T -- "${dir}/${db_from}${ext}" "${dir}/${db_to}${ext}" || return 1
  done
  kill_point moved_db
  dir="$(p "$ETC_DIR")"
  [ ! -e "${dir}/${ping_from}" ] || mv -T -- "${dir}/${ping_from}" "${dir}/${ping_to}" || return 1
  [ -f "${dir}/config.json" ] || return 0
  escaped="$(printf '%s' "$dir" | sed 's/[][\.*^$#]/\\&/g')"
  tmp="${dir}/config.json.rename.$$"
  cp -p -- "${dir}/config.json" "$tmp" &&
    sed "s#\"${escaped}/${ping_from}\"#\"${dir}/${ping_to}\"#g" <"${dir}/config.json" >"$tmp" &&
    mv -f -- "$tmp" "${dir}/config.json"
}

move_folder() {
  local from to
  from="$(p "$1")"
  to="$(p "$2")"
  if [ -L "$from" ] && same_place "$from" "$to"; then
    # Back to the disk mounted under this name.
    rm -f -- "$from"
    return
  fi
  { [ -e "$from" ] || [ -L "$from" ]; } && ! same_place "$from" "$to" || return 0
  if [ -d "$to" ]; then
    # Only the lock an older script put there (check_move).
    rm -f -- "${to}/.deploy.lock"
    rmdir -- "$to" || return 1
  fi
  if mountpoint -q -- "$from" 2>/dev/null; then
    # A disk of its own cannot be renamed while it is mounted.
    log "${from} is a mounted disk: it keeps its name, ${to} points to it"
    ln -s -- "$from" "$to"
  else
    mv -T -- "$from" "$to"
  fi
}

# move_account renames the account and its group; the number stays, and so
# does everything they own.
move_account() {
  local from to
  [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && [ -z "$USER_SET" ] || return 0
  from="$(layout_account "$1")"
  to="$(layout_account "$2")"
  if id -u "$from" >/dev/null 2>&1; then
    # Left behind by an installation that was removed.
    ! id -u "$to" >/dev/null 2>&1 || userdel "$to" >/dev/null || return 1
    usermod -l "$to" "$from" || return 1
  fi
  if getent group "$from" >/dev/null; then
    ! getent group "$to" >/dev/null || groupdel "$to" || return 1
    groupmod -n "$to" "$from" || return 1
  fi
}

# move_units stops the services of a name for good. Their settings of the
# operator (drop-ins) go along.
move_units() {
  local from to dir s f
  from="$1"
  to="$2"
  dir="$(p "$UNIT_DIR")"
  for s in "${UNIT_SUFFIXES[@]}"; do
    f="${from}${s}.service"
    if [ -n "$s" ] || [ -z "$UNIT_SET" ]; then
      if [ -f "${dir}/${f}" ]; then
        systemctl_do disable --now "$f" || true
        rm -f -- "${dir:?}/${f}"
        systemctl_do reset-failed "$f" >/dev/null 2>&1 || true
      fi
      if [ -d "${dir}/${f}.d" ]; then
        mkdir -p -- "${dir}/${to}${s}.service.d" || return 1
        cp -a -- "${dir}/${f}.d/." "${dir}/${to}${s}.service.d/" || return 1
        kill_point settings_copied
        for f in "${dir}/${to}${s}.service.d"/*; do
          rename_text "$f" "$from" "$to" || return 1
        done
        kill_point settings_renamed
        # Last: while it is there, one that was cut off does all of it again.
        rm -rf -- "${dir:?}/${from}${s}.service.d"
        kill_point settings_moved
        record "settings in ${from}${s}.service.d moved to ${to}${s}.service.d"
      fi
    fi
  done
}

# move_layout TO renames the stopped installation. Each step can be run again,
# so one that was cut off is finished by the next call.
move_layout() {
  local to from f prefix_from prefix_to
  to="$1"
  [ "$DRY_RUN" = "0" ] || return 0
  if [ "$to" = "$NEW" ]; then
    from="$OLD" prefix_from="$OLD_TARGET_PREFIX" prefix_to="${NEW}-"
  else
    from="$NEW" prefix_from="${NEW}-" prefix_to="$OLD_TARGET_PREFIX"
  fi
  journal_phase "moving:${to}"
  move_units "$from" "$to" || return 1
  move_account "$from" "$to" || return 1
  [ -n "$PREFIX_SET" ] || move_folder "/opt/${from}" "/opt/${to}" || return 1
  kill_point moved_prefix
  [ -n "$ETC_SET" ] || move_folder "/etc/${from}" "/etc/${to}" || return 1
  kill_point moved_etc
  [ -n "$DATA_SET" ] || move_folder "/var/lib/${from}" "/var/lib/${to}" || return 1
  use_layout "$to"
  for f in "$(p "$ETC_DIR")"/*.json; do
    rename_text "$f" "$from" "$to" || return 1
  done
  move_files "$to" || return 1
  f="$(p "$ETC_DIR")/prometheus"
  if [ -f "${f}/${from}.rules.yml" ]; then
    mv -f -- "${f}/${from}.rules.yml" "${f}/${to}.rules.yml" || return 1
  fi
  # Prometheus reads some of these folders whole: a list must not be there
  # under both names.
  for f in "$(p "$DATA_DIR")/targets"/*/"${prefix_from}"*.json; do
    [ -f "$f" ] || continue
    mv -f -- "$f" "$(dirname "$f")/${prefix_to}$(basename "$f" | sed "s/^${prefix_from}//")" || return 1
  done
  journal_phase moved
  record "renamed ${from} to ${to}: services, folders and account"
}

# moved_path PATH: where a path written down under the other names is now.
moved_path() {
  local base other
  if [ ! -e "$1" ]; then
    other="$OLD"
    [ "$LAYOUT" = "$NEW" ] || other="$NEW"
    for base in "$(p /opt)" "$(p /etc)" "$(p /var/lib)"; do
      case "$1" in
        "${base}/${other}"/*)
          if [ -e "${base}/${LAYOUT}/${1#"${base}/${other}/"}" ]; then
            printf '%s\n' "${base}/${LAYOUT}/${1#"${base}/${other}/"}"
            return 0
          fi
          ;;
      esac
    done
  fi
  printf '%s\n' "$1"
}

# print_new_names tells what is called differently from now on, and which
# files outside the installation still say the old name.
print_new_names() {
  local found
  printf '\n[somnus] 名字统一成 somnus 了 / Renamed from %s:\n' "$OLD"
  printf '    服务 / services   systemctl status %s，journalctl -u %s\n' "$NEW" "$NEW"
  printf '    程序 / program    %s/current\n' "$(p "$PREFIX")"
  printf '    配置 / settings   %s\n' "$(p "$ETC_DIR")"
  printf '    数据 / data       %s，数据库 / database %s\n' "$(p "$DATA_DIR")" "$NEW_DB"
  printf '    退回 / rollback   %s/current/deploy/rollback.sh，会自动改回旧名字 / renames back by itself\n' "$(p "$PREFIX")"
  found="$(grep -rlsF -- "$OLD" "$(p /etc/crontab)" "$(p /etc)"/cron.* "$(p /etc)"/sudoers.d "$(p /etc)"/logrotate.d "$(p /etc)"/ufw/applications.d "$(p /etc)"/profile.d "$(p "$UNIT_DIR")" 2>/dev/null || true)"
  if [ -n "$found" ]; then
    printf '[somnus] 这些文件里还写着旧名字 %s，需要自己改 / Still naming %s, change by hand:\n' "$OLD" "$OLD"
    printf '%s\n' "$found" | sed 's/^/    /'
  fi
}
