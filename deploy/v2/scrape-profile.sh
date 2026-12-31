#!/usr/bin/env bash
set -euo pipefail

# shellcheck source-path=SCRIPTDIR
# shellcheck source=lib.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

usage() {
  cat >&2 <<'EOF'
usage: scrape-profile.sh [common flags] <plan|apply>
  Validates and reloads the Prometheus of a Standalone installation.
EOF
  exit 2
}

run_standalone_profile() {
  local action etc prom_cfg rules_cfg promtool_bin prom_addr code
  action="$1"
  etc="$(p "$ETC_DIR")"
  prom_cfg="${etc}/prometheus/prometheus.yml"
  rules_cfg="${etc}/prometheus/monitor-v2.rules.yml"

  [ -f "$prom_cfg" ] || die "Standalone Prometheus config missing: ${prom_cfg}"

  case "$action" in
    plan)
      printf 'Standalone scrape profile plan (%s):\n' "$prom_cfg"
      printf '  - infra-isp-ping: 1s, infra/AP/custom/player ping: 2s\n'
      if [ -f "$rules_cfg" ]; then
        printf '  - rules file: %s\n' "$rules_cfg"
      fi
      grep -E '^[[:space:]]*-[[:space:]]*job_name:' "$prom_cfg" || true
      ;;
    apply)
      promtool_bin="$(p "$PREFIX")/current/bin/promtool"
      if [ ! -x "$promtool_bin" ]; then
        promtool_bin="$(command -v promtool || true)"
      fi
      if [ -z "$promtool_bin" ] || [ ! -x "$promtool_bin" ]; then
        die "promtool binary is required for Standalone scrape-profile apply"
      fi
      if [ -f "$rules_cfg" ]; then
        "$promtool_bin" check rules "$rules_cfg" >/dev/null || die "promtool check rules failed: ${rules_cfg}"
      fi
      "$promtool_bin" check config "$prom_cfg" >/dev/null || die "promtool check config failed: ${prom_cfg}"

      if [ "$DRY_RUN" = "1" ]; then
        record "dry-run: reload Standalone Prometheus via http://$(effective_prom_listen)/-/reload"
        return 0
      fi
      prom_addr="$(effective_prom_listen)"
      command -v curl >/dev/null 2>&1 || die "curl is required to reload Standalone Prometheus"
      code="$(curl -sS -X POST -o /dev/null -w '%{http_code}' --max-time 5 "http://${prom_addr}/-/reload" || true)"
      if [ "$code" = "200" ]; then
        record "reloaded Standalone Prometheus via http://${prom_addr}/-/reload"
        return 0
      fi
      if [ "$USE_SYSTEMD" = "1" ]; then
        systemctl_do reload monitor-v2-prometheus.service
        wait_http_url "http://${prom_addr}/-/ready" 30
        record "reloaded Standalone Prometheus via systemd"
        return 0
      fi
      die "failed to reload Standalone Prometheus at http://${prom_addr}/-/reload (http=${code})"
      ;;
  esac
}

main() {
  local action mode arg

  parse_common "$@"
  action=""
  for arg in ${REST[@]+"${REST[@]}"}; do
    case "$arg" in
      plan|apply)
        [ -z "$action" ] || die "unexpected extra action: ${arg}"
        action="$arg"
        ;;
      *)
        die "unknown argument: ${arg}"
        ;;
    esac
  done
  [ -n "$action" ] || usage

  mode="${DEPLOY_MODE:-$(installed_deploy_mode)}"
  [ "$mode" = "standalone" ] || die "shadow mode has no Prometheus of its own: nothing to plan or apply"
  run_standalone_profile "$action"
}

main "$@"
