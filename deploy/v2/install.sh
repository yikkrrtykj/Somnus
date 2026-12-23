#!/usr/bin/env bash
set -euo pipefail

# shellcheck source-path=SCRIPTDIR
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

render_shadow_config() {
  local src dst esc_data esc_listen
  src="$1"
  dst="$2"
  esc_data="$(sed_escape "$(p "$DATA_DIR")")"
  esc_listen="$(sed_escape "$LISTEN")"
  sed \
    -e "s|\"127.0.0.1:8080\"|\"${esc_listen}\"|g" \
    -e "s|\"/var/lib/monitor-v2\"|\"${esc_data}\"|g" \
    "$src" >"$dst"
}

render_standalone_config() {
  local src dst esc_etc esc_data esc_listen esc_prom
  src="$1"
  dst="$2"
  esc_etc="$(sed_escape "$(p "$ETC_DIR")")"
  esc_data="$(sed_escape "$(p "$DATA_DIR")")"
  esc_listen="$(sed_escape "$LISTEN")"
  esc_prom="$(sed_escape "$PROM_LISTEN")"
  sed \
    -e "s|\"0.0.0.0:8088\"|\"${esc_listen}\"|g" \
    -e "s|\"http://127.0.0.1:19090\"|\"http://${esc_prom}\"|g" \
    -e "s|\": \"/etc/monitor-v2|\": \"${esc_etc}|g" \
    -e "s|\": \"/var/lib/monitor-v2|\": \"${esc_data}|g" \
    "$src" >"$dst"
}

# setup_first_admin creates the first administrator while none exists. The
# password is typed by the operator, or random and shown once: there is no
# default password, and it is never written to a log or a file.
setup_first_admin() {
  local cfg out admins
  cfg="$1"
  [ "$DRY_RUN" = "0" ] || return 0
  out="$(monitor_cmd admin-status -config "$cfg")" || {
    log "WARNING: cannot tell whether an administrator exists; see the manual to create one"
    return 0
  }
  admins="$(json_int_from_text "$out" "admins" || true)"
  [ "$admins" = "0" ] || return 0
  # Everything below talks to the terminal itself, so a piped or logged
  # stdout never catches the password.
  if [ ! -t 0 ] || ! { : >/dev/tty; } 2>/dev/null; then
    printf '\n[monitor-v2] 还没有管理员。在终端里再运行一次就会提示创建 / No administrator yet, run this in a terminal to create one:\n'
    printf '    sudo %s/current/deploy/install.sh --mode %s\n' "$(p "$PREFIX")" "$(installed_deploy_mode)"
    return 0
  fi
  if ask_first_admin "$cfg" >/dev/tty; then
    record "first administrator created"
  else
    log "WARNING: no administrator was created; run install.sh again to retry"
  fi
}

ask_first_admin() {
  local cfg pw again generated
  cfg="$1"
  printf '\n[monitor-v2] 创建管理员 admin / Create the administrator "admin"\n'
  for _ in 1 2 3; do
    generated=0
    printf '    密码（至少 12 位，直接回车就自动生成） / Password (12+ characters, Enter to generate): '
    IFS= read -rs pw || return 1
    printf '\n'
    if [ -z "$pw" ]; then
      generated=1
      pw="$(od -An -N8 -tx2 /dev/urandom | tr -s ' ' '-' | tr -d '\n')"
      pw="${pw#-}"
    else
      printf '    再输一次 / Again: '
      IFS= read -rs again || return 1
      printf '\n'
      if [ "$pw" != "$again" ]; then
        printf '    两次不一样，重新输 / The passwords differ.\n'
        continue
      fi
    fi
    if printf '%s\n' "$pw" | monitor_cmd first-admin -config "$cfg" -username admin >/dev/null; then
      printf '[monitor-v2] 管理员已创建 / Administrator created: admin\n'
      if [ "$generated" = "1" ]; then
        printf '    密码 / Password: %s\n' "$pw"
        printf '    只显示这一次，请记下来 / Shown only once, write it down.\n'
      fi
      return 0
    fi
  done
  return 1
}

ensure_service_user() {
  if [ "$MANAGE_USER" = "0" ] || [ "$DRY_RUN" = "1" ]; then
    return 0
  fi
  if ! getent passwd "$SERVICE_USER" >/dev/null 2>&1; then
    local nologin_bin
    nologin_bin="/usr/sbin/nologin"
    if [ ! -x "$nologin_bin" ]; then
      nologin_bin="/sbin/nologin"
    fi
    useradd --system --no-create-home --shell "$nologin_bin" "$SERVICE_USER"
  fi
}

install_release_dir() {
  local rel_base rel_dir ver tmp_dir cur_link cur_ver
  ver="$1"
  rel_base="$(p "$PREFIX")/releases"
  rel_dir="${rel_base}/${ver}"
  cur_link="$(p "$PREFIX")/current"
  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: install release ${ver} into ${rel_dir}"
    return 0
  fi
  if [ -e "$cur_link" ]; then
    cur_ver="$(basename "$(readlink -f "$cur_link")")"
    if [ "$cur_ver" != "$ver" ]; then
      die "Monitor V2 ${cur_ver} is already installed at ${cur_link}; use upgrade.sh to upgrade to ${ver}"
    fi
  fi
  if [ -d "$rel_dir" ]; then
    if ! (cd "$rel_dir" && sha256sum --quiet --strict -c SHA256SUMS >/dev/null 2>&1) ||
       ! cmp -s "${rel_dir}/SHA256SUMS" "${PKG}/SHA256SUMS"; then
      die "release ${ver} is already installed with different content; refusing to overwrite"
    fi
    log "release ${ver} already installed"
    switch_link "releases/${ver}" "$cur_link"
    return 0
  fi
  mkdir -p "$rel_base"
  tmp_dir="${rel_base}/.${ver}.tmp.$$"
  rm -rf -- "$tmp_dir"
  mkdir -p "$tmp_dir"
  cp -a "${PKG}/." "${tmp_dir}/"
  chmod -R go-w "$tmp_dir"
  mv -T -- "$tmp_dir" "$rel_dir"
  switch_link "releases/${ver}" "$cur_link"
}

validate_standalone_stack() {
  local etc prom_cfg rules_cfg bb_cfg snmp_up snmp_mod snmp_auth promtool_bin bb_bin snmp_bin
  etc="$(p "$ETC_DIR")"
  prom_cfg="${etc}/prometheus/prometheus.yml"
  rules_cfg="${etc}/prometheus/monitor-v2.rules.yml"
  bb_cfg="${etc}/blackbox/config.yml"
  snmp_up="${etc}/snmp/upstream.yml"
  snmp_mod="${etc}/snmp/modules.yml"
  snmp_auth="${etc}/snmp/auth.yml"

  # Standalone packages are verified complete before this point
  # (has_standalone_binaries); every check below is mandatory, so a missing
  # tool or config can never be reported as a validated install.
  promtool_bin="${PKG}/bin/promtool"
  bb_bin="${PKG}/bin/blackbox_exporter"
  snmp_bin="${PKG}/bin/snmp_exporter"
  [ -f "$snmp_up" ] || die "standalone SNMP upstream modules missing: ${snmp_up}"
  "$promtool_bin" check rules "$rules_cfg" >/dev/null || die "promtool check rules failed: ${rules_cfg}"
  "$promtool_bin" check config "$prom_cfg" >/dev/null || die "promtool check config failed: ${prom_cfg}"
  "$bb_bin" --config.file="$bb_cfg" --config.check >/dev/null || die "blackbox_exporter config check failed: ${bb_cfg}"
  "$snmp_bin" --config.file="$snmp_up" --config.file="$snmp_mod" --config.file="$snmp_auth" --dry-run >/dev/null || \
    die "snmp_exporter config dry-run failed"
  # The modules the published SNMP jobs request must resolve (an absent
  # module only fails at scrape time, after a healthy start).
  local m
  for m in if_mib switch_port system_uptime hillstone_ha cisco_resources; do
    grep -Eq "^  ${m}:" "$snmp_up" "$snmp_mod" || die "SNMP module ${m} missing from ${snmp_up} / ${snmp_mod}"
  done
}

install_units() {
  local mode unit_dir src_main src_prom src_bb src_snmp
  mode="$1"
  unit_dir="$(p "$UNIT_DIR")"
  if [ "$DRY_RUN" = "1" ]; then
    record "dry-run: render systemd units into ${unit_dir} (mode=${mode})"
    return 0
  fi
  mkdir -p "$unit_dir"
  src_main="$(pkg_asset "$PKG" "systemd/monitor-v2.service")"
  render_template "$src_main" "${unit_dir}/${UNIT_NAME}"
  chmod 0644 "${unit_dir}/${UNIT_NAME}"
  if [ "$mode" = "standalone" ]; then
    src_prom="$(pkg_asset "$PKG" "systemd/monitor-v2-prometheus.service")"
    src_bb="$(pkg_asset "$PKG" "systemd/monitor-v2-blackbox.service")"
    src_snmp="$(pkg_asset "$PKG" "systemd/monitor-v2-snmp-exporter.service")"
    render_template "$src_prom" "${unit_dir}/monitor-v2-prometheus.service"
    render_template "$src_bb" "${unit_dir}/monitor-v2-blackbox.service"
    render_template "$src_snmp" "${unit_dir}/monitor-v2-snmp-exporter.service"
    chmod 0644 \
      "${unit_dir}/monitor-v2-prometheus.service" \
      "${unit_dir}/monitor-v2-blackbox.service" \
      "${unit_dir}/monitor-v2-snmp-exporter.service"
  fi
}

main() {
  local mode ver etc data cfg prom_cfg rules_cfg bb_cfg snmp_mod snmp_auth scrape_env max_schema db_schema
  local want_listen restart_main installed

  parse_common "$@"
  if [ "${#REST[@]}" -gt 0 ]; then
    die "unexpected argument: ${REST[0]}"
  fi
  require_root
  verify_package

  # A new install runs by itself unless --mode shadow asks for watching V1;
  # running it again keeps what is installed.
  installed=""
  [ ! -f "$(config_path)" ] || installed="$(installed_deploy_mode)"
  mode="${DEPLOY_MODE:-${installed:-standalone}}"
  if [ -n "$installed" ] && [ "$mode" != "$installed" ]; then
    # The configuration of the other mode would stay: shadow never sends to
    # Feishu, whatever the pages say.
    log "已经装成 ${installed} 模式，不能直接换成 ${mode}。先运行 uninstall.sh（数据会留着），把 $(p "$ETC_DIR") 改个名，再重新安装。"
    die "installed in ${installed} mode; to change it, run uninstall.sh (data is kept), rename $(p "$ETC_DIR") and install again"
  fi
  if [ "$mode" = "standalone" ]; then
    has_standalone_binaries "$PKG" || die "package missing standalone components (prometheus, promtool, blackbox_exporter, snmp_exporter, snmp-upstream.yml): ${PKG}"
  fi

  acquire_deploy_lock
  check_journal install

  # An existing configuration keeps its address unless --listen names one.
  want_listen="$LISTEN"
  restart_main=0
  if [ -f "$(config_path)" ]; then
    if [ -n "$want_listen" ]; then
      check_listen "$(installed_deploy_mode)" "$want_listen"
      [ "$want_listen" != "$(effective_listen)" ] || want_listen=""
    fi
    LISTEN="${want_listen:-$(effective_listen)}"
  else
    LISTEN="${want_listen:-$(default_listen "$mode")}"
    check_listen "$mode" "$LISTEN"
    want_listen=""
  fi
  if ! service_active || { [ -n "$want_listen" ] && [ "$(listen_port "$LISTEN")" != "$(listen_port "$(effective_listen)")" ]; }; then
    require_free_port "$LISTEN"
  fi
  ensure_service_user

  ver="$(package_version "$PKG")"
  # install_release_dir refuses another installed version and stages the
  # release atomically, so the journal starts after it.
  install_release_dir "$ver"
  journal_begin install "version=${ver}" "mode=${mode}"

  etc="$(p "$ETC_DIR")"
  data="$(p "$DATA_DIR")"
  cfg="${etc}/config.json"

  if [ "$DRY_RUN" = "0" ]; then
    mkdir -p "$etc" "$data" "${data}/backups"
    chmod 0750 "$etc"
    chmod 0700 "$data" "${data}/backups"
    if [ "$mode" = "standalone" ]; then
      mkdir -p \
        "${etc}/prometheus" \
        "${etc}/blackbox" \
        "${etc}/snmp" \
        "${data}/prometheus" \
        "${data}/targets/custom" \
        "${data}/targets/players" \
        "${data}/targets/infra" \
        "${data}/targets/snmp" \
        "${data}/targets/ap"
      chmod 0750 "${etc}/prometheus" "${etc}/blackbox" "${etc}/snmp"
    fi

    if [ ! -f "$cfg" ]; then
      if [ "$mode" = "standalone" ]; then
        render_standalone_config "$(pkg_asset "$PKG" "config.standalone.example.json")" "$cfg"
      else
        render_shadow_config "$(pkg_asset "$PKG" "config.example.json")" "$cfg"
      fi
      chmod 0640 "$cfg"
    elif [ -n "$want_listen" ]; then
      set_config_listen "$cfg" "$want_listen"
      restart_main=1
      record "listen changed to ${want_listen}"
    fi

    scrape_env="${etc}/v2-scrape.env"
    if [ ! -f "$scrape_env" ]; then
      cp "$(pkg_asset "$PKG" "prometheus/v2-scrape.env.example")" "$scrape_env"
      chmod 0644 "$scrape_env"
    fi

    if [ "$mode" = "standalone" ]; then
      # Empty file-managed plans: Workspaces are configured through the
      # configuration transaction (managed sections), never by editing these.
      # monitor.json maps Workspace IDs (an object); infra.json and
      # collection.json list Workspaces (arrays).
      if [ ! -f "${etc}/monitor.json" ]; then
        printf '{"workspaces": {}}\n' >"${etc}/monitor.json"
        chmod 0640 "${etc}/monitor.json"
      fi
      if [ ! -f "${etc}/collection.json" ]; then
        printf '{"workspaces": []}\n' >"${etc}/collection.json"
        chmod 0640 "${etc}/collection.json"
      fi
      if [ ! -f "${etc}/infra.json" ]; then
        printf '{"workspaces": []}\n' >"${etc}/infra.json"
        chmod 0640 "${etc}/infra.json"
      fi

      rules_cfg="${etc}/prometheus/monitor-v2.rules.yml"
      cp "$(pkg_asset "$PKG" "prometheus/monitor-v2.rules.yml")" "$rules_cfg"
      chmod 0644 "$rules_cfg"

      prom_cfg="${etc}/prometheus/prometheus.yml"
      if [ ! -f "$prom_cfg" ]; then
        render_template "$(pkg_asset "$PKG" "standalone/prometheus.yml.tmpl")" "$prom_cfg"
        chmod 0644 "$prom_cfg"
      fi

      bb_cfg="${etc}/blackbox/config.yml"
      if [ ! -f "$bb_cfg" ]; then
        cp "$(pkg_asset "$PKG" "standalone/blackbox.yml")" "$bb_cfg"
        chmod 0644 "$bb_cfg"
      fi

      cp "$(pkg_asset "$PKG" "standalone/snmp-upstream.yml")" "${etc}/snmp/upstream.yml"
      chmod 0644 "${etc}/snmp/upstream.yml"

      snmp_mod="${etc}/snmp/modules.yml"
      cp "$(pkg_asset "$PKG" "standalone/snmp-modules.yml")" "$snmp_mod"
      chmod 0644 "$snmp_mod"

      snmp_auth="${etc}/snmp/auth.yml"
      if [ ! -f "$snmp_auth" ]; then
        cp "$(pkg_asset "$PKG" "standalone/snmp-auth.yml.example")" "$snmp_auth"
        chmod 0600 "$snmp_auth"
      fi
      if grep -q "CHANGE_ME_SNMP_COMMUNITY" "$snmp_auth"; then
        log "WARNING: edit ${snmp_auth} to configure your real SNMP community before enabling device SNMP scrapes"
      fi

      validate_standalone_stack
    fi

    if [ "$MANAGE_USER" = "1" ] && [ "$(id -u)" -eq 0 ] && id -u "$SERVICE_USER" >/dev/null 2>&1; then
      chown -R "${SERVICE_USER}:${SERVICE_USER}" "$data"
      chown -R "root:${SERVICE_USER}" "$etc"
      if [ -f "${etc}/snmp/auth.yml" ]; then
        chown "${SERVICE_USER}:${SERVICE_USER}" "${etc}/snmp/auth.yml"
      fi
    fi

    if ! service_active; then
      monitor_cmd migrate -config "$cfg" >/dev/null
    fi
    max_schema="$(release_max_schema "$(p "$PREFIX")/current")" || die "cannot determine the schema of release ${ver}"
    db_schema="$(db_schema_version "$cfg" "" "$(monitor_bin)")" || die "cannot read the database schema after migration"
    [ "$db_schema" = "$max_schema" ] || die "database schema ${db_schema} does not match release ${ver} (${max_schema})"
    registry_set "$ver" "$max_schema"
    snapshot_etc "$ver"
  fi

  install_units "$mode"

  if [ -x "$(p "$PREFIX")/current/bin/iperf3" ]; then
    log "iperf3: bundled $(p "$PREFIX")/current/bin/iperf3 (first on the service PATH)"
  elif ! command -v iperf3 >/dev/null 2>&1; then
    log "INFO: this package has no bundled iperf3 and none is in PATH; on-demand iPerf diagnostics stay unavailable"
  fi

  systemctl_do daemon-reload
  if [ "$mode" = "standalone" ]; then
    systemctl_do enable --now monitor-v2-blackbox.service monitor-v2-snmp-exporter.service monitor-v2-prometheus.service
    wait_http_url "http://${BLACKBOX_LISTEN}/-/healthy" 30
    wait_http_url "http://${SNMP_LISTEN}/-/healthy" 30
    wait_http_url "http://${PROM_LISTEN}/-/ready" 45
  fi
  if [ "$restart_main" = "1" ] && service_active; then
    systemctl_do restart "$UNIT_NAME"
  fi
  systemctl_do enable --now "$UNIT_NAME"
  wait_ready 60

  journal_end
  record "install-done version=${ver} mode=${mode} schema=${db_schema:-dry-run} readiness=${READINESS}"
  setup_first_admin "$cfg"
  print_open_hint
}

main "$@"
