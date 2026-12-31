#!/usr/bin/env bash
# Standalone blank-machine acceptance (E-R01 / E-R02): installs the offline
# RC package with the real systemd units on a blank machine, simulated
# SNMP devices and outbound network cut, then verifies real collection end to
# end, restart persistence, a short somnus-soak run and a real upgrade/rollback.
#
#   sudo tools/acceptance/standalone.sh --package somnus-<v>-linux-amd64.tar.gz \
#        --work DIR --snmpsim /path/to/snmpsim-command-responder \
#        [--next-package somnus-<next>-linux-amd64.tar.gz] [--cut-network] \
#        [--soak 600s] [--soak-warmup 5m] [--shots DIR] [--no-browser] \
#        [--no-restarts] [--short]
#
# --soak 0 leaves the soak run out, --no-browser the pages in a real browser,
# --no-restarts the restart, the cold start and the end of the probe: CI runs
# the two parts on two machines at once. --short, for a soak of minutes, does
# not wait for the verdict of the two SNMP readers, which takes up to ten, only
# for nothing to differ until then.
#
# Runs only on a disposable machine (CI runner or lab VM): it installs into
# /opt, /etc and /var/lib, adds iptables rules with --cut-network, and starts
# snmpd/snmpsim on loopback. Every result is appended to DIR/report.jsonl;
# any failed check exits non-zero. Simulated devices are test equipment, not
# part of the product.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "${here}/../.." && pwd)"
PKG_TGZ="" NEXT_TGZ="" WORK="" SNMPSIM="" CUT=0 SOAK="600s" SOAK_WARMUP="5m" SHOTS="" BROWSER=1 RESTARTS=1 SHORT=0
while [ $# -gt 0 ]; do
  case "$1" in
    --package) PKG_TGZ="$2"; shift 2 ;;
    --next-package) NEXT_TGZ="$2"; shift 2 ;;
    --work) WORK="$2"; shift 2 ;;
    --snmpsim) SNMPSIM="$2"; shift 2 ;;
    --cut-network) CUT=1; shift ;;
    --soak) SOAK="$2"; shift 2 ;;
    --soak-warmup) SOAK_WARMUP="$2"; shift 2 ;;
    --shots) SHOTS="$2"; shift 2 ;;
    --no-browser) BROWSER=0; shift ;;
    --no-restarts) RESTARTS=0; shift ;;
    --short) SHORT=1; shift ;;
    *) printf 'unknown option: %s\n' "$1" >&2; exit 2 ;;
  esac
done
if [ -z "$PKG_TGZ" ] || [ -z "$WORK" ] || [ -z "$SNMPSIM" ]; then
  printf 'usage: see header\n' >&2
  exit 2
fi
[ "$(id -u)" -eq 0 ] || { printf 'must run as root (disposable machine only)\n' >&2; exit 2; }
for t in systemctl curl node snmpd snmpget iptables runuser; do
  command -v "$t" >/dev/null || { printf 'missing tool: %s\n' "$t" >&2; exit 2; }
done
for n in somnus monitor-v2; do
  if [ -e "/opt/$n" ] || [ -e "/etc/$n" ] || [ -e "/var/lib/$n" ]; then
    printf 'not a blank machine: %s already present\n' "$n" >&2
    exit 2
  fi
done

mkdir -p "$WORK"
WORK="$(cd "$WORK" && pwd)"
REPORT="${WORK}/report.jsonl"
: >"$REPORT"
# The driver (and the browser) run as the invoking user; it appends here.
DRV_USER="${SUDO_USER:-root}"
DRV_HOME="$(getent passwd "$DRV_USER" | cut -d: -f6)"
chown "$DRV_USER" "$WORK" "$REPORT"
[ -z "$SHOTS" ] || { mkdir -p "$SHOTS" && chown "$DRV_USER" "$SHOTS"; }
# names OF says what the installed release calls itself. Releases up to 2.3.1
# are named monitor-v2 everywhere (deploy/legacy.sh); an upgrade renames them
# and a rollback renames them back.
names() {
  N="$1" ACCOUNT=_somnus MAIN=somnus SOAK_BIN=somnus-soak API=/api DB=somnus.db PINGS=somnus
  [ "$N" = somnus ] || ACCOUNT="$N" MAIN=monitor SOAK_BIN=v2soak API=/api/v2 DB=monitor.db PINGS=monitor
  ETC="/etc/$N"
  DATA="/var/lib/$N"
  BIN="/opt/$N/current/bin"
}
names somnus
# The services of the installed release: somnus-probe took Blackbox's place in
# 2.2.9, so an upgrade or a rollback can change them.
has_somnus_snmp() { [ -f "/etc/systemd/system/$N-snmp.service" ]; }
units() {
  local ask
  [ ! -f /etc/systemd/system/monitor-v2.service ] || names monitor-v2
  [ ! -f /etc/systemd/system/somnus.service ] || names somnus
  ask="$N-probe"
  [ ! -f "/etc/systemd/system/$N-blackbox.service" ] || ask="$N-blackbox"
  UNITS=("$ask" "$N-snmp-exporter" "$N-prometheus" "$N")
  ! has_somnus_snmp || UNITS+=("$N-snmp")
}
units
SIM="$(mktemp -d /tmp/somnus-acc-sim.XXXXXX)"
PIDS=()
# The console is used the way the venue does: by the server's own address,
# not localhost.
LAN_IP="$(ip -4 -o addr show scope global up | awk '$2 !~ /^(docker|br-|veth)/ { sub(/\/.*/, "", $4); print $4; exit }')"
[ -n "$LAN_IP" ] || { printf 'no LAN address on this machine\n' >&2; exit 2; }
WEB="http://${LAN_IP}:8088"
WEB_LOCAL="http://127.0.0.1:8088"

log() { printf '[acceptance] %s\n' "$*"; }
rec() { # rec CHECK OK(0/1) EVIDENCE_JSON
  printf '{"at":"%s","phase":"orchestrator","check":"%s","ok":%s,"evidence":%s}\n' \
    "$(date -u +%FT%TZ)" "$1" "$([ "$2" = 1 ] && echo true || echo false)" "$3" >>"$REPORT"
  if [ "$2" = 1 ]; then log "PASS $1"; else log "FAIL $1 $3"; exit 1; fi
}
jstr() { node -e 'process.stdout.write(JSON.stringify(process.argv[1]))' "$1"; }

cleanup() {
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    log "failure: service state and recent logs"
    for u in "${UNITS[@]}"; do systemctl --no-pager status "$u" 2>&1 | head -15 || true; done
    journalctl --no-pager -n 80 -u "$N*" 2>&1 | tail -80 || true
  fi
  for p in "${PIDS[@]}"; do kill "$p" 2>/dev/null || true; done
  # snmpd saves its state into $SIM while it stops: removing the directory
  # before it is gone fails ("Directory not empty") and turns a passed run red.
  for p in "${PIDS[@]}"; do
    for _ in $(seq 1 50); do kill -0 "$p" 2>/dev/null || break; sleep 0.2; done
    kill -9 "$p" 2>/dev/null || true
    wait "$p" 2>/dev/null || true
  done
  if [ "$CUT" = 1 ]; then
    iptables -D OUTPUT -j SOMNUSACC 2>/dev/null || true
    ip6tables -D OUTPUT -j SOMNUSACC 2>/dev/null || true
  fi
  rm -rf "$SIM"
  exit "$rc"
}
trap cleanup EXIT

drv() { # drv PHASE
  ACC_BASE="$WEB" ACC_PROM=http://127.0.0.1:19090 ACC_WS=acc ACC_ETC="$ETC" ACC_API="$API" \
    ACC_PASSWORD_FILE="${WORK}/admin.pw" ACC_REPORT="$REPORT" ACC_WEB="${repo}/web" ACC_SHOTS="$SHOTS" \
    ACC_FW=127.0.0.1 ACC_FW_COMMUNITY="$FW_COMMUNITY" ACC_CORE=127.0.0.12 ACC_CORE_PORT=1161 ACC_READER="${ACC_READER:-exporter}" \
    runuser -u "$DRV_USER" -- env "HOME=${DRV_HOME}" node "${here}/standalone.mts" "$1"
}

wait_ready() { # every unit active and every endpoint ready
  local u url other left d own=()
  units
  if has_somnus_snmp; then
    own=(http://127.0.0.1:19117/-/healthy)
  elif systemctl is-active --quiet "$N-snmp"; then
    rec "systemd.$N-snmp.gone" 0 '"runs without its release"'
  fi
  # The names of before or after a rename: two of them would fight over the ports.
  if [ "$N" = somnus ]; then other=monitor-v2; else other=somnus; fi
  left="$(systemctl list-units --all --plain --no-legend "$other.service" "$other-*.service" | awk '$2 != "not-found"' || true)"
  for d in opt etc var/lib; do [ ! -e "/$d/$other" ] || left="$left /$d/$other"; done
  ls /etc/systemd/system/"$other"* >/dev/null 2>&1 && left="$left unit files"
  if [ ! -s "$DATA/$DB" ] || [ "$(find "$DATA" -maxdepth 1 \( -name 'monitor.db*' -o -name 'somnus.db*' \) ! -name "$DB*" | wc -l)" != 0 ]; then left="$left databases $(cd "$DATA" && echo ./*.db*)"; fi
  [ -z "$left" ] || rec "names.$other.gone" 0 "$(jstr "$left")"
  for u in "$N-probe" "$N-blackbox"; do
    [ "$u" = "${UNITS[0]}" ] || ! systemctl is-active --quiet "$u" || rec "systemd.${u}.gone" 0 '"runs beside the other one"'
  done
  for u in "${UNITS[@]}"; do
    [ "$(systemctl is-enabled "$u")" = enabled ] || rec "systemd.${u}.enabled" 0 '"not enabled"'
    systemctl is-active --quiet "$u" || { rec "systemd.${u}.active" 0 "$(jstr "$(systemctl is-active "$u" || true)")"; }
  done
  for url in http://127.0.0.1:19115/-/healthy http://127.0.0.1:19116/-/healthy "${own[@]}" http://127.0.0.1:19090/-/ready "${WEB}/readyz"; do
    for _ in $(seq 1 60); do curl -fsS -o /dev/null "$url" && break; sleep 1; done
    curl -fsS -o /dev/null "$url" || rec "ready ${url}" 0 '"not ready"'
  done
}

dense_pings() { # dense_pings CHECK: the dense pings run and reach Prometheus
  local n
  grep -q "^Environment=${PINGS^^}_PING_LISTEN=" "/etc/systemd/system/$N.service" || return 0
  for _ in $(seq 1 90); do
    n="$(curl -fsS http://127.0.0.1:19120/metrics 2>/dev/null | grep -c "^${PINGS}_ping_seconds_total{" || true)"
    if [ "${n:-0}" -gt 0 ] && curl -fsS -G --data-urlencode "query=count(${PINGS}_ping_seconds_total{job=\"${PINGS}-ping\"})" http://127.0.0.1:19090/api/v1/query | grep -q '"value"'; then
      rec "$1" 1 "$(jstr "${n} addresses pinged densely, counters in Prometheus")"
      return 0
    fi
    sleep 1
  done
  rec "$1" 0 "$(jstr "no counters: $(journalctl -u "$N" --no-pager -n 40 | grep -i 'ping' | tail -2)")"
}

# ---------------------------------------------------------------- devices
# Simulated firewall: net-snmp snmpd on 127.0.0.1:161 with a registered
# vendor sysObjectID and an ENTITY-MIB chassis serial (strong identity);
# its lo interface counters are real kernel counters.
FW_COMMUNITY="fw-$(head -c 8 /dev/urandom | od -An -tx1 | tr -d ' \n')"
cat >"${SIM}/snmpd.conf" <<CONF
agentAddress udp:127.0.0.1:161
rocommunity ${FW_COMMUNITY} 127.0.0.0/8
sysName acc-sim-fw
override 1.3.6.1.2.1.1.2.0 object_id 1.3.6.1.4.1.28557.1.65535
override 1.3.6.1.2.1.47.1.1.1.1.2.1 octet_str "Chassis"
override 1.3.6.1.2.1.47.1.1.1.1.4.1 integer 0
override 1.3.6.1.2.1.47.1.1.1.1.5.1 integer 3
override 1.3.6.1.2.1.47.1.1.1.1.6.1 integer -1
override 1.3.6.1.2.1.47.1.1.1.1.7.1 octet_str "1"
override 1.3.6.1.2.1.47.1.1.1.1.11.1 octet_str "ACCFW0000001"
override 1.3.6.1.2.1.47.1.1.1.1.13.1 octet_str "ACC-SIM-FW"
override 1.3.6.1.2.1.47.1.4.1.0 timeticks 0
CONF
chmod 600 "${SIM}/snmpd.conf"
systemctl stop snmpd 2>/dev/null || true
mkdir -p "${SIM}/persist"
SNMP_PERSISTENT_DIR="${SIM}/persist" snmpd -f -C -c "${SIM}/snmpd.conf" -Lf "${WORK}/snmpd.log" -p "${SIM}/snmpd.pid" &
PIDS+=($!)
# Simulated core switch: snmpsim serving the synthetic Cisco stack fixture
# (member serials) on 127.0.0.12:1161.
mkdir -p "${SIM}/data" "${SIM}/cache"
cp "${repo}/fixtures/b1-snmp/synthetic-cisco-stack.snmprec" "${SIM}/data/"
chmod 755 "$SIM"
chown -R nobody "${SIM}/data" "${SIM}/cache"
"$SNMPSIM" --data-dir="${SIM}/data" --cache-dir="${SIM}/cache" --agent-udpv4-endpoint=127.0.0.12:1161 \
  --process-user=nobody --process-group="$(id -gn nobody)" >"${WORK}/snmpsim.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 60); do
  snmpget -v2c -c "$FW_COMMUNITY" -t 1 -r 0 127.0.0.1 1.3.6.1.2.1.47.1.1.1.1.11.1 >/dev/null 2>&1 &&
    snmpget -v2c -c synthetic-cisco-stack -t 1 -r 0 127.0.0.12:1161 1.3.6.1.2.1.1.5.0 >/dev/null 2>&1 && break
  sleep 1
done
snmpget -v2c -c "$FW_COMMUNITY" -t 1 -r 0 127.0.0.1 1.3.6.1.2.1.47.1.1.1.1.11.1 >/dev/null 2>&1 || rec sim.firewall_agent 0 '"no answer"'
snmpget -v2c -c synthetic-cisco-stack -t 1 -r 0 127.0.0.12:1161 1.3.6.1.2.1.1.5.0 >/dev/null 2>&1 || rec sim.core_agent 0 '"no answer"'
rec sim.agents 1 '"snmpd 127.0.0.1:161, snmpsim 127.0.0.12:1161"'

# ---------------------------------------------------------------- offline
# Outbound traffic is rejected for every user except the CI runner user
# (log streaming) and the system resolver; loopback stays open. The install,
# the services and the checks run without Internet access.
if [ "$CUT" = 1 ]; then
  for ipt in iptables ip6tables; do
    "$ipt" -N SOMNUSACC
    "$ipt" -A SOMNUSACC -o lo -j ACCEPT
    "$ipt" -A SOMNUSACC -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
    [ -n "${SUDO_UID:-}" ] && "$ipt" -A SOMNUSACC -m owner --uid-owner "$SUDO_UID" -j ACCEPT
    id -u systemd-resolve >/dev/null 2>&1 && "$ipt" -A SOMNUSACC -m owner --uid-owner systemd-resolve -j ACCEPT
    "$ipt" -A SOMNUSACC -j REJECT
    "$ipt" -I OUTPUT 1 -j SOMNUSACC
  done
  if curl -sS -m 8 -o /dev/null https://github.com 2>/dev/null; then rec offline.root_blocked 0 '"root reached github.com"'; fi
  rec offline.root_blocked 1 '"root cannot reach github.com"'
fi

# ---------------------------------------------------------------- install
X="${WORK}/pkg"
mkdir -p "$X"
tar -xzf "$PKG_TGZ" -C "$X"
PKG="$(find "$X" -mindepth 1 -maxdepth 1 -type d | head -1)"
VERSION="$(sed -n 's/^version=//p' "${PKG}/docs/RELEASE")"
how=()
[ ! -f "${PKG}/deploy/systemd/monitor-v2.service" ] || { names monitor-v2 && how=(--mode standalone); }
bash "${PKG}/deploy/install.sh" "${how[@]}" 2>&1 | tee "${WORK}/install.log"
grep -q "install-done version=${VERSION} \(mode=standalone \)\?schema=.* readiness=verified" "${WORK}/install.log" ||
  rec install.readiness_verified 0 "$(jstr "$(tail -3 "${WORK}/install.log")")"
rec install.readiness_verified 1 "$(jstr "$(grep install-done "${WORK}/install.log")")"
if grep -q '"listen": "127.0.0.1:' "${ETC}/config.json"; then
  # A package from before the LAN default (upgrade-from-release.yml): its address is
  # kept by the upgrade below.
  WEB="http://$(sed -n 's/.*"listen": "\([^"]*\)".*/\1/p' "${ETC}/config.json")"
  WEB_LOCAL="$WEB"
else
  grep -qF "$WEB" "${WORK}/install.log" || rec install.prints_address 0 "$(jstr "$(tail -12 "${WORK}/install.log")")"
  curl -fsS -o /dev/null "${WEB}/readyz" || rec install.lan_address 0 "$(jstr "$LAN_IP")"
  [ "$(curl -s -o /dev/null -w '%{http_code}' "${WEB}${API}/system/audit")" = 401 ] || rec install.lan_needs_sign_in 0 '"not 401"'
  for port in 19090 19115 19116 19117 19120; do
    if curl -s -m 3 -o /dev/null "http://${LAN_IP}:${port}/"; then rec "install.port_${port}_loopback_only" 0 '"reachable on the LAN address"'; fi
  done
  rec install.lan_address 1 "$(jstr "${WEB} answers, and asks for an account beyond watching; 19090/19115/19116/19117/19120 only on loopback")"
fi
if [ "$CUT" = 1 ]; then
  if runuser -u "$ACCOUNT" -- curl -sS -m 8 -o /dev/null https://github.com 2>/dev/null; then rec offline.service_user_blocked 0 '"reachable"'; fi
  rec offline.service_user_blocked 1 '"the service account cannot reach github.com"'
fi
units
for u in "${UNITS[@]}"; do
  [ "$(systemctl is-enabled "$u")" = enabled ] || rec "systemd.${u}.enabled" 0 '"not enabled"'
done
rec systemd.units_enabled 1 "$(jstr "${UNITS[*]}")"
if grep -q '"notifications_enabled"' "${ETC}/config.json"; then
  rec safety.notifications_on_page 0 '"config.json"'
fi
rec safety.notifications_on_page 1 '"config.json has no Feishu switch: the page decides"'
if ! { [ -x "${BIN}/iperf3" ] && "${BIN}/iperf3" --version >/dev/null 2>&1; }; then
  rec install.iperf3_bundled 0 '"missing or not runnable"'
fi
rec install.iperf3_bundled 1 "$(jstr "$("${BIN}/iperf3" --version | head -1)")"

# Operator steps of the manual, then the first admin. The firewall's community
# is typed into the configuration (standalone.mts), so the exporter's own
# auth.yml keeps its placeholder: a scrape that works went through the typed
# one. The core's comes from a file.
printf '%s' synthetic-cisco-stack >"${ETC}/snmp/community-core"
chown "$ACCOUNT:$ACCOUNT" "${ETC}/snmp/community-core"
chmod 600 "${ETC}/snmp/community-core"
head -c 18 /dev/urandom | od -An -tx1 | tr -d ' \n' >"${WORK}/admin.pw"
chmod 644 "${WORK}/admin.pw"
if [[ "$("${BIN}/${MAIN}" 2>&1 || true)" == *first-admin* ]]; then
  runuser -u "$ACCOUNT" -- "${BIN}/${MAIN}" first-admin -config "${ETC}/config.json" -username admin <"${WORK}/admin.pw" >/dev/null
else
  runuser -u "$ACCOUNT" -- "${BIN}/${MAIN}" user-create -config "${ETC}/config.json" -username admin <"${WORK}/admin.pw" >/dev/null
  runuser -u "$ACCOUNT" -- "${BIN}/${MAIN}" user-grant -config "${ETC}/config.json" -username admin -role admin
fi
wait_ready

# ---------------------------------------------------------------- somnus
drv unconfigured
drv configure
drv verify
[ "$BROWSER" = 0 ] || drv browser
# The two SNMP readers are compared during the soak. It takes them minutes to
# agree, so without restarts in between they begin at once.
COMPARED=0
if [ "$RESTARTS" = 0 ] && [ "$SOAK" != 0 ] && has_somnus_snmp; then
  drv compare
  COMPARED=1
fi

# ---------------------------------------------------------------- restart
restarts() {
  systemctl restart "${UNITS[@]}"
  wait_ready
  rec restart.services 1 '"systemctl restart of all units"'
  drv verify
  # Cold start: every unit stopped, then started as boot would (enabled units).
  systemctl stop "${UNITS[@]}"
  for u in "${UNITS[@]}"; do systemctl is-active --quiet "$u" && rec "coldstart.${u}.stopped" 0 '"still active"'; done
  systemctl start "${UNITS[@]}"
  wait_ready
  rec coldstart.services 1 '"stop all, start all"'
  drv verify
}
[ "$RESTARTS" = 0 ] || restarts

# ---------------------------------------------------------------- the probe ends
# Killed, it is back within seconds and nothing else restarts; stopped, what it
# asked is unknown and no device goes down for it.
without_probe() {
  local was pid
  [ "${UNITS[0]}" = "$N-probe" ] || return 0
  was="$(systemctl show -p MainPID --value "$N")"
  for _ in 1 2 3 4 5 6 7 8; do
    systemctl kill -s KILL "$N-probe"
    for _ in $(seq 1 30); do curl -fsS -o /dev/null http://127.0.0.1:19115/-/healthy 2>/dev/null && break; sleep 0.2; done
  done
  curl -fsS -o /dev/null http://127.0.0.1:19115/-/healthy || rec probe.killed_comes_back 0 '"not healthy after eight kills"'
  rec probe.killed_comes_back 1 '"killed eight times in a row"'
  drv verify
  systemctl stop "$N-probe"
  drv probeless
  systemctl start "$N-probe"
  wait_ready
  drv verify
  dense_pings probe.dense_pings_again
  pid="$(systemctl show -p MainPID --value "$N")"
  [ "$pid" = "$was" ] || rec probe.somnus_kept_running 0 "$(jstr "${was} -> ${pid}")"
  rec probe.somnus_kept_running 1 "$(jstr "pid ${pid}")"
}
[ "$RESTARTS" = 0 ] || without_probe

# ---------------------------------------------------------------- soak
if [ "$SOAK" != 0 ]; then
  # A comparison has the devices read again at once, and what that adds is
  # published anew: started before everything has to be steady.
  [ "$COMPARED" = 1 ] || ! has_somnus_snmp || drv compare
  drv steady
  MAINPID="$(systemctl show -p MainPID --value "$N")"
  # Known down in this topology (named, never a blanket allowance): the
  # firewall unit 127.0.0.2 has no agent, and the gateway's SNMP jobs (uptime,
  # CPU and memory, ports) poll 127.0.0.12:161 while the simulated core switch answers
  # on :1161 only.
  EXPECT_DOWN="firewall-snmp/127.0.0.2,infra-fw-ha-snmp/fw-a,infra-fw-watchguard-snmp/fw-a,infra-fw-snmp/fw-a,infra-switch-snmp/fw-a,infra-switch-snmp/core-gw,infra-switch-resources/core-gw,infra-switch-ifmib/core-gw"
  # The soak starts right after a cold start: heap and RSS fill for about
  # four minutes (measured), so the resource baseline is taken after a 5m
  # warm-up; a shorter warm-up reports the fill as growth.
  "${BIN}/${SOAK_BIN}" -mode standalone -expect-down "$EXPECT_DOWN" -url "$WEB_LOCAL" -pid "$MAINPID" -data-dir "$DATA" -workspace acc \
    -username admin -password-file "${WORK}/admin.pw" -prom-url http://127.0.0.1:19090 -config "${ETC}/config.json" \
    -binary-version "$("${BIN}/${MAIN}" version)" -duration "$SOAK" -require "$SOAK" -interval 5s -warmup "$SOAK_WARMUP" \
    -out "${WORK}/soak" 2>&1 | tee "${WORK}/soak.log"
  grep -q '"verdict": *"short_run_passed"' "${WORK}/soak/report.json" || rec soak.short_run 0 "$(jstr "$(head -c 600 "${WORK}/soak/report.json")")"
  rec soak.short_run 1 "$(jstr "$(node -e 'const r=require(process.argv[1]);console.log(JSON.stringify({verdict:r.verdict,samples:r.samples??r.sample_count}))' "${WORK}/soak/report.json")")"
  if has_somnus_snmp; then
    if [ "$SHORT" = 1 ]; then
      drv agreeing
      drv somnus-force
    else
      drv agreed
      drv somnus
    fi
    drv verify
    # In use, it is killed and comes back; the exporter is not missed.
    systemctl stop "$N-snmp-exporter"
    for _ in 1 2 3; do
      systemctl kill -s KILL "$N-snmp"
      for _ in $(seq 1 30); do curl -fsS -o /dev/null http://127.0.0.1:19117/-/healthy 2>/dev/null && break; sleep 0.2; done
    done
    ACC_READER=somnus drv reader
    drv verify
    systemctl start "$N-snmp-exporter"
    # The choice is kept over a restart of everything.
    systemctl restart "${UNITS[@]}"
    wait_ready
    ACC_READER=somnus drv reader
    # Before 2.3.2 it read for Prometheus only.
    [[ "$(curl -fsS http://127.0.0.1:19117/metrics)" != *somnus_snmp_device_reads_total* ]] || drv device-reads
    drv exporter
    drv verify
  fi
fi

# ---------------------------------------------------------------- upgrade / rollback
player_samples() { # how many samples of the players the charts have
  curl -fsS "http://127.0.0.1:19090/api/v1/query" --data-urlencode 'query=count_over_time(probe_success{job="player-ping",workspace_id="acc"}[60m])' |
    node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{const r=JSON.parse(s).data.result;console.log(r.reduce((a,x)=>a+Number(x.value[1]),0))})'
}
history_dir() { sed -n 's|^ReadWritePaths=.*/||p' "/etc/systemd/system/$N-prometheus.service"; }
history_kept() { # history_kept: after a rollback the history is at least that of the upgrade
  local now
  now="$(player_samples)"
  [ "$now" -ge "$floor" ] || rec rollback.tsdb_preserved 0 "$(jstr "before=${before} after-upgrade=${after} after-rollback=${now}")"
  rec rollback.tsdb_preserved 1 "$(jstr "player samples before=${before} after-upgrade=${after} after-rollback=${now}, folder $(history_dir)")"
}
if [ -n "$NEXT_TGZ" ]; then
  old_dir="$(history_dir)"
  before="$(player_samples)"
  NX="${WORK}/next"
  mkdir -p "$NX"
  tar -xzf "$NEXT_TGZ" -C "$NX"
  NPKG="$(find "$NX" -mindepth 1 -maxdepth 1 -type d | head -1)"
  NVERSION="$(sed -n 's/^version=//p' "${NPKG}/docs/RELEASE")"
  old_schema="$(sed -n 's/^schema_version=//p' "${PKG}/docs/RELEASE")"
  new_schema="$(sed -n 's/^schema_version=//p' "${NPKG}/docs/RELEASE")"
  # What the site filled in, the Feishu page included, is the same after
  # every step below.
  drv remember
  if [ "$N" = monitor-v2 ] && [ -f "${NPKG}/deploy/systemd/somnus.service" ]; then
    # The machine goes down while the folders are being renamed: the way back
    # that the installer names brings everything back under the old names.
    if SOMNUS_DEPLOY_KILL_AT=moved_etc bash "${NPKG}/deploy/upgrade.sh" >"${WORK}/cut.log" 2>&1; then rec upgrade.cut_off 0 '"went through"'; fi
    if [ ! -d /opt/somnus ] || [ ! -d /var/lib/monitor-v2 ]; then rec upgrade.cut_off 0 "$(jstr "$(tail -3 "${WORK}/cut.log")")"; fi
    bash "${NPKG}/deploy/rollback.sh" --level program --to "$VERSION" 2>&1 | tee "${WORK}/cut-back.log"
    wait_ready
    [ "$("${BIN}/${MAIN}" version)" = "$VERSION" ] || rec upgrade.cut_off_and_back 0 "$(jstr "$("${BIN}/${MAIN}" version)")"
    drv verify
    drv kept
    [ "$(player_samples)" -ge "$before" ] || rec upgrade.cut_off_and_back 0 '"history lost"'
    rec upgrade.cut_off_and_back 1 "$(jstr "$(tail -1 "${WORK}/cut-back.log")")"
  fi
  bash "${NPKG}/deploy/upgrade.sh" 2>&1 | tee "${WORK}/upgrade.log"
  grep -q "readiness=verified" "${WORK}/upgrade.log" || rec upgrade.readiness_verified 0 "$(jstr "$(tail -3 "${WORK}/upgrade.log")")"
  units
  [ "$("${BIN}/${MAIN}" version)" = "$NVERSION" ] || rec upgrade.version 0 "$(jstr "$("${BIN}/${MAIN}" version)")"
  rec upgrade.real_systemd 1 "$(jstr "${VERSION} -> ${NVERSION}")"
  dense_pings upgrade.dense_pings
  wait_ready
  after="$(player_samples)"
  [ "$after" -ge "$before" ] || rec upgrade.tsdb_preserved 0 "$(jstr "before=${before} after=${after}")"
  rec upgrade.tsdb_preserved 1 "$(jstr "player samples before=${before} after=${after}")"
  # Another folder: the way back shows the history up to the upgrade.
  floor="$after"
  if [ "$(history_dir)" != "$old_dir" ]; then
    floor="$before"
    [ -d "${DATA}/${old_dir}/wal" ] || rec upgrade.old_history_stays 0 "$(jstr "$old_dir")"
    rec upgrade.old_history_stays 1 "$(jstr "${old_dir} beside $(history_dir)")"
  fi
  drv verify
  drv kept
  # somnus-snmp reads from here on, compared or not: what the rollback makes
  # of that. A release without it goes back to the exporter by itself.
  after_rollback=exporter
  if has_somnus_snmp; then
    drv somnus-force
    drv verify
    ! compgen -G "${PKG}/deploy/systemd/*-snmp.service" >/dev/null || after_rollback=somnus
  fi
  if [ "$new_schema" -gt "$old_schema" ]; then
    # The old program cannot read the new database: the plain rollback
    # refuses and changes nothing, the one with the data of the backup works.
    if bash "${NPKG}/deploy/rollback.sh" --level program 2>&1 | tee "${WORK}/rollback.log"; then rec rollback.newer_schema_refused 0 '"accepted"'; fi
    [ "$("${BIN}/${MAIN}" version)" = "$NVERSION" ] || rec rollback.refused_changes_nothing 0 "$(jstr "$("${BIN}/${MAIN}" version)")"
    wait_ready
    rec rollback.newer_schema_refused 1 "$(jstr "$(tail -1 "${WORK}/rollback.log")")"
    backup="$(sed -n 's/.*upgrade-done .* backup=\([^ ]*\).*/\1/p' "${WORK}/upgrade.log" | tail -1)"
    bash "${BIN%/bin}/deploy/rollback.sh" --level data --with-program --backup "$backup" 2>&1 | tee "${WORK}/rollback-data.log"
    units
    grep -q "rollback-done level=data" "${WORK}/rollback-data.log" || rec rollback.data_done 0 "$(jstr "$(tail -3 "${WORK}/rollback-data.log")")"
    [ "$("${BIN}/${MAIN}" version)" = "$VERSION" ] || rec rollback.data_version 0 "$(jstr "$("${BIN}/${MAIN}" version)")"
    wait_ready
    history_kept
    ACC_READER="$after_rollback" drv reader
    drv kept
    rec rollback.data_real_systemd 1 "$(jstr "${NVERSION} -> ${VERSION}, backup=$(basename "$backup")")"
    rec acceptance.complete 1 "$(jstr "version=${VERSION}")"
    exit 0
  fi
  bash "${NPKG}/deploy/rollback.sh" --level program --to "$VERSION" 2>&1 | tee "${WORK}/rollback.log"
  units
  [ "$("${BIN}/${MAIN}" version)" = "$VERSION" ] || rec rollback.version 0 "$(jstr "$("${BIN}/${MAIN}" version)")"
  rec rollback.program_real_systemd 1 "$(jstr "${NVERSION} -> ${VERSION}")"
  wait_ready
  history_kept
  ACC_READER="$after_rollback" drv reader
  drv verify
  drv kept
  # Back to a release with its data: the programs run as the service account,
  # which has to read the configuration snapshot of that release. This comes
  # last: restored data is held until somebody confirms it.
  backup="$(find "${DATA}/backups" -mindepth 1 -maxdepth 1 -type d -name '*Z-*' | sort | tail -1)"
  bash "${NPKG}/deploy/rollback.sh" --level data --with-program --to "$NVERSION" --backup "$backup" 2>&1 | tee "${WORK}/rollback-data.log"
  units
  grep -q "rollback-done level=data" "${WORK}/rollback-data.log" || rec rollback.data_done 0 "$(jstr "$(tail -3 "${WORK}/rollback-data.log")")"
  [ "$("${BIN}/${MAIN}" version)" = "$NVERSION" ] || rec rollback.data_version 0 "$(jstr "$("${BIN}/${MAIN}" version)")"
  wait_ready
  rec rollback.data_real_systemd 1 "$(jstr "${VERSION} -> ${NVERSION}, backup=$(basename "$backup")")"
fi

rec acceptance.complete 1 "$(jstr "version=${VERSION}")"
log "all checks passed; evidence in ${REPORT}"
