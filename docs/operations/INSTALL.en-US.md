# Somnus Installation and Operations Manual (English)

[简体中文](INSTALL.zh-CN.md)

This manual covers the offline packages of Somnus (`somnus-<version>-linux-<amd64|arm64>.tar.gz`). The program, its services and directories are called `somnus` (`monitor-v2` up to 2.3.1; the upgrade renames them, see section 8).

## 1. Bundled Components

The package is made for a blank host and needs no Docker. It brings pinned, SHA-256-verified components:

- `somnus` and `somnus-soak` (`CGO_ENABLED=0` static Go binaries with embedded web UI)
- Prometheus `3.17.0` (plus `promtool`, bound to loopback with `--web.enable-lifecycle`)
- `somnus-probe` (pings, TCP and web checks; built from `probe/` in this repository, its service has the one privilege `CAP_NET_RAW`)
- SNMP Exporter `0.26.0` (loads bundled `snmp/upstream.yml`, `snmp/modules.yml`, and `snmp/auth.yml`)
- `somnus-snmp` (Somnus' own SNMP reader; built from `probe/snmp` in this repository, its service has no privileges). Installed beside SNMP Exporter; System Health chooses which one reads, see section 12

## 2. Prerequisites

- Linux `amd64` or `arm64` with `systemd`, `bash`, `sha256sum`, `flock`, `runuser`, `useradd`, and `curl`. `iperf3` is bundled; no system package is needed.
- Zero Internet access needed at install time.
- Web console (`listen`): `0.0.0.0:8088` by default; the venue's computers and big screens open `http://<server IP>:8088`. Watching needs no account; Admin asks for one. When another program holds the port, the installer checks first and stops.
- Prometheus (`127.0.0.1:19090`), somnus-probe (`127.0.0.1:19115`), SNMP Exporter (`127.0.0.1:19116`), somnus-snmp (`127.0.0.1:19117`) and the packet loss counters (`127.0.0.1:19120`) stay on loopback; other computers cannot reach them.
- The console is plain HTTP: anyone able to capture traffic on the same network can read sign-in passwords, sessions, and the SNMP communities and UniFi password typed on the pages. Use it on the venue LAN only, never publish port 8088 to the Internet, and use a VPN for remote access. When the host firewall is on, the port has to be allowed; the installer prints the command and never changes the firewall.

## 3. Verify and Install

```bash
sha256sum -c SHA256SUMS-<version>
tar -xzf somnus-<version>-linux-amd64.tar.gz
cd somnus-<version>

sudo ./deploy/install.sh
```

The installer:

1. Verifies package `SHA256SUMS` and rejects any path traversal.
2. Acquires an exclusive `flock` on `/var/lib/somnus/.deploy.lock` to serialize lifecycle operations.
3. Checks that `prometheus`, `somnus-probe`, `somnus-snmp`, and `snmp_exporter` binaries are present in the package.
4. Creates user `_somnus` and directories `/opt/somnus/releases/<version>`, `/etc/somnus` (0750), and `/var/lib/somnus` (0700).
5. Writes initial configuration files only when missing: `/etc/somnus/config.json` (loopback `prometheus_url: "http://127.0.0.1:19090"`, isolated target dirs under `/var/lib/somnus/targets/{custom,players,infra,snmp,ap}`); installs `ping.json`, `infra.json`, `prometheus/prometheus.yml`, `prometheus/somnus.rules.yml`, and `snmp/{upstream.yml,modules.yml,auth.yml}` (`0600` on `auth.yml`); validates config statically with `promtool check rules/config` and `snmp_exporter --dry-run`.
6. Migrates SQLite offline, runs read-only `somnus schema-check`, installs the 5 systemd units, waits for HTTP readiness, and logs to `/var/lib/somnus/deploy.log`.
7. While no administrator exists, asks on the terminal for the password of `admin` (12+ characters), or generates one on Enter and shows it once; it is written to no file or log. There is no default password.
8. Prints the address to open.

> Note: Fresh installs ship with a placeholder SNMP community (`CHANGE_ME_SNMP_COMMUNITY` in `/etc/somnus/snmp/auth.yml`). Enter the real community on the configuration page. Feishu sends only once "Send to the Feishu group" is ticked there; it is off by default.

First devices:

1. SNMP community: sign in and enter it once under Admin → Switches and servers; inventory and metrics both use it (a firewall with its own gets it under WAN and firewall). It is stored sealed in the configuration, with one copy for the SNMP Exporter (`/var/lib/somnus/snmp/auth.yml`, `0600`); no restart is needed. The file way still works, and what is typed on the page goes first: replace the placeholder community in `/etc/somnus/snmp/auth.yml` with the site value, then run `sudo systemctl restart somnus-snmp-exporter`.
2. Device identity inventory (installs default to `collection_enabled: true` with an empty `/etc/somnus/collection.json`): write each community to its own file (for example `/etc/somnus/snmp/community-core`, owner `_somnus`, mode `0600`) and reference it as `community_file` in the Workspace `collection` section. Devices that need strong identity should declare the `entity` capability (ENTITY-MIB chassis serial). A device first stored with weak evidence (provisional) that later reports a serial goes to human identity review; it is never merged automatically.
3. Sign in and make a new event (only its name). Fill in switches, firewall, lines, servers, UniFi and Feishu on the five pages under Admin and press "Save and apply"; monitoring starts.
4. iPerf3: the package bundles a pinned static `iperf3` (`/opt/somnus/current/bin/iperf3`, already on the service PATH) that works offline.

Common options: `--prefix`, `--etc`, `--data`, `--listen`, `--prom-listen`, `--probe-listen`, `--snmp-listen`, `--somnus-snmp-listen`, `--ping-listen`, `--dry-run`.

An install without a terminal (automation) does not ask for the administrator; add it afterwards either way:

```bash
# Run the installer again; it asks, and changes nothing already installed:
sudo /opt/somnus/current/deploy/install.sh

# Or create it directly (password read from stdin; refused once an administrator exists):
sudo -u _somnus /opt/somnus/current/bin/somnus first-admin -config /etc/somnus/config.json -username admin
```

Changing your own password: press your name at the top right. A forgotten one is set again on the server (read from stdin, at least 12 characters; the account is signed out everywhere):

```bash
sudo -u _somnus /opt/somnus/current/bin/somnus user-password -config /etc/somnus/config.json -username admin
```

Change the console's listen address (restarts `somnus`, keeps everything else):

```bash
sudo /opt/somnus/current/deploy/install.sh --listen 0.0.0.0:8088
```

## 4. Configuration Reference

`/etc/somnus/config.json` rejects unknown fields. Key options:

| Field | Meaning |
| --- | --- |
| `listen` | `IP:port` of the console. New installs use `0.0.0.0:8088` (every address of the server); a single interface address works too. |
| `allowed_hosts` | Empty by default: the console opens by IP address or `localhost` only. To open it by a domain name, list that name and every IP still in use. |
| `secure_cookies` | `false` by default. Set `true` only behind an https reverse proxy; over plain http it makes signing in fail. |
| `notifications_enabled` | Leave it out: each Workspace's Feishu page decides, off by default. `false` is the server's stop switch: nothing is sent whatever the page says (recorded as `suppressed_disabled`), and the Feishu page says so. |
| `internet_probe_targets` | Public `IP:port` list that tells whether the Internet is reachable, default `["223.5.5.5:53", "119.29.29.29:53"]`; Feishu and Lark themselves are always checked too. Only used when notifications are really sent. When none answers for about 15 s the site counts as offline: no cards are sent, and once the line has been stable for 20 s each Workspace gets one card (lost, back, duration, what is still down). Off when Feishu is reached through a proxy; set `[]` to disable. |
| `prometheus_url` | Loopback Prometheus base URL. |
| `ping_infra_target_dir` / `infra_snmp_target_dir` | `file_sd` output directories for infrastructure ICMP and SNMP jobs; they must be disjoint. |
| `infra_ap_target_dir` | Directory of the AP Ping targets, `/var/lib/somnus/targets/ap` by default. The APs are written here once UniFi is filled in on the Wireless page. |
| `ping_enabled` / `infra_enabled` / `collection_enabled` | Collector and evaluator switches, all on after an install. |

### 4.1 Event Display Settings and Fast Apply

The event name, team names and team positions on the screens are display settings, edited under **Admin → Event and players**. They take effect at once after "Save and apply"; no service restarts.

- **Event name**: the Workspace name is the only source (`PATCH /api/workspaces/{ws}`, admins only). The console title, Workspace list, event page and big screens follow; the browser tab always says Somnus. Workspace ID, history, bindings and permissions are unchanged. `basics.event_name` is only used in Feishu notification text.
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
| System (L3) | Upgrade, install directory, listen address/port, components | Section 8 upgrade or service management. |

Display submissions carry `expected_revision` (409 on conflict); a repeated `request_key` returns the same operation. If the service restarts after a submission, the committed revision stays in effect and open pages recover by themselves.

Game servers are added, edited and removed in the servers table of **Admin → Switches and servers** (name + IP). The screen shows the ICMP RTT from the probe to each server, its mean, loss and trend; it is not the game client's own latency.

The player offline grace (default 300 s, 0–3600) is under **Admin → Event and players**; ordinary events leave it unchanged.

### 4.2 WatchGuard Firewalls

Turn SNMP on in the firewall; the console is filled in as for any other firewall, and the make is found out by itself.

1. In Fireware Web UI open **System > SNMP** (in Policy Manager **Setup > SNMP**), choose version **v1/v2c**, enter the community string and save.
2. Add a firewall policy of the packet filter type **SNMP**: From is the address of the monitoring server only (Host IP; remove the default Any-Trusted), To is **Firebox** (remove the default Any-External).
3. FireCluster: give each member its own management IP address (Interface for management IP address). On the page "Internet and firewall" the virtual IP is an interface address the two share, and the units are their management addresses. Keep the monitoring server in the subnet of the management addresses where possible: the backup may not answer other subnets.
4. Choose the interface of an Internet line by its physical name, such as `eth0`.

What is read: CPU (average of one minute), memory (what the system uses as cache is not in use), cluster roles, traffic and link state of the interfaces. When the backup does not answer SNMP, the roles come from the master and the CPU, memory and interfaces of the backup have no data. This has been tested with simulated devices only; with a real one, compare the values with the firewall's own pages first.

To see whether it answers (on the monitoring server, package `snmp`):

```bash
snmpget -v2c -c '<community>' <firewall IP> 1.3.6.1.4.1.3097.6.3.77.0 1.3.6.1.4.1.2021.4.5.0 1.3.6.1.4.1.2021.4.27.0 1.3.6.1.4.1.3097.6.6.1.0
```

In turn: CPU (divide by 100 for percent), total memory (KB), available memory (KB), FireCluster on (1) or off (0).

## 5. Alerts, Feishu Safety Fencing, and Uncertain Deliveries

- Alert categories remain strictly separated: infrastructure, AP ICMP, and AP controller. The AP controller alerts after two minutes without a connection, whatever the seconds on the page say; an AP that goes down meanwhile is still told by its Ping. The APs of the last good read are pinged however long the controller is away, also after a restart of the monitor, until it lists them again. An AP is told once it has been away for 30 seconds without a break, whatever the seconds on the page say: a new channel or new settings take it off for about twenty. A shorter outage shows on the pages and is recorded under Diagnostics, Alerts, without a Feishu card. Channel changes, restarts and firmware upgrades of APs are recorded there too; they come from the AP list that is read regularly, not from the UniFi system log. The recovery card of an outage that was told gives the reason if it is known by then. The outage length on it runs until the AP answered again, without the wait that confirms the recovery. An outage of a new AP that begins within five minutes of its arrival is told only after two minutes: it drops off while the controller sets it up. The pages show it as down all the same. A player offline raises no alert and shows on the event screen only.
- Sustained `sustain` triggers alerts and `recover` clears them; Unknown/Stale never counts as recovery and becomes `withdrawn`.
- **Bounded concurrency & pre-send fencing**: Deliveries use atomic database lease claiming with crash recovery, bounded workers, pre-send Workspace lifecycle state/generation re-checks (`suppressed_lifecycle`), and SHA-256 webhook target fingerprint verification (`suppressed_target_changed`).
- **Sending and sending again**: Every card gets a connection of its own, so a change of the Internet line never leaves one on a dead connection. A card that was not sent (no connection, rate limit) is tried for 10 minutes, and a recovery waits for its outage card. One that was sent but not answered (timeout, reset, restart) is sent again: with the Feishu app it carries the same `uuid` and Feishu shows it once within an hour; a custom bot cannot tell, so it is sent at most twice more, may show twice, and becomes `uncertain` when there is still no answer. Test notifications are not sent again.
- **Bandwidth alerts of a line that is down**: Once the outage of an Internet line is told, its bandwidth alert ends without a "recovered" card. Traffic over the limit after the line is back is a new alert.
- **Several failures together**: device, AP and player cards wait 5 seconds; 5 or more in that time become one summary card, and the same goes for recoveries. ISP line and AP controller cards never wait and are never joined. The event list still records each alert.

## 6. Backups and Deleting an Event

- **Instance backups**: Encrypted and authenticated with `/var/lib/somnus/keys` (`backup-create`, `backup-verify -dir <dir>`, `backup-restore -dir <dir> -target <path>`). Off-host backups must also securely store the `keys` directory.
- **Deleting an event**: under Manage, Events, an Admin disables it, then deletes it and types its name. Its configuration, credentials, devices, alerts and history are purged in the background and cannot be restored; the audit log and the ID stay. Backups made before still hold the data.

## 7. Scrape Profiles

The intervals are in `/etc/somnus/prometheus/prometheus.yml`: gateways of the Internet lines 1 s, every other Ping (APs too) 2 s, SNMP 10 to 600 s. To check and reload them:

```bash
sudo /opt/somnus/current/deploy/scrape-profile.sh plan
sudo /opt/somnus/current/deploy/scrape-profile.sh apply
```

`apply` runs `promtool check rules/config` and triggers Prometheus `/-/reload`.

## 8. Upgrade, Pre-Stop Validation, and Tiered Rollback

Both `upgrade.sh` and `rollback.sh` hold `.deploy.lock`, execute all pre-stop validation **before** calling `systemctl stop`, and probe `/readyz` against `effective_listen` from `config.json`:

```bash
# Run from extracted new release directory:
sudo ./deploy/upgrade.sh
```

1. **Pre-stop check & online backup**: Runs read-only `somnus schema-check` with the new binary (never creating WAL/SHM/DB files), then runs online `backup-create` + `backup-verify`. Failures leave the live service running untouched.
2. Stops unit(s), switches `previous`/`current`, migrates SQLite, refreshes rules, modules and unit files, starts unit(s), and verifies `effective_listen/readyz`.
3. The console address is not changed. To change it in the same step: `sudo ./deploy/upgrade.sh --listen 0.0.0.0:8088`. A failed upgrade or a rollback returns to the old address.
4. From 2.2.8 or earlier, the Blackbox service is stopped and removed and `somnus-probe` takes its place, at the same address and with the same history; a rollback to those releases brings Blackbox back.
5. From 2.2.9 or earlier, the service `somnus-snmp` (somnus-snmp) is added. SNMP Exporter goes on reading until an administrator switches; a rollback to those releases returns to SNMP Exporter by itself.
6. From 2.3.1 or earlier, Prometheus goes from 2.53 to 3.17 and its data to `/var/lib/somnus/prometheus-v3`, with the history up to the upgrade:
   - `/var/lib/somnus/prometheus` stays exactly as it was and is used again after a rollback, so the curves then end at the upgrade and go on from the rollback. Prometheus does not support 2.53 reading what 3.x wrote.
   - Finished blocks are shared (hard links) and only the last hours are copied, which adds seconds to the downtime. Where the data directory is mounted by itself or has no hard links everything is copied: usually a few minutes for 10 GB, as fast as the disk is.
   - The free space is checked before anything stops: there has to be room for the existing history once more. If the copy fails afterwards, the old version is started again.
   - After a rollback and a second upgrade the blocks of both are used; what the new version had not yet written to a block (the last 3 hours or so) is not.
   - The next successful upgrade removes the old folder with the old version. To free it earlier, once no rollback is wanted: `sudo find /var/lib/somnus/prometheus -mindepth 1 -delete` (empty it, keep the folder itself).
7. From 2.3.1 or earlier, everything is renamed to `somnus`, with nothing to move by hand:
   - After the services have stopped, these are renamed, not copied: the folders in `/opt`, `/etc` and `/var/lib`, the 5 services (start at boot and your own settings in `.service.d` go along), the account and its group (now `_somnus`; the number and so the ownership of files stay), the program `bin/somnus`, the database `somnus.db` (was `monitor.db`), the rule file and the target files. The old services are disabled and removed; the two never run together.
   - The settings follow: `ping.json` (was `monitor.json`), the `ping_*` fields of `config.json` (were `monitor_*`) and the environment variables `SOMNUS_*` (were `MONITOR_*`). An old variable set somewhere else is still read.
   - Where the folder in `/var/lib` is a disk of its own, the disk stays mounted where it is and the new name points to it; `/etc/fstab` needs no change.
   - A failure before the new version starts renames everything back by itself. After a power cut, run `rollback.sh` of the new package as the message says; it also undoes a rename that got half way.
   - At the end the upgrade prints the new names, and the files in `/etc` that still say the old one (cron, sudo, logrotate, firewall rules): change those by hand, and your own commands and scripts too.
   - Pages and big screens open during the upgrade go on asking the old address, and the new version answers it; they need no reload. Sign-ins do not go along: the administrator signs in once more.
   - Folders chosen with `--prefix`, `--etc` or `--data` keep their names; go on giving the options.
8. Once the new version works, old files go: `/opt/somnus/releases` keeps the running and the previous version, the backups made by upgrades keep the last 3, and old packages in `/opt/somnus-packages` are removed. Backups made by hand and anything else stay. To go back further, download that version again.

Tiered rollback:

```bash
sudo /opt/somnus/current/deploy/rollback.sh --level program
sudo /opt/somnus/current/deploy/rollback.sh --level data --backup <backup dir> --with-program
```

- `--level program` runs read-only `schema-check` with the target binary **before stopping services** and refuses if active schema exceeds target binary support.
- `--level data` verifies the backup, stages an isolated restore in a sibling temp directory outside `DATA_DIR` on the same filesystem, and runs read-only `schema-check` on the staged copy **before stopping services**. After stopping, it preserves existing `somnus.db*` files inside `/var/lib/somnus/pre-rollback-<timestamp>/` (never deleting them) before promoting the restored DB.
- From 2.3.2 back to 2.3.1 or earlier: the database has changed, so only `--level data --with-program` works. Services, folders and the account get their old names back by themselves. Configuration changed and alerts and logs recorded after the upgrade are not in the restored database (they stay in `pre-rollback-<timestamp>/`), and the curves of that time are not shown. Open pages and big screens reload by themselves.
- Data restored from a backup sends nothing to Feishu at first: it may carry a ticked switch. It sends again after "Start sending" on the Feishu page, also over restarts.

### Disk and clock

- With less than a tenth of the disk free (at least 1, at most 5 GiB) System Health turns yellow and Feishu gets an alert. Prometheus keeps 30 days and at most 10 GB; past that the oldest data goes first.
- When the clock is set back by more than 20 seconds, Prometheus is restarted; by more than 2 minutes, the monitor restarts once as well and corrects the times it has stored. It takes about half a minute. The curves of the time just before may be out of place.
- A clock that ran more than 26 hours fast is not corrected; System Health says so.

## 9. Uninstall

```bash
# Default: removes binaries and all 5 systemd units; preserves data, keys, config:
sudo /opt/somnus/current/deploy/uninstall.sh

# Full purge (requires verified external backup outside DATA_DIR + hostname confirmation; exports .keys first):
sudo /opt/somnus/current/deploy/uninstall.sh --purge-data --backup <external verified backup> --confirm-host "$(hostname)"
```

## 10. Stability Acceptance (`somnus-soak`)

`somnus-soak` is **fail-closed**: missing required evidence, missing auth/Prom credentials for live modes, sampling gaps, DB read errors, or unexpected process restarts yield `incomplete_evidence` or failure with a non-zero exit status.

```bash
SOMNUS_SOAK_PASS='...' /opt/somnus/current/bin/somnus-soak \
  -mode standalone \
  -url http://127.0.0.1:8088 \
  -prom-url http://127.0.0.1:19090 \
  -config /etc/somnus/config.json \
  -data-dir /var/lib/somnus \
  -workspace <WorkspaceID> \
  -username admin \
  -password-env SOMNUS_SOAK_PASS \
  -pid "$(systemctl show -p MainPID --value somnus)" \
  -duration 72h \
  -out <new output dir>
```

Key checks:

- `/proc/<pid>/stat` start-time and cmdline tracking (`pid_restarts`), `max_sample_gap_seconds`, explicit `db_read_errors`;
- Prometheus freshness is judged per target against its own scrape interval (`lastScrape` and `scrapeInterval` from `/api/v1/targets`; more than `-max-prom-stale` (default 30s) beyond its own interval fails, so a 600s SNMP job is not stale at 290s). Any `up=0` target fails unless `-expect-down job/instance,...` names it individually; the report lists `prom_expected_down` and `prom_unexpected_down` separately, and there is no blanket allowance.
- RSS, heap, FD and goroutine growth is judged after `-warmup` (default 10m) by window maxima (the first and last tenth of the post-warm-up samples, reported as `resource_window_samples`), so a GC sawtooth is not read as growth; memory settles about four minutes after a cold start, so never use a shorter warm-up;
- Authenticated `/live`, `/stream` SSE, and Prometheus probes;
- `passed_72h` requires full 72-hour evidence with zero threshold violations; use `-mode self-test` for synthetic smoke tests.

- Verdicts: `passed_72h` (continuous for `-require` ≥ 72h), `short_run_passed` (shorter but with complete evidence; **not** a 72h acceptance), `self_test_passed` (proves the tool only, never an acceptance verdict), `incomplete_evidence`, `failed`, `no_samples`. The last three exit non-zero.
- `/readyz` passing continuously is no acceptance by itself: Prometheus targets with fresh samples, `/live` domains and SSE events are needed as well.

### 10.1 Blank-Machine Full-Chain Acceptance Script

The source tree ships `tools/acceptance/standalone.sh` (the CI `release` job runs it with real systemd on a fresh Ubuntu runner). It runs only on a blank, disposable, isolated host and refuses when `/opt/somnus`, `/etc/somnus` or `/var/lib/somnus` already exists. Steps: install the offline package → cut external network (iptables allows loopback only) → simulate a firewall and core switch with net-snmp and snmpsim → create the admin and a Workspace → configure devices and enable → verify real ICMP, Prometheus scraping and queries, SNMP IF-MIB, device identity, Ping/Players/Infra/WAN/topology/tournament layout, history, SSE and browser pages, and the actual player 2 s / ISP 1 s / Infra 2 s sample intervals → re-verify after a service restart and a cold start → kill the probe (it comes back by itself) and stop it (unknown, no alert) → short `somnus-soak` run → upgrade and program rollback, confirming TSDB sample counts never decrease. Evidence is JSONL (`report.jsonl`); it passes only when the final `acceptance.complete` line has `ok: true`. **Never run it on the company server or a production host.**

## 11. Troubleshooting

- Read-only schema check (creates no WAL/SHM): `/opt/somnus/current/bin/somnus schema-check -config /etc/somnus/config.json`
- Service logs: `journalctl -u somnus -u somnus-prometheus -u somnus-probe -u somnus-snmp-exporter -u somnus-snmp`
- Readiness & recovery: `curl -s http://127.0.0.1:8088/readyz` (if it works on the server but not from other computers, check that the host firewall allows 8088 and that `listen` is not `127.0.0.1`), `somnus recovery-status`, `somnus wal-status`, `/var/lib/somnus/deploy.log`.

## 12. SNMP reader: compare, switch, switch back

From 2.3.0 the package carries two SNMP readers: SNMP Exporter and Somnus' own somnus-snmp. After an upgrade SNMP Exporter goes on reading. Both run; the one not in use sends nothing to the devices.

From 2.3.2 somnus-snmp reads everything: port traffic, CPU, memory and uptime, and also interfaces, serial numbers, transceivers, LLDP/CDP neighbours, MAC and ARP tables, temperatures, fans, power supplies and PoE. Before the switch Somnus itself reads the second part. Comparing, switching and switching back cover all of it together.

Where 2.3.0 or 2.3.1 was switched already, somnus-snmp goes on reading the ports after the upgrade and Somnus itself the rest; the page offers both directions, and one more comparison lets the rest switch too.

Where: sign in, System Health → SNMP reader (administrators only).

1. **Start comparison**: both read every device at the same time; the page counts devices, values and differences. A verdict usually takes 5 to 10 minutes. Monitoring goes on.
2. **Verdict**: "same" means every device was read often enough without a difference. "Differs" lists the device, the metric and both values: do not switch, and pass that list on. A device neither program can read is not a difference; check its SNMP first.
3. **Switch to somnus-snmp**: takes effect within seconds, without a restart, and graphs go on; the two reads around the switch are unevenly spaced, so traffic graphs may read low for about 2 minutes. The same goes for switching back. Allowed directly for 48 hours after an agreeing comparison; without one it can be forced after a warning.
4. **Switch back to SNMP Exporter**: same place, any time, no comparison needed.

Devices answer more requests during a comparison. Requests per device and minute, measured with simulated devices:

| Device | SNMP Exporter only | Both | somnus-snmp only |
| --- | --- | --- | --- |
| Catalyst 9300 stack | 88 | 132 | 46 |
| Catalyst 3850 | 58 | 90 | 30 |
| Catalyst 2960X | 25 | 40 | 13 |
| Catalyst 2960L | 16 | 26 | 9 |
| Catalyst 1000 | 25 | 36 | 11 |
| Hillstone firewall (one unit) | 319 | 388 | 69 |

What Somnus itself reads is not in the table: either program sends the same number of requests for it, so about twice as many during a comparison.

A comparison stops by itself after 24 hours and on a switch, and can be stopped at any time.

somnus-snmp restarts within a second if it fails. While it is stopped, SNMP metrics such as traffic have no new samples, and neighbours, MAC and ARP tables stay as they were last read; no device is reported down. Scope, data format and how values are compared: [probe/snmp/README.md](../../probe/snmp/README.md).
