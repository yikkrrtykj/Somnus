#!/usr/bin/env bash
set -euo pipefail

# shellcheck source-path=SCRIPTDIR
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

usage() {
  cat >&2 <<'EOF'
usage: rollback.sh [common flags] --level <program|data> [--to RELEASE] [--backup BACKUP_DIR] [--with-program]
EOF
  exit 2
}

resolve_release_arg() {
  local arg releases_dir
  arg="$1"
  releases_dir="$(p "$PREFIX")/releases"
  if [ -d "$arg" ]; then
    readlink -f "$arg"
    return 0
  fi
  if [ -d "${releases_dir}/${arg}" ]; then
    readlink -f "${releases_dir}/${arg}"
    return 0
  fi
  die "release not found: ${arg}"
}

pick_previous_release() {
  local releases_dir cur_real prev_link cand dir
  releases_dir="$(p "$PREFIX")/releases"
  cur_real="$1"
  prev_link="$(p "$PREFIX")/previous"
  if [ -e "$prev_link" ]; then
    cand="$(readlink -f "$prev_link")"
    if [ "$cand" != "$cur_real" ] && [ -x "$(release_bin "$cand")" ]; then
      printf '%s\n' "$cand"
      return 0
    fi
  fi
  cand=""
  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    dir="$(readlink -f "$dir")"
    if [ "$dir" != "$cur_real" ] && [ -x "$(release_bin "$dir")" ]; then
      cand="$dir"
      break
    fi
  done < <(find "$releases_dir" -mindepth 1 -maxdepth 1 -type d ! -name '.*' -printf '%T@ %p\n' | sort -nr | cut -d' ' -f2-)
  [ -n "$cand" ] || die "no alternate release found under ${releases_dir}; pass --to"
  printf '%s\n' "$cand"
}

main() {
  local level to_rel backup_dir with_program i ts
  local cfg data cur_link cur_real target_rel stage_dir pre_dir db_file ext
  local target_ver cur_ver target_max db_schema restore_cfg target_cfg layout

  parse_common "$@"
  level=""
  to_rel=""
  backup_dir=""
  with_program=0

  i=0
  while [ "$i" -lt "${#REST[@]}" ]; do
    case "${REST[$i]}" in
      --level)
        i=$((i + 1))
        [ "$i" -lt "${#REST[@]}" ] || die "--level requires program or data"
        level="${REST[$i]}"
        ;;
      --to)
        i=$((i + 1))
        [ "$i" -lt "${#REST[@]}" ] || die "--to requires a release path or version"
        to_rel="${REST[$i]}"
        ;;
      --backup)
        i=$((i + 1))
        [ "$i" -lt "${#REST[@]}" ] || die "--backup requires a backup directory path"
        backup_dir="${REST[$i]}"
        ;;
      --with-program)
        with_program=1
        ;;
      *)
        die "unknown argument: ${REST[$i]}"
        ;;
    esac
    i=$((i + 1))
  done

  case "$level" in
    program|data) ;;
    *) usage ;;
  esac

  require_root
  detect_layout
  acquire_deploy_lock
  check_journal rollback
  finish_move

  cfg="$(config_path)"
  data="$(p "$DATA_DIR")"
  cur_link="$(p "$PREFIX")/current"
  [ -f "$cfg" ] || die "missing configuration: ${cfg}"
  [ -e "$cur_link" ] || die "missing current release link: ${cur_link}"
  cur_real="$(readlink -f "$cur_link")"

  refuse_trial
  load_installed_listens

  if [ "$level" = "program" ]; then
    if [ -n "$to_rel" ]; then
      target_rel="$(resolve_release_arg "$to_rel")"
    else
      target_rel="$(pick_previous_release "$cur_real")"
    fi
  else
    [ -n "$backup_dir" ] || die "--backup is required with --level data"
    backup_dir="$(moved_path "$backup_dir")"
    [ -d "$backup_dir" ] || die "backup directory not found: ${backup_dir}"
    if [ "$with_program" = "1" ]; then
      if [ -n "$to_rel" ]; then
        target_rel="$(resolve_release_arg "$to_rel")"
      else
        target_rel="$(pick_previous_release "$cur_real")"
      fi
    elif [ -n "$to_rel" ]; then
      target_rel="$(resolve_release_arg "$to_rel")"
    else
      target_rel="$cur_real"
    fi
  fi

  [ -x "$(release_bin "$target_rel")" ] || die "target release missing its program: ${target_rel}"
  has_all_programs "$target_rel" || die "rollback target missing exporters/prometheus: ${target_rel}"
  target_ver="$(basename "$target_rel")"
  cur_ver="$(basename "$cur_real")"

  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: pre-stop validation and rollback level=${level} target=${target_rel}"
    return 0
  fi

  # PRE-STOP VALIDATION & ISOLATED STAGING: everything up to stop_services
  # only reads or adds files (and lets the service account read the snapshot),
  # so an invalid argument, an unusable backup or an
  # incompatible schema never stops the running service.
  # The target program is run with the configuration it was released with
  # (an older program may reject newer fields); that snapshot is restored. It
  # may name the folders by their other names, so the data folder is given.
  restore_cfg=0
  target_cfg="$cfg"
  layout="$(release_layout "$target_rel")"
  if [ "$target_ver" != "$cur_ver" ]; then
    if has_etc_snapshot "$target_ver"; then
      restore_cfg=1
      target_cfg="$(state_dir)/etc-${target_ver}/config.json"
      # Snapshots of earlier releases were readable by root only.
      share_etc_snapshot "$target_ver"
    else
      log "WARNING: no configuration snapshot of ${target_ver}; the current configuration is kept"
    fi
  elif [ "$layout" != "$LAYOUT" ] && has_etc_snapshot "$target_ver"; then
    # An upgrade cut off after the rename and before the switch: the settings
    # have names the target does not know. Renaming back undoes them.
    target_cfg="$(state_dir)/etc-${target_ver}/config.json"
  fi
  check_move "$layout"
  target_max="$(release_max_schema "$target_rel")" || \
    die "rollback refused before stop: cannot determine which schema ${target_ver} supports (no schema-check, release metadata or registry entry)"
  stage_dir=""
  ts="$(date -u +%Y%m%dT%H%M%SZ)"
  if [ "$level" = "program" ]; then
    db_schema="$(db_schema_version "$cfg" "" "$(release_bin "$cur_real")" "$(release_bin "$target_rel")")" || \
      die "rollback refused before stop: cannot read the database schema read-only"
    [ "$db_schema" -le "$target_max" ] || \
      die "rollback refused before stop: active DB schema ${db_schema} is newer than ${target_ver} supports (${target_max}); use --level data --backup <backup_dir> --with-program --to ${target_ver}"
  else
    run_somnus "$(release_bin "$target_rel")" "$data" backup-verify -config "$target_cfg" -dir "$backup_dir" >/dev/null || \
      die "rollback refused before stop: backup-verify failed for ${backup_dir}"
    # Left by a rollback that was cut off.
    rm -rf -- "$(p "/var/lib/${OLD}")".restore-* "$(p "/var/lib/${NEW}")".restore-* "${data}".restore-*
    stage_dir="${data}.restore-${ts}.$$"
    install -d -m 0700 "$stage_dir"
    if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
      chown "${SERVICE_USER}:${SERVICE_USER}" "$stage_dir"
    fi
    register_temp_path "$stage_dir"
    run_somnus "$(release_bin "$target_rel")" "$data" backup-restore -config "$target_cfg" -dir "$backup_dir" -target "${stage_dir}/$(db_name)" >/dev/null || \
      die "rollback refused before stop: isolated backup-restore staging failed"
    db_schema="$(db_schema_version "$cfg" "$stage_dir" "$(release_bin "$cur_real")" "$(release_bin "$target_rel")")" || \
      die "rollback refused before stop: cannot read the restored backup schema"
    [ "$db_schema" -le "$target_max" ] || \
      die "rollback refused before stop: restored backup schema ${db_schema} is newer than ${target_ver} supports (${target_max})"
  fi

  # All pre-stop checks succeeded; now stop services and perform the swap.
  journal_begin rollback "level=${level}" "from=${cur_ver}" "to=${target_ver}" "backup=${backup_dir}"
  stop_services
  journal_phase stopped

  pre_dir=""
  if [ "$level" = "data" ]; then
    # The replaced database (with everything written while the newer release
    # ran) is kept, never deleted.
    pre_dir="${data}/pre-rollback-${ts}"
    install -d -m 0700 "$pre_dir"
    for ext in "" "-wal" "-shm" "-journal"; do
      db_file="${data}/$(db_name)${ext}"
      if [ -e "$db_file" ]; then
        mv -- "$db_file" "${pre_dir}/"
      fi
    done
    journal_phase "db_preserved:${pre_dir}"
    mv -- "${stage_dir}/$(db_name)" "${data}/$(db_name)"
    chmod 0640 "${data}/$(db_name)"
    if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
      chown -R "${SERVICE_USER}:${SERVICE_USER}" "$pre_dir"
      chown "${SERVICE_USER}:${SERVICE_USER}" "${data}/$(db_name)"
    fi
    journal_phase db_restored
  fi

  [ "$target_rel" = "$cur_real" ] || snapshot_etc "$cur_ver"
  if [ "$layout" != "$LAYOUT" ]; then
    move_layout "$layout" || die "cannot rename to ${layout} (see above); services left stopped, run rollback.sh again"
    target_rel="$(moved_path "$target_rel")"
    cur_real="$(moved_path "$cur_real")"
    pre_dir="${pre_dir:+$(moved_path "$pre_dir")}"
    backup_dir="$(moved_path "$backup_dir")"
    cur_link="$(p "$PREFIX")/current"
    write_units "$target_rel"
  fi
  if [ "$target_rel" != "$cur_real" ]; then
    if [ "$restore_cfg" = "1" ]; then
      restore_etc "$target_ver"
      journal_phase config_restored
    fi
    switch_link "releases/${cur_ver}" "$(p "$PREFIX")/previous"
    switch_link "releases/${target_ver}" "$cur_link"
    write_units "$target_rel"
    journal_phase switched
  fi

  # The Prometheus history is never touched by a rollback: a
  # release that keeps it in another folder goes on with what it had there.
  if [ "$(release_history_dir "$cur_real")" != "$(release_history_dir "$target_rel")" ]; then
    record "history: ${target_ver} reads $(release_history_dir "$target_rel"), $(release_history_dir "$cur_real") stays"
    log "曲线接着 ${target_ver} 停下时的画，${cur_ver} 运行期间的那段不显示。"
  fi
  start_services
  wait_ready 90
  journal_end

  if [ -n "$pre_dir" ]; then
    record "rollback-done level=data backup=${backup_dir} program=${target_ver} schema=${db_schema} pre_rollback=${pre_dir} readiness=${READINESS}"
  else
    record "rollback-done level=program target=${target_ver} schema=${db_schema} readiness=${READINESS}"
  fi
}

main "$@"
