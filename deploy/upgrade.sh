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

# stage_etc_files REL DIR renders the configuration the new release would
# install (rules, SNMP modules, Prometheus config) into DIR and checks it with
# the release's own tools, before anything is stopped.
stage_etc_files() {
  local rel_dir stage etc promtool_bin snmp_bin
  rel_dir="$1"
  stage="$2"
  etc="$(p "$ETC_DIR")"
  install -d -m 0700 "${stage}/prometheus" "${stage}/snmp"
  cp "$(pkg_asset "$rel_dir" "prometheus/somnus.rules.yml")" "${stage}/prometheus/somnus.rules.yml"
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
  "$promtool_bin" check rules "${stage}/prometheus/somnus.rules.yml" >/dev/null || die "new rules fail promtool check; service left running"
  "$promtool_bin" check config --syntax-only "${stage}/prometheus/prometheus.yml" >/dev/null || die "new prometheus.yml fails promtool check; service left running"
  check_probe "$rel_dir"
  snmp_bin="${rel_dir}/bin/snmp_exporter"
  [ -f "${etc}/snmp/auth.yml" ] || die "SNMP auth missing: ${etc}/snmp/auth.yml; service left running"
  "$snmp_bin" --config.file="${stage}/snmp/upstream.yml" --config.file="${stage}/snmp/modules.yml" --config.file="${etc}/snmp/auth.yml" --dry-run >/dev/null 2>&1 || \
    die "SNMP configuration rejected by the new exporter; service left running"
}

# apply_etc_files DIR installs the staged files (the old ones are in the
# etc snapshot). snmp/auth.yml stays as it is.
apply_etc_files() {
  local stage etc f
  stage="$1"
  etc="$(p "$ETC_DIR")"
  for f in prometheus/somnus.rules.yml prometheus/prometheus.yml snmp/modules.yml snmp/upstream.yml; do
    [ -f "${stage}/${f}" ] || continue
    cp "${stage}/${f}" "${etc}/${f}.new.$$"
    chmod 0644 "${etc}/${f}.new.$$"
    mv -f -- "${etc}/${f}.new.$$" "${etc}/${f}"
  done
  if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
    chown -R "root:${SERVICE_USER}" "${etc}/prometheus" "${etc}/snmp/modules.yml"
  fi
}

# clean_old OLD NEW removes what earlier upgrades left behind: a release and
# its download take about 500 MB each. Kept are the release in use and the
# one before it, their configuration, and the last KEEP_BACKUPS backups made
# by upgrades. Backups somebody else made are never touched. The history
# that 2.3.2 kept for going back to 2.3.1 goes as well.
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
  dir="$(p "$DATA_DIR")/prometheus"
  if [ -d "$dir" ] && [ ! -L "$dir" ] && [ -d "$(p "$DATA_DIR")/${HISTORY_DIR}" ]; then
    rm -rf -- "$dir"
    record "removed old history prometheus"
  fi
  # The backups are named in the log of the upgrades that made them, by the
  # path of the data folder at that time.
  list="$(sed -n 's/^.* upgrade-done version=.* backup=\(.*\)$/\1/p' "$(p "$DATA_DIR")/deploy.log" 2>/dev/null | head -n "-${KEEP_BACKUPS}")"
  real="$(readlink -f "$(p "$DATA_DIR")/backups")"
  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    dir="${real}/$(basename "$dir")"
    [ -d "$dir" ] && [ ! -L "$dir" ] || continue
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

# restore_old VERSION MAX returns the previous program, configuration and units
# and starts them when the database is still within what the old program opens.
restore_old() {
  local old_rel old_ver old_max cfg db_now
  old_ver="$1"
  old_max="$2"
  stop_services
  cfg="$(config_path)"
  old_rel="$(p "$PREFIX")/releases/${old_ver}"
  switch_link "releases/${old_ver}" "$(p "$PREFIX")/current"
  restore_etc "$old_ver"
  write_units "$old_rel"
  db_now="$(db_schema_version "$cfg" "" "${PKG}/bin/somnus" "${old_rel}/bin/somnus" || true)"
  if [ -z "$db_now" ] || [ "$db_now" -gt "$old_max" ]; then
    journal_phase "needs_data_rollback"
    log "ERROR: database schema ${db_now:-unknown} cannot be opened by ${old_ver} (max ${old_max}); services left stopped"
    return 1
  fi
  journal_phase "restoring_old"
  start_services && wait_ready 90
}

main() {
  local etc cfg cur_link old_rel old_ver new_ver new_rel old_schema new_schema new_max old_max
  local backup_json backup_dir stage want_listen bin blocked

  parse_common "$@"
  if [ "${#REST[@]}" -gt 0 ]; then
    die "unexpected argument: ${REST[0]}"
  fi
  require_root
  verify_package
  refuse_older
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

  refuse_old_settings
  load_installed_listens
  # The installed address is kept unless --listen names another one.
  want_listen="$LISTEN"
  if [ -n "$want_listen" ]; then
    check_listen "$want_listen"
    if [ "$want_listen" = "$(effective_listen)" ]; then
      want_listen=""
    elif [ "$(listen_port "$want_listen")" != "$(listen_port "$(effective_listen)")" ]; then
      require_free_port "$want_listen"
    fi
  fi
  LISTEN="$(effective_listen)"
  has_all_programs "$PKG" || die "upgrade package missing exporters/prometheus: ${PKG}"

  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: pre-stop schema check, online backup-create + backup-verify, staged config validation"
    return 0
  fi

  # Everything below up to stop_services only reads or adds files: a failure
  # leaves the running service untouched.
  new_max="$(release_max_schema "$PKG")" || die "cannot determine the schema of ${PKG}; service left running"
  if ! old_schema="$(db_schema_version "$cfg" "" "${PKG}/bin/somnus" "${old_rel}/bin/somnus")"; then
    # A package unpacked as root, or a folder that lost its execute bit, keeps
    # the service account out: say which folder and how to open it.
    for bin in "${old_rel}/bin/somnus" "$(readlink -f "$PKG")/bin/somnus"; do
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

  backup_json="$(somnus_cmd backup-create -config "$cfg")" || die "pre-stop online backup-create failed; service left running"
  backup_dir="$(json_str_from_text "$backup_json" "path" || true)"
  [ -n "$backup_dir" ] || die "backup-create did not return backup path: ${backup_json}"
  somnus_cmd backup-verify -config "$cfg" -dir "$backup_dir" >/dev/null || die "pre-stop backup-verify failed for ${backup_dir}; service left running"

  new_rel="$(copy_release_dir "$new_ver")"
  stage="$(mktemp -d)"
  register_temp_path "$stage"
  stage_etc_files "$new_rel" "$stage"
  snapshot_etc "$old_ver"

  journal_begin upgrade "old=${old_ver}" "new=${new_ver}" "backup=${backup_dir}" "old_schema=${old_schema}"
  stop_services
  journal_phase stopped
  switch_link "releases/${old_ver}" "$(p "$PREFIX")/previous"
  switch_link "releases/$(basename "$new_rel")" "$cur_link"
  journal_phase switched

  if ! somnus_cmd migrate -config "$cfg" >/dev/null; then
    log "ERROR: migration failed; restoring ${old_ver}"
    if restore_old "$old_ver" "$old_max"; then
      journal_end
      record "upgrade-failed-restored version=${new_ver} restored=${old_ver} stage=migrate readiness=${READINESS} backup=${backup_dir}"
      die "upgrade failed during migration; ${old_ver} restored (backup: ${backup_dir})"
    fi
    die "upgrade failed during migration and ${old_ver} cannot open the database; run rollback.sh --level data --backup ${backup_dir} --with-program --to ${old_ver}"
  fi
  journal_phase migrated
  new_schema="$(db_schema_version "$cfg" "" "$(somnus_bin)")" || die "cannot read schema after migration"

  apply_etc_files "$stage"
  journal_phase config_applied
  if [ -n "$want_listen" ]; then
    # The old address is in the snapshot of ${old_ver}: a failed upgrade and
    # a rollback return to it.
    set_config_listen "$cfg" "$want_listen"
    record "listen changed to ${want_listen}"
  fi
  write_units "$new_rel"

  if ! (start_services && wait_ready 90); then
    log "ERROR: ${new_ver} failed its readiness check; restoring ${old_ver}"
    if restore_old "$old_ver" "$old_max"; then
      journal_end
      record "upgrade-failed-restored version=${new_ver} restored=${old_ver} stage=readiness readiness=${READINESS} backup=${backup_dir}"
      die "upgrade failed its readiness check; ${old_ver} restored (backup: ${backup_dir})"
    fi
    die "upgrade failed its readiness check and schema ${new_schema} is newer than ${old_ver} supports; run rollback.sh --level data --backup ${backup_dir} --with-program --to ${old_ver}"
  fi

  journal_end
  record "upgrade-done version=${new_ver} schema=${old_schema}->${new_schema} readiness=${READINESS} backup=${backup_dir}"
  clean_old "$old_ver" "$new_ver" || log "WARNING: old files not cleaned up; the upgrade itself is complete"
  print_open_hint
}

main "$@"
