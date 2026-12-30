#!/usr/bin/env bash
set -euo pipefail

# shellcheck source-path=SCRIPTDIR
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

copy_release_dir() {
  local rel_base new_ver rel_dir tmp_dir
  new_ver="$1"
  rel_base="$(p "$PREFIX")/releases"
  rel_dir="${rel_base}/${new_ver}"
  if [ -d "$rel_dir" ]; then
    if ! (cd "$rel_dir" && sha256sum --quiet --strict -c SHA256SUMS >/dev/null 2>&1) ||
       ! cmp -s "${rel_dir}/SHA256SUMS" "${PKG}/SHA256SUMS"; then
      die "release ${new_ver} already exists with different content"
    fi
    printf '%s\n' "$rel_dir"
    return 0
  fi
  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: stage upgrade release in ${rel_dir}"
    printf '%s\n' "$rel_dir"
    return 0
  fi
  mkdir -p "$rel_base"
  tmp_dir="${rel_base}/.${new_ver}.tmp.$$"
  rm -rf -- "$tmp_dir"
  mkdir -p "$tmp_dir"
  cp -a "${PKG}/." "${tmp_dir}/"
  chmod -R go-w "$tmp_dir"
  mv -T -- "$tmp_dir" "$rel_dir"
  printf '%s\n' "$rel_dir"
}

# stage_standalone_etc REL DIR renders the configuration the new release
# would install (rules, SNMP modules, Prometheus config) into DIR and checks
# it with the release's own tools, before anything is stopped.
stage_standalone_etc() {
  local rel_dir stage etc promtool_bin snmp_bin
  rel_dir="$1"
  stage="$2"
  etc="$(p "$ETC_DIR")"
  install -d -m 0700 "${stage}/prometheus" "${stage}/snmp"
  cp "$(pkg_asset "$rel_dir" "prometheus/monitor-v2.rules.yml")" "${stage}/prometheus/monitor-v2.rules.yml"
  # Rendered with the real paths (it is installed as is); checked with
  # --syntax-only because the referenced rule file is the staged copy.
  render_template "$(pkg_asset "$rel_dir" "standalone/prometheus.yml.tmpl")" "${stage}/prometheus/prometheus.yml"
  cp "$(pkg_asset "$rel_dir" "standalone/snmp-upstream.yml")" "${stage}/snmp/upstream.yml"
  cp "$(pkg_asset "$rel_dir" "standalone/snmp-modules.yml")" "${stage}/snmp/modules.yml"

  promtool_bin="${rel_dir}/bin/promtool"
  [ -x "$promtool_bin" ] || promtool_bin="$(command -v promtool || true)"
  if [ -z "$promtool_bin" ] || [ ! -x "$promtool_bin" ]; then
    die "promtool missing: cannot validate the new Prometheus configuration; service left running"
  fi
  "$promtool_bin" check rules "${stage}/prometheus/monitor-v2.rules.yml" >/dev/null || die "new rules fail promtool check; service left running"
  "$promtool_bin" check config --syntax-only "${stage}/prometheus/prometheus.yml" >/dev/null || die "new prometheus.yml fails promtool check; service left running"
  check_probe "$rel_dir"
  snmp_bin="${rel_dir}/bin/snmp_exporter"
  [ -f "${etc}/snmp/auth.yml" ] || die "SNMP auth missing: ${etc}/snmp/auth.yml; service left running"
  "$snmp_bin" --config.file="${stage}/snmp/upstream.yml" --config.file="${stage}/snmp/modules.yml" --config.file="${etc}/snmp/auth.yml" --dry-run >/dev/null 2>&1 || \
    die "SNMP configuration rejected by the new exporter; service left running"
}

# apply_standalone_etc DIR installs the staged files (the old ones are in the
# etc snapshot). snmp/auth.yml stays as it is, and so does the Blackbox
# configuration of a release before 2.2.9: a rollback reads it again.
apply_standalone_etc() {
  local stage etc f
  stage="$1"
  etc="$(p "$ETC_DIR")"
  # 2.0.0-rc.1 wrote monitor.json as {"workspaces": []}, which the monitor
  # file parser rejects (it maps Workspace IDs); repair only that exact
  # default, never an operator-edited file.
  if [ "$(cat "${etc}/monitor.json" 2>/dev/null || true)" = '{"workspaces": []}' ]; then
    printf '{"workspaces": {}}\n' >"${etc}/monitor.json.new.$$"
    chmod 0640 "${etc}/monitor.json.new.$$"
    mv -f -- "${etc}/monitor.json.new.$$" "${etc}/monitor.json"
  fi
  for f in prometheus/monitor-v2.rules.yml prometheus/prometheus.yml snmp/modules.yml snmp/upstream.yml; do
    [ -f "${stage}/${f}" ] || continue
    cp "${stage}/${f}" "${etc}/${f}.new.$$"
    chmod 0644 "${etc}/${f}.new.$$"
    mv -f -- "${etc}/${f}.new.$$" "${etc}/${f}"
  done
  if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
    chown -R "root:${SERVICE_USER}" "${etc}/prometheus" "${etc}/snmp/modules.yml" "${etc}/monitor.json"
  fi
}

# clean_old OLD NEW removes what earlier upgrades left behind: a release and
# its download take about 500 MB each. Kept are the release in use and the
# one before it, their configuration, and the last KEEP_BACKUPS backups made
# by upgrades. Backups somebody else made are never touched. A folder of the
# history that neither of the two releases reads goes as well.
KEEP_BACKUPS=3
clean_old() {
  local old new dir ver base real list
  old="$1"
  new="$2"
  base="$(p "$PREFIX")/releases"
  [ -d "${base}/${old}" ] && [ -d "${base}/${new}" ] || return 0
  for dir in "$base"/* "$base"/.*.tmp.*; do
    ver="$(basename "$dir")"
    [ -d "$dir" ] && [ ! -L "$dir" ] || continue
    if [ "$ver" != "$old" ] && [ "$ver" != "$new" ]; then
      rm -rf -- "$dir"
      rm -rf -- "$(state_dir)/etc-${ver}"
      record "removed old release ${ver}"
    fi
  done
  for ver in prometheus prometheus-v3; do
    dir="$(p "$DATA_DIR")/${ver}"
    if [ -d "$dir" ] && [ ! -L "$dir" ] && [ -n "$(release_history_dir "${base}/${new}")" ] &&
      [ "$ver" != "$(release_history_dir "${base}/${old}")" ] && [ "$ver" != "$(release_history_dir "${base}/${new}")" ]; then
      rm -rf -- "$dir"
      record "removed old history ${ver}"
    fi
  done
  # The backups are named in the log of the upgrades that made them.
  list="$(sed -n 's/^.* upgrade-done version=.* backup=\(.*\)$/\1/p' "$(p "$DATA_DIR")/deploy.log" 2>/dev/null | head -n "-${KEEP_BACKUPS}")"
  real="$(readlink -f "$(p "$DATA_DIR")/backups")"
  while IFS= read -r dir; do
    [ -n "$dir" ] && [ -d "$dir" ] && [ ! -L "$dir" ] || continue
    [ "$(dirname "$(readlink -f "$dir")")" = "$real" ] || continue
    rm -rf -- "$dir"
    record "removed old upgrade backup $(basename "$dir")"
  done <<<"$list"
  clean_packages
}

# clean_packages keeps the unpacked folder this upgrade ran from and its
# download, and drops the older ones that the install command of the README
# made (one folder per download, named after its checksum).
clean_packages() {
  local dir here
  dir="$(p "$PACKAGES_DIR")"
  here="$(readlink -f "$PKG")"
  [ -d "$dir" ] || return 0
  case "$here" in "$(readlink -f "$dir")"/*) ;; *) return 0 ;; esac
  for dir in "$dir"/*; do
    [[ "$(basename "$dir")" =~ ^[0-9a-f]{12}$ ]] && [ -d "$dir" ] && [ ! -L "$dir" ] || continue
    case "$here" in "$(readlink -f "$dir")"/*) continue ;; esac
    rm -rf -- "$dir"
    record "removed old download $(basename "$dir")"
  done
}

# restore_old ... returns the previous program, configuration and units and
# starts them when the database is still within what the old program opens.
restore_old() {
  local mode old_rel old_ver old_max cur_link cfg db_now
  mode="$1"
  old_rel="$2"
  old_ver="$3"
  old_max="$4"
  cfg="$(config_path)"
  cur_link="$(p "$PREFIX")/current"
  stop_services "$mode"
  switch_link "releases/${old_ver}" "$cur_link"
  restore_etc "$old_ver"
  write_units "$old_rel" "$mode"
  db_now="$(db_schema_version "$cfg" "" "${PKG}/bin/monitor" || true)"
  if [ -z "$db_now" ] || [ "$db_now" -gt "$old_max" ]; then
    journal_phase "needs_data_rollback"
    log "ERROR: database schema ${db_now:-unknown} cannot be opened by ${old_ver} (max ${old_max}); services left stopped"
    return 1
  fi
  journal_phase "restoring_old"
  start_services "$mode" && wait_ready 90
}

main() {
  local etc cfg cur_link old_rel old_ver mode new_ver new_rel old_schema new_schema new_max old_max
  local backup_json backup_dir stage want_listen bin blocked old_history new_history

  parse_common "$@"
  if [ "${#REST[@]}" -gt 0 ]; then
    die "unexpected argument: ${REST[0]}"
  fi
  require_root
  verify_package
  acquire_deploy_lock
  check_journal upgrade

  etc="$(p "$ETC_DIR")"
  cfg="$(config_path)"
  cur_link="$(p "$PREFIX")/current"
  [ -f "$cfg" ] || die "missing configuration: ${cfg} (run install.sh first)"
  [ -e "$cur_link" ] || die "missing active release link: ${cur_link}"
  old_rel="$(readlink -f "$cur_link")"
  [ -d "$old_rel" ] || die "broken current release target: ${cur_link}"
  old_ver="$(basename "$old_rel")"

  new_ver="$(package_version "$PKG")"
  if [ "$old_ver" = "$new_ver" ]; then
    printf 'Somnus %s is already active; nothing to do\n' "$new_ver"
    return 0
  fi

  mode="$(installed_deploy_mode)"
  load_installed_listens
  # The installed address is kept unless --listen names another one.
  want_listen="$LISTEN"
  if [ -n "$want_listen" ]; then
    check_listen "$mode" "$want_listen"
    if [ "$want_listen" = "$(effective_listen)" ]; then
      want_listen=""
    elif [ "$(listen_port "$want_listen")" != "$(listen_port "$(effective_listen)")" ]; then
      require_free_port "$want_listen"
    fi
  fi
  LISTEN="$(effective_listen)"
  if [ -n "$DEPLOY_MODE" ] && [ "$DEPLOY_MODE" != "$mode" ]; then
    die "installed deploy mode is ${mode}, refusing upgrade with --mode ${DEPLOY_MODE}"
  fi
  if [ "$mode" = "standalone" ]; then
    has_standalone_binaries "$PKG" || die "standalone upgrade package missing exporters/prometheus: ${PKG}"
  fi

  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: pre-stop schema check, online backup-create + backup-verify, staged config validation"
    return 0
  fi

  # Everything below up to stop_services only reads or adds files: a failure
  # leaves the running service untouched.
  new_max="$(release_max_schema "$PKG")" || die "cannot determine the schema of ${PKG}; service left running"
  if ! old_schema="$(db_schema_version "$cfg" "" "${PKG}/bin/monitor" "${old_rel}/bin/monitor")"; then
    # A package unpacked as root, or a folder that lost its execute bit, keeps
    # the service account out: say which folder and how to open it.
    for bin in "${old_rel}/bin/monitor" "$(readlink -f "$PKG")/bin/monitor"; do
      if blocked="$(service_blocked_at "$bin")"; then
        die "the ${SERVICE_USER} account cannot open ${blocked}; run: chmod 755 ${blocked} and upgrade again; service left running"
      fi
    done
    die "cannot read the database schema read-only; service left running"
  fi
  [ "$old_schema" -le "$new_max" ] || die "database schema ${old_schema} is newer than ${new_ver} (${new_max}); service left running"
  old_max="$(release_max_schema "$old_rel" || true)"
  # A running release has migrated the database to the newest schema it knows.
  [ -n "$old_max" ] || old_max="$old_schema"
  registry_set "$old_ver" "$old_max"
  registry_set "$new_ver" "$new_max"

  old_history="" new_history=""
  if [ "$mode" = "standalone" ]; then
    old_history="$(release_history_dir "$old_rel")"
    new_history="$(release_history_dir "$PKG")"
    if [ "$old_history" = "$new_history" ] || [ ! -d "$(p "$DATA_DIR")/${old_history:-none}" ]; then
      old_history=""
    else
      check_history_space "$old_history"
    fi
  fi

  backup_json="$(monitor_cmd backup-create -config "$cfg")" || die "pre-stop online backup-create failed; service left running"
  backup_dir="$(json_str_from_text "$backup_json" "path" || true)"
  [ -n "$backup_dir" ] || die "backup-create did not return backup path: ${backup_json}"
  monitor_cmd backup-verify -config "$cfg" -dir "$backup_dir" >/dev/null || die "pre-stop backup-verify failed for ${backup_dir}; service left running"

  new_rel="$(copy_release_dir "$new_ver")"
  if [ "$mode" = "standalone" ]; then
    stage="$(mktemp -d)"
    register_temp_path "$stage"
    stage_standalone_etc "$new_rel" "$stage"
  fi
  snapshot_etc "$old_ver"

  journal_begin upgrade "old=${old_ver}" "new=${new_ver}" "backup=${backup_dir}" "old_schema=${old_schema}" "mode=${mode}"
  stop_services "$mode"
  journal_phase stopped
  if [ -n "$old_history" ]; then
    if ! carry_history "$old_history" "$new_history"; then
      rm -rf -- "$(p "$DATA_DIR")/${new_history:?}.tmp"
      if start_services "$mode" && wait_ready 90; then
        journal_end
        die "cannot carry over the history (disk full?); nothing changed, ${old_ver} runs again"
      fi
      die "cannot carry over the history, and ${old_ver} did not start again; run rollback.sh --level program --to ${old_ver}"
    fi
    journal_phase history_carried
  fi
  switch_link "releases/${old_ver}" "$(p "$PREFIX")/previous"
  switch_link "releases/$(basename "$new_rel")" "$cur_link"
  journal_phase switched

  if ! monitor_cmd migrate -config "$cfg" >/dev/null; then
    log "ERROR: migration failed; restoring ${old_ver}"
    if restore_old "$mode" "$old_rel" "$old_ver" "$old_max"; then
      journal_end
      record "upgrade-failed-restored version=${new_ver} restored=${old_ver} stage=migrate readiness=${READINESS} backup=${backup_dir}"
      die "upgrade failed during migration; ${old_ver} restored (backup: ${backup_dir})"
    fi
    die "upgrade failed during migration and ${old_ver} cannot open the database; run rollback.sh --level data --backup ${backup_dir} --with-program --to ${old_ver}"
  fi
  journal_phase migrated
  new_schema="$(db_schema_version "$cfg" "" "$(monitor_bin)")" || die "cannot read schema after migration"

  if [ "$mode" = "standalone" ]; then
    apply_standalone_etc "$stage"
    journal_phase config_applied
  fi
  if [ -n "$want_listen" ]; then
    # The old address is in the snapshot of ${old_ver}: a failed upgrade and
    # a rollback return to it.
    set_config_listen "$cfg" "$want_listen"
    record "listen changed to ${want_listen}"
  fi
  write_units "$new_rel" "$mode"

  if ! (start_services "$mode" && wait_ready 90); then
    log "ERROR: ${new_ver} failed its readiness check; restoring ${old_ver}"
    if restore_old "$mode" "$old_rel" "$old_ver" "$old_max"; then
      journal_end
      record "upgrade-failed-restored version=${new_ver} restored=${old_ver} stage=readiness readiness=${READINESS} backup=${backup_dir}"
      die "upgrade failed its readiness check; ${old_ver} restored (backup: ${backup_dir})"
    fi
    die "upgrade failed its readiness check and schema ${new_schema} is newer than ${old_ver} supports; run rollback.sh --level data --backup ${backup_dir} --with-program --to ${old_ver}"
  fi

  journal_end
  record "upgrade-done version=${new_ver} mode=${mode} schema=${old_schema}->${new_schema} readiness=${READINESS} backup=${backup_dir}"
  clean_old "$old_ver" "$new_ver" || log "WARNING: old files not cleaned up; the upgrade itself is complete"
  print_open_hint
}

main "$@"
