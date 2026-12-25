# Somnus Installation and Operations Manual (English)

[简体中文](INSTALL.zh-CN.md)

This manual covers V2.0 offline release packages (`somnus-<version>-linux-<amd64|arm64>.tar.gz`). The V1 stack (`librenms+grafana/`) and its company deployment runbook are separate. No V2 script mutates V1 files, the V1 database, or the V1 Auto Delete switches (which remain `true / true / true / false`).

> Release status: **V2.0 RC OWNER ACCEPTANCE PENDING** and **V2.0 PRODUCTION HOLD** remain active until the 72-hour stability qualification and Owner acceptance complete. Do not switch production entry points.

## 1. Deployment Modes and Bundled Components

V2 supports two explicit deployment modes:

- **Standalone (default)**: Self-contained full monitoring stack requiring zero V1 directories or Docker. Release packages bundle pinned, SHA-256-verified binaries and configs:
  - `monitor` and `v2soak` (`CGO_ENABLED=0` static Go binaries with embedded web UI)
  - Prometheus `2.53.1` (plus `promtool`, bound to loopback with `--web.enable-lifecycle` and `--web.enable-admin-api`)
  - Blackbox Exporter `0.25.0` (with systemd `CAP_NET_RAW` ICMP capabilities)
  - SNMP Exporter `0.26.0` (loads bundled `snmp/upstream.yml`, `snmp/modules.yml`, and `snmp/auth.yml`)
- **Shadow (only with `--mode shadow`)**: Parallel read-only observation sharing V1's loopback Prometheus. Writes into V1 directories are strictly forbidden and Standalone exporter units are not installed.

## 2. Prerequisites

- Linux `amd64` or `arm64` with `systemd`, `bash`, `sha256sum`, `flock`, `runuser`, `useradd`, and `curl`. `iperf3` is bundled (installed to `bin/` in both Standalone and Shadow); no system package is needed.
- Zero Internet access needed at install time.
- Web console (`listen`):
  - **Standalone** installs default to `0.0.0.0:8088`: the venue's computers and big screens open `http://<server IP>:8088`, the same port as V1. Watching needs no account; Admin asks for one. V1 still running on the same server would hold the port; the installer checks first and stops.
  - **Shadow** accepts loopback addresses only (default `127.0.0.1:8080`); reach it over an SSH tunnel.
- Prometheus (`127.0.0.1:19090`), Blackbox (`127.0.0.1:19115`) SNMP Exporter (`127.0.0.1:19116`) and the counters of the monitor's own pings (`127.0.0.1:19120`, Standalone only) stay on loopback; other computers cannot reach them.
- The console is plain HTTP: anyone able to capture traffic on the same network can read sign-in passwords, sessions, and the SNMP communities and UniFi password typed on the pages. Use it on the venue LAN only, never publish port 8088 to the Internet, and use a VPN for remote access. When the host firewall is on, the port has to be allowed; the installer prints the command and never changes the firewall.

### 2.1 Shadow Cross-Server Read-Only Access

When V1 and V2 run on different servers, **never** expose the V1 Prometheus port to the venue LAN or the Internet. `prometheus_url` is restricted in code to loopback addresses (a non-loopback value is rejected at startup). After approval, use a restricted SSH local forward:

1. On the V1 host, create a dedicated account without a shell (for example `v2-reader`) whose `~/.ssh/authorized_keys` holds only the V2 host's dedicated key, restricted:
   ```text
   restrict,port-forwarding,permitopen="127.0.0.1:9090",command="/bin/false" ssh-ed25519 AAAA... monitor-v2-shadow
   ```
   `restrict` disables PTY, agent/X11 forwarding and remote commands; `permitopen` allows forwarding only to V1's loopback Prometheus.
2. On the V2 host, open the loopback forward (operators supervise it with systemd or autossh; the Agent does not deploy it):
   ```bash
   ssh -N -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -L 127.0.0.1:19190:127.0.0.1:9090 v2-reader@<V1-host>
   ```
3. Set `"prometheus_url": "http://127.0.0.1:19190"` in the V2 `config.json`. V2 calls only the semantically read-only query APIs on this source (`/api/v1/query`, `/api/v1/query_range`, sent as form POSTs that do not change Prometheus state). In Shadow mode V2 never calls `/-/reload`; archives refuse with `tsdb_shared_scope_unprovable` before any `/api/v1/admin/*` call; and V2 never writes V1 target directories.
4. Extra collection (SNMP/ICMP for devices V1 does not cover) needs written approval of the device scope and frequency budget first, then follows section 7. V2 does not repeat SNMP walks V1 already performs.

## 3. Verify and Install

```bash
sha256sum -c SHA256SUMS-<version>
tar -xzf somnus-<version>-linux-amd64.tar.gz
cd somnus-<version>

# Standalone full stack (recommended on fresh hosts):
sudo ./deploy/install.sh

# Shadow parallel observer mode:
# sudo ./deploy/install.sh --mode shadow
```

The installer:

1. Verifies package `SHA256SUMS` and rejects any path traversal.
2. Acquires an exclusive `flock` on `/var/lib/monitor-v2/.deploy.lock` to serialize lifecycle operations.
3. In Standalone mode, enforces that `prometheus`, `blackbox_exporter`, and `snmp_exporter` binaries are present in the package.
4. Creates user `monitor-v2` and directories `/opt/monitor-v2/releases/<version>`, `/etc/monitor-v2` (0750), and `/var/lib/monitor-v2` (0700).
5. Writes initial configuration files only when missing:
   - **Standalone**: `/etc/monitor-v2/config.json` (`deploy_mode: "standalone"`, `shadow_mode: false`, loopback `prometheus_url: "http://127.0.0.1:19090"`, isolated target dirs under `/var/lib/monitor-v2/targets/{custom,players,infra,snmp,ap}`); installs `monitor.json`, `infra.json`, `prometheus/prometheus.yml`, `prometheus/monitor-v2.rules.yml`, `blackbox/config.yml`, and `snmp/{upstream.yml,modules.yml,auth.yml}` (`0600` on `auth.yml`); validates config statically with `promtool check rules/config`, `blackbox_exporter --config.check`, and `snmp_exporter --dry-run`.
   - **Shadow**: `/etc/monitor-v2/config.json` (`deploy_mode: "shadow"`, `shadow_mode: true`) and `/etc/monitor-v2/v2-scrape.env`.
6. Migrates SQLite offline, runs read-only `monitor schema-check`, installs systemd unit(s) (4 units in Standalone), waits for HTTP readiness, and logs to `/var/lib/monitor-v2/deploy.log`.
7. While no administrator exists, asks on the terminal for the password of `admin` (12+ characters), or generates one on Enter and shows it once; it is written to no file or log. There is no default password.
8. Prints the address to open.

> Note: Fresh Standalone installs ship with a placeholder SNMP community (`CHANGE_ME_SNMP_COMMUNITY` in `/etc/monitor-v2/snmp/auth.yml`). Enter the real community on the configuration page. Feishu sends only once "Send to the Feishu group" is ticked there; it is off by default.

First device onboarding in Standalone (no production cutover approval is needed; 2 s sampling takes effect immediately):

1. SNMP community: sign in and enter it once under Admin → Switches and servers; inventory and metrics both use it (a firewall with its own gets it under WAN and firewall). It is stored sealed in the configuration, with one copy for the SNMP Exporter (`/var/lib/monitor-v2/snmp/auth.yml`, `0600`); no restart is needed. The file way still works, and what is typed on the page goes first: replace the placeholder community in `/etc/monitor-v2/snmp/auth.yml` with the site value, then run `sudo systemctl restart monitor-v2-snmp-exporter`.
2. Device identity inventory (B1 collection; installs default to `collection_enabled: true` with an empty `/etc/monitor-v2/collection.json`): write each community to its own file (for example `/etc/monitor-v2/snmp/community-core`, owner `monitor-v2`, mode `0600`) and reference it as `community_file` in the Workspace `collection` section. Devices that need strong identity should declare the `entity` capability (ENTITY-MIB chassis serial). A device first stored with weak evidence (provisional) that later reports a serial goes to human identity review; it is never merged automatically.
3. Sign in and make a new event (only its name). Fill in switches, firewall, lines, servers, UniFi and Feishu on the five pages under Admin and press "Save and apply"; monitoring starts.
4. iPerf3: the package bundles a pinned static `iperf3` (`/opt/monitor-v2/current/bin/iperf3`, already on the service PATH) that works offline.

Common options: `--mode standalone|shadow`, `--prefix`, `--etc`, `--data`, `--listen`, `--prom-listen`, `--blackbox-listen`, `--snmp-listen`, `--ping-listen`, `--dry-run`.

An install without a terminal (automation) does not ask for the administrator; add it afterwards either way:

```bash
# Run the installer again; it asks, and changes nothing already installed:
sudo /opt/monitor-v2/current/deploy/install.sh --mode standalone

# Or create it directly (password read from stdin; refused once an administrator exists):
sudo -u monitor-v2 /opt/monitor-v2/current/bin/monitor first-admin -config /etc/monitor-v2/config.json -username admin
```

Changing your own password: press your name at the top right. A forgotten one is set again on the server (read from stdin, at least 12 characters; the account is signed out everywhere):

```bash
sudo -u monitor-v2 /opt/monitor-v2/current/bin/monitor user-password -config /etc/monitor-v2/config.json -username admin
```

Change the console's listen address (restarts `monitor-v2`, keeps everything else):

```bash
sudo /opt/monitor-v2/current/deploy/install.sh --mode standalone --listen 0.0.0.0:8088
```

## 4. Configuration Reference

`/etc/monitor-v2/config.json` rejects unknown fields. Key options:

| Field | Meaning |
| --- | --- |
| `listen` | `IP:port` of the console. Standalone installs use `0.0.0.0:8088` (every address of the server); a single interface address works too. Shadow accepts loopback addresses only and refuses to start otherwise. |
| `allowed_hosts` | Empty by default: the console opens by IP address or `localhost` only. To open it by a domain name, list that name and every IP still in use. |
| `secure_cookies` | `false` by default. Set `true` only behind an https reverse proxy; over plain http it makes signing in fail. |
| `deploy_mode` | `"shadow"` or `"standalone"`. Must align with `shadow_mode` (`shadow` requires `shadow_mode: true`; `standalone` requires `shadow_mode: false`). |
| `shadow_mode` | Hard shadow ban: deliveries record as `suppressed_shadow`, no external Feishu HTTP traffic leaves the process, V1 directories are rejected, and Standalone target dirs stay disabled. |
| `notifications_enabled` | Leave it out: each Workspace's Feishu page decides, off by default. `false` is the server's stop switch: nothing is sent whatever the page says (recorded as `suppressed_disabled`), and the Feishu page says so. |
| `internet_probe_targets` | Public `IP:port` list that tells whether the Internet is reachable, default `["223.5.5.5:53", "119.29.29.29:53"]`; Feishu and Lark themselves are always checked too. Only used when notifications are really sent. When none answers for about 15 s the site counts as offline: no cards are sent, and once the line has been stable for 20 s each Workspace gets one card (lost, back, duration, what is still down). Off when Feishu is reached through a proxy; set `[]` to disable. |
| `prometheus_url` | Loopback Prometheus base URL. |
| `monitor_infra_target_dir` / `infra_snmp_target_dir` | Standalone `file_sd` output directories for infrastructure ICMP and SNMP jobs (must be disjoint and non-V1). |
| `infra_ap_target_dir` | Directory of the AP Ping targets, `/var/lib/monitor-v2/targets/ap` by default. The APs are written here once UniFi is filled in on the Wireless page; keep unset in Shadow mode. |
| `monitor_enabled` / `infra_enabled` / `collection_enabled` | Collector/evaluator toggles. |

### 4.1 Event Display Settings and Fast Apply (RC.4)

The event name, team names and team positions on the screens are display settings, edited under **Admin → Event and players**. They take effect at once after "Save and apply"; no service restarts.

- **Event name**: the Workspace name is the only source (`PATCH /api/v2/workspaces/{ws}`, admins only). The console title, Workspace list, event page and big screens follow; the browser tab always says Somnus. Workspace ID, history, bindings and permissions are unchanged. `basics.event_name` is only used in Feishu notification text.
- **Team names**: display metadata mapped to the fixed numeric team ID. Without a name the screen shows `TEAM 01` and so on. Names never take part in player identity, collection labels or history; renaming never reassigns seats or addresses.
  - Typed on the position itself; clearing it brings the default title back.
  - Bulk import: one `number,name` per line, two Excel columns pasted (tab separated), or a UTF-8 CSV file (≤64 KB). Leading zeros are accepted (`02` is team 2); the number must belong to the current layout.
  - Unknown, duplicate or out-of-range numbers, empty names, names over 48 characters, control characters and names starting with `= + - @` are reported per line; any error writes nothing. An import only replaces the numbers it lists.
- **Physical order**: moves team numbers on the screen. It must cover every team of the layout once; the layout default can be restored. Order and names are independent.

The server decides the level from the change itself, never from the client:

| Level | Content | How it applies |
| --- | --- | --- |
| Display (L1) | Event name, team names, positions within the same layout, screen language | No runtime restarts. Open screens update by live push (about 1 s measured). No target file rewrite, no SSE interruption. |
| Business (L2) | Layout changes of team count or seat range, ISP, game servers, player ranges, VLAN, targets | Only the affected runtime modules are updated (game servers touch the infra module only), usually within seconds. |
| System (L3) | Upgrade, install directory, listen address/port, components | Section 9 upgrade or service management. |

Display submissions carry `expected_revision` (409 on conflict); a repeated `request_key` returns the same operation. If the service restarts after a submission, the committed revision stays in effect and open pages recover by themselves.

Game servers are added, edited and removed in the servers table of **Admin → Switches and servers** (name + IP). The screen shows the ICMP RTT from the probe to each server, its mean, loss and trend; it is not the game client's own latency.

The player offline grace (default 300 s, 0–3600) is under **Admin → Event and players**; ordinary events leave it unchanged.

## 5. Alerts, Feishu Safety Fencing, and Uncertain Deliveries

- Alert categories remain strictly separated: infrastructure, AP ICMP, and AP controller. The AP controller alerts after two minutes without a connection, whatever the seconds on the page say; an AP that goes down meanwhile is still told by its Ping. The APs of the last good read are pinged however long the controller is away, also after a restart of the monitor, until it lists them again. An AP is told once it has been away for 30 seconds without a break, whatever the seconds on the page say: a new channel or new settings take it off for about twenty. A shorter outage shows on the pages and is recorded under Diagnostics, Alerts, without a Feishu card. Channel changes, restarts and firmware upgrades of APs are recorded there too; they come from the AP list that is read every five seconds, not from the UniFi system log. The recovery card of an outage that was told gives the reason if it is known by then. The outage length on it runs until the AP answered again, without the wait that confirms the recovery. An outage of a new AP that begins within five minutes of its arrival is told only after two minutes: it drops off while the controller sets it up. The pages show it as down all the same. A player offline raises no alert and shows on the event screen only.
- Sustained `sustain` triggers alerts and `recover` clears them; Unknown/Stale never counts as recovery and becomes `withdrawn`.
- **Bounded concurrency & pre-send fencing**: Deliveries use atomic database lease claiming with crash recovery, bounded workers, pre-send Workspace lifecycle state/generation re-checks (`suppressed_lifecycle`), and SHA-256 webhook target fingerprint verification (`suppressed_target_changed`).
- **Sending and sending again**: Every card gets a connection of its own, so a change of the Internet line never leaves one on a dead connection. A card that was not sent (no connection, rate limit) is tried for 10 minutes, and a recovery waits for its outage card. One that was sent but not answered (timeout, reset, restart) is sent again: with the Feishu app it carries the same `uuid` and Feishu shows it once within an hour; a custom bot cannot tell, so it is sent at most twice more, may show twice, and becomes `uncertain` when there is still no answer. Test notifications are not sent again.
- **Bandwidth alerts of a line that is down**: Once the outage of an Internet line is told, its bandwidth alert ends without a "recovered" card. Traffic over the limit after the line is back is a new alert.
- **Several failures together**: device, AP and player cards wait 5 seconds; 5 or more in that time become one summary card, and the same goes for recoveries. ISP line and AP controller cards never wait and are never joined. The event list still records each alert.

## 6. Backup, Complete vs Partial Archives, and Delete Eligibility

- **Instance backups**: Encrypted and authenticated with `/var/lib/monitor-v2/keys` (`backup-create`, `backup-verify -dir <dir>`, `backup-restore -dir <dir> -target <path>`). Off-host backups must also securely store the `keys` directory.
- **Single-Workspace archives (non-active Workspaces only)**:
  - **Complete Archive (Standalone)**: Pass `-prom-data-dir /var/lib/monitor-v2/prometheus` (and optionally `-require-complete`) to capture single-Workspace isolated TSDB blocks via Prometheus `/api/v1/admin/tsdb/snapshot` alongside encrypted SQLite rows (`completeness: complete`, `metrics_included: 1`, `tsdb.tar.gz.enc` + `SHA256SUMS`). Use `archive-restore-drill -id <ID> -target <path> -prom-bin /opt/monitor-v2/current/bin/prometheus` to verify restored PromQL queries against real Prometheus.
  - **Partial Archive (Shadow / shared TSDB)**: Records `completeness: partial`, `metrics_included: 0` when shared V1/Prometheus time series cannot be isolated to one Workspace.
- **Strict `DeleteEligibility`**: Deleting history stays blocked (`archive_partial`, `archive_missing`, `archive_unverified`, `archive_drill_missing`, `archive_stale_generation`, etc.) until a complete verified archive for the current lifecycle generation passes its restore drill. V2 never auto-deletes history.

## 7. Scrape Profiles

- **Standalone**: Owns `/etc/monitor-v2/prometheus/prometheus.yml` directly (ISP 1s, infra/custom/player Ping 2s, AP 5s, SNMP 10s–600s) without `--v1-dir` or Docker:
  ```bash
  sudo /opt/monitor-v2/current/deploy/scrape-profile.sh plan
  sudo /opt/monitor-v2/current/deploy/scrape-profile.sh apply
  ```
  `apply` runs `promtool check rules/config` and triggers Prometheus `/-/reload`. `revert` applies only to V1 overrides and is rejected in Standalone mode.
- **Shadow**: Keeps `--v1-dir <V1 dir>` `plan` / `apply --confirm-cutover` (requiring `shadow_mode: false`) / `revert`.

## 8. Upgrade, Pre-Stop Validation, and Tiered Rollback

Both `upgrade.sh` and `rollback.sh` hold `.deploy.lock`, execute all pre-stop validation **before** calling `systemctl stop`, and probe `/readyz` against `effective_listen` from `config.json`:

```bash
# Run from extracted new release directory:
sudo ./deploy/upgrade.sh
```

1. **Pre-stop check & online backup**: Runs read-only `monitor schema-check` with the new binary (never creating WAL/SHM/DB files), then runs online `backup-create` + `backup-verify`. Failures leave the live service running untouched.
2. Stops unit(s), switches `previous`/`current`, migrates SQLite, refreshes Standalone rules/modules + unit files, starts unit(s), and verifies `effective_listen/readyz`.
3. The console address is not changed: an installation that only the server itself could open stays that way, and the upgrade prints the command that opens it. Or change it in the same step: `sudo ./deploy/upgrade.sh --listen 0.0.0.0:8088`. A failed upgrade or a rollback returns to the old release's address.

Tiered rollback:

```bash
sudo /opt/monitor-v2/current/deploy/rollback.sh --level program
sudo /opt/monitor-v2/current/deploy/rollback.sh --level data --backup <backup dir> --with-program
```

- `--level program` runs read-only `schema-check` with the target binary **before stopping services** and refuses if active schema exceeds target binary support.
- `--level data` verifies the backup, stages an isolated restore in a sibling temp directory outside `DATA_DIR` on the same filesystem, and runs read-only `schema-check` on the staged copy **before stopping services**. After stopping, it preserves existing `monitor.db*` files inside `/var/lib/monitor-v2/pre-rollback-<timestamp>/` (never deleting them) before promoting the restored DB.
- Data restored from a backup sends nothing to Feishu at first: it may carry a ticked switch. It sends again after "Start sending" on the Feishu page, also over restarts.

## 9. Uninstall

```bash
# Default: removes binaries and all 4 systemd units; preserves data, keys, config, archives:
sudo /opt/monitor-v2/current/deploy/uninstall.sh

# Full purge (requires verified external backup outside DATA_DIR + hostname confirmation; exports .keys first):
sudo /opt/monitor-v2/current/deploy/uninstall.sh --purge-data --backup <external verified backup> --confirm-host "$(hostname)"
```

## 10. Stability Acceptance (`v2soak`)

`v2soak` is **fail-closed**: missing required evidence, missing auth/Prom credentials for live modes, sampling gaps, DB read errors, or unexpected process restarts yield `incomplete_evidence` or failure with a non-zero exit status.

```bash
MONITOR_SOAK_PASS='...' /opt/monitor-v2/current/bin/v2soak \
  -mode standalone \
  -url http://127.0.0.1:8088 \
  -prom-url http://127.0.0.1:19090 \
  -config /etc/monitor-v2/config.json \
  -data-dir /var/lib/monitor-v2 \
  -workspace <WorkspaceID> \
  -username admin \
  -password-env MONITOR_SOAK_PASS \
  -pid "$(systemctl show -p MainPID --value monitor-v2)" \
  -duration 72h \
  -out <new output dir>
```

Key checks:

- `/proc/<pid>/stat` start-time and cmdline tracking (`pid_restarts`), `max_sample_gap_seconds`, explicit `db_read_errors`;
- Prometheus freshness is judged per target against its own scrape interval (`lastScrape` and `scrapeInterval` from `/api/v1/targets`; more than `-max-prom-stale` (default 30s) beyond its own interval fails, so a 600s SNMP job is not stale at 290s). Any `up=0` target fails unless `-expect-down job/instance,...` names it individually; the report lists `prom_expected_down` and `prom_unexpected_down` separately, and there is no blanket allowance.
- RSS, heap, FD and goroutine growth is judged after `-warmup` (default 10m) by window maxima (the first and last tenth of the post-warm-up samples, reported as `resource_window_samples`), so a GC sawtooth is not read as growth; memory settles about four minutes after a cold start, so never use a shorter warm-up;
- Authenticated `/live`, `/stream` SSE, and Prometheus probes (plus `-v1-parity-file` verification in `-mode shadow`);
- `passed_72h` requires full 72-hour evidence with zero threshold or shadow violations; use `-mode self-test` for synthetic smoke tests.

- Verdicts: `passed_72h` (standalone/shadow only, continuous for `-require` ≥ 72h), `short_run_passed` (shorter but with complete evidence; **not** a 72h acceptance), `self_test_passed` (proves the tool only, never an acceptance verdict), `incomplete_evidence`, `failed`, `no_samples`. The last three exit non-zero.
- An idle `/readyz` passing continuously is not a shadow acceptance: standalone needs Prometheus targets with fresh samples, `/live` domains and SSE events; shadow additionally needs `-v1-parity-file` semantic comparison input and proof of zero outbound sends.

### 11.1 Blank-Machine Full-Chain Acceptance Script

The source tree ships `tools/v2/acceptance/standalone.sh` (the CI `release` job runs it with real systemd on a fresh Ubuntu runner). It runs only on a blank, disposable, isolated host and refuses when `/opt/monitor-v2`, `/etc/monitor-v2` or `/var/lib/monitor-v2` already exists. Steps: install the offline package → cut external network (iptables allows loopback only) → simulate a firewall and core switch with net-snmp and snmpsim → create the admin and a Workspace → configure devices and enable → verify real Blackbox ICMP, Prometheus scraping and queries, SNMP IF-MIB, device identity, Ping/Players/Infra/WAN/topology/tournament layout, history, SSE and browser pages, and the actual player 2 s / ISP 1 s / Infra 2 s sample intervals → re-verify after a service restart and a cold start → short `v2soak` run → upgrade and program rollback, confirming TSDB sample counts never decrease. Evidence is JSONL (`report.jsonl`); it passes only when the final `acceptance.complete` line has `ok: true`. **Never run it on the company server or a production host.**

## 11. Troubleshooting

- Read-only schema check (creates no WAL/SHM): `/opt/monitor-v2/current/bin/monitor schema-check -config /etc/monitor-v2/config.json`
- Service logs: `journalctl -u monitor-v2 -u monitor-v2-prometheus -u monitor-v2-blackbox -u monitor-v2-snmp-exporter`
- Readiness & recovery: `curl -s http://127.0.0.1:8088/readyz` (Shadow: `8080`; if it works on the server but not from other computers, check that the host firewall allows 8088 and that `listen` is not `127.0.0.1`), `monitor recovery-status`, `monitor wal-status`, `/var/lib/monitor-v2/deploy.log`.
