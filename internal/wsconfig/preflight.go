package wsconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/dhcp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/iperf"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
)

// Check statuses.
const (
	CheckPass          = "pass"
	CheckFail          = "fail"
	CheckWarn          = "warn"
	CheckNotApplicable = "not_applicable"
)

// PreflightTTL bounds how long a pre-flight result can be applied.
const PreflightTTL = 10 * time.Minute

// Check is one pre-flight result. Reason is a stable code; Params are
// structured, language-neutral arguments (never a secret).
type Check struct {
	ID     string         `json:"id"`
	Status string         `json:"status"`
	Reason string         `json:"reason,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// Impact summarises which runtime modules an apply touches and its risk.
type Impact struct {
	Modules []string `json:"modules"`
	Risk    string   `json:"risk"` // low, medium, high
	Reasons []string `json:"reasons"`
	// Level (RC.4 H2) is the server's classification of the change:
	// display (L1: shown text and order only, no collection, identity,
	// topology or probe target changes), runtime (L2: only the modules
	// listed are reloaded). It is computed from the field diff, never
	// taken from a client.
	Level string `json:"level"`
}

// Impact levels (RC.4 H2). L3 (system: version, ports, components) is
// never a configuration change: it goes through install / upgrade.
const (
	LevelDisplay = "display"
	LevelRuntime = "runtime"
)

// displayOnlyFields are field paths of runtime sections that only change
// what the screens show (RC.4 H2): the seat runtime's team order is the
// stage order of the screens (D-R03 keeps it equal to
// bigscreen.stage_groups), its team size the screens' players per team;
// seats, identities and probe targets do not depend on them, so the players runtime takes it without a new generation
// (players.displayOnly).
var displayOnlyFields = map[string][]string{
	"monitor": {"/monitor/players/team_order", "/monitor/players/team_size"},
}

func underAny(path string, prefixes []string) bool {
	for _, p := range prefixes {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// onlyDisplay reports whether every change of section s is a display-only
// field (a truncated diff is never assumed to be).
func onlyDisplay(d Diff, s string) bool {
	fields, ok := displayOnlyFields[s]
	if !ok || d.Truncated {
		return false
	}
	for _, c := range d.Changes {
		if c.Section == s && !underAny(c.Path, fields) {
			return false
		}
	}
	return true
}

// sectionModules returns the modules a change of section s reloads: only
// the players runtime when every change of the section is display-only,
// else ModuleOf.
func sectionModules(d Diff, s string) []string {
	if onlyDisplay(d, s) {
		return []string{"players"}
	}
	return ModuleOf[s]
}

// LevelOf classifies a diff (RC.4 H2): display when every change is in the
// event basics, the big screen or a display-only field.
func LevelOf(d Diff) string {
	for _, s := range d.Sections {
		if s != "basics" && s != "bigscreen" && !onlyDisplay(d, s) {
			return LevelRuntime
		}
	}
	return LevelDisplay
}

// Result is a pre-flight report. It is bound to the candidate digest, the
// base revision, the lifecycle generation and an evidence digest and
// expires: apply re-checks all four.
type Result struct {
	OK              bool    `json:"ok"`
	Checks          []Check `json:"checks"`
	Errors          int     `json:"errors"`
	Warnings        int     `json:"warnings"`
	CandidateDigest string  `json:"candidate_digest"`
	BaseRevision    int     `json:"base_revision"`
	Generation      int64   `json:"lifecycle_generation"`
	EvidenceDigest  string  `json:"evidence_digest"`
	CheckedAt       string  `json:"checked_at"`
	ExpiresAt       string  `json:"expires_at"`
	Impact          Impact  `json:"impact"`
	Diff            Diff    `json:"diff"`
}

// Other is another Workspace's managed configuration (cross-Workspace
// conflict checks).
type Other struct {
	WorkspaceID string
	Active      bool
	Aggregate   Aggregate
	// Unreadable: the Workspace's active revision could not be read; the
	// pre-flight cannot prove the absence of a conflict and fails.
	Unreadable bool
}

// Claim kinds: another Workspace's hold on an address.
const (
	ClaimDevice = "device" // active management address (inventory)
	ClaimPing   = "ping"   // open Ping target authorization window
	ClaimPlayer = "player" // open player seat binding
	ClaimCustom = "custom" // enabled Custom Ping target or open DNS generation
	ClaimISP    = "isp"    // dynamic ISP inventory line (WAN IP / metric target)
	ClaimConfig = "config" // the other Workspace's applied configuration
	// MaxClaims bounds the claims read per pre-flight; above it the
	// evidence is incomplete and the pre-flight fails.
	MaxClaims = 50000
)

// Holder is one other Workspace's claim on an address.
type Holder struct {
	WorkspaceID string `json:"workspace"`
	Kind        string `json:"kind"`
}

// Evidence is the read-only context a pre-flight checks against: other
// Workspaces (configuration and runtime claims), the inventory's active
// management addresses, this Workspace's dynamic state, and the credential
// environment. Gathering it only reads the database (no network I/O).
type Evidence struct {
	Others []Other
	// DeviceAddresses: active management address -> device id in this
	// Workspace.
	DeviceAddresses map[string]string
	// Claims: address -> runtime claims of other active or disabled
	// Workspaces (management addresses, open Ping windows, open player
	// bindings, enabled Custom targets / open DNS generations, dynamic ISP
	// lines).
	Claims map[string][]Holder
	// Self is the digest of this Workspace's dynamic state a candidate is
	// applied over: Custom Ping revision and DNS generation, open DNS
	// generations, Device/Port and player bindings, open authorization
	// windows, ISP inventory generation and loaded runtime revisions.
	Self string
	// Unavailable lists evidence sources that could not be read; any entry
	// fails the pre-flight (absence of a conflict is not proven).
	Unavailable []string
	Env         collect.Env
}

// Digest hashes the evidence that a candidate's checks depended on.
func (e Evidence) Digest() string {
	h := sha256.New()
	others := append([]Other(nil), e.Others...)
	sort.Slice(others, func(i, j int) bool { return others[i].WorkspaceID < others[j].WorkspaceID })
	for _, o := range others {
		d, _ := Digest(o.Aggregate)
		fmt.Fprintf(h, "o|%s|%v|%v|%s\n", o.WorkspaceID, o.Active, o.Unreadable, d)
	}
	addrs := make([]string, 0, len(e.DeviceAddresses))
	for a := range e.DeviceAddresses {
		addrs = append(addrs, a)
	}
	sort.Strings(addrs)
	for _, a := range addrs {
		fmt.Fprintf(h, "d|%s|%s\n", a, e.DeviceAddresses[a])
	}
	claimed := make([]string, 0, len(e.Claims))
	for a := range e.Claims {
		claimed = append(claimed, a)
	}
	sort.Strings(claimed)
	for _, a := range claimed {
		hs := append([]Holder(nil), e.Claims[a]...)
		sort.Slice(hs, func(i, j int) bool {
			if hs[i].WorkspaceID != hs[j].WorkspaceID {
				return hs[i].WorkspaceID < hs[j].WorkspaceID
			}
			return hs[i].Kind < hs[j].Kind
		})
		for _, x := range hs {
			fmt.Fprintf(h, "c|%s|%s|%s\n", a, x.WorkspaceID, x.Kind)
		}
	}
	fmt.Fprintf(h, "s|%s\n", e.Self)
	un := append([]string(nil), e.Unavailable...)
	sort.Strings(un)
	for _, u := range un {
		fmt.Fprintf(h, "u|%s\n", u)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// AddClaim records a claim (deduplicated).
func (e *Evidence) AddClaim(addr string, h Holder) {
	if addr == "" {
		return
	}
	if e.Claims == nil {
		e.Claims = map[string][]Holder{}
	}
	for _, x := range e.Claims[addr] {
		if x == h {
			return
		}
	}
	e.Claims[addr] = append(e.Claims[addr], h)
}

// Preflight checks cand against base without any side effect: it never
// writes, publishes, probes or reloads anything.
func Preflight(ws string, base Aggregate, baseRevision int, generation int64, cand Aggregate, ev Evidence, now time.Time) Result {
	r := Result{BaseRevision: baseRevision, Generation: generation, CheckedAt: now.UTC().Format(time.RFC3339Nano),
		ExpiresAt: now.Add(PreflightTTL).UTC().Format(time.RFC3339Nano)}
	r.CandidateDigest, _ = Digest(cand)
	r.EvidenceDigest = ev.Digest()
	add := func(id, status, reason string, params map[string]any) {
		r.Checks = append(r.Checks, Check{ID: id, Status: status, Reason: reason, Params: params})
	}
	fail := func(id, reason string, err error) {
		p := map[string]any{}
		if err != nil {
			p["detail"] = sanitize(err.Error())
		}
		add(id, CheckFail, reason, p)
	}
	// VB-11: a credential stored as a bare value (a draft saved before
	// RequireSecretInputs) is never applied.
	for _, p := range PlaintextSecretPaths(cand) {
		add("credentials", CheckFail, ReasonSecretPlaintext, map[string]any{"path": p})
	}

	// Schema and limits.
	if cand.SchemaVersion != SchemaVersion {
		fail("schema", "schema_version_unsupported", nil)
	} else {
		add("schema", CheckPass, "", nil)
	}
	if raw, err := Encode(cand); err != nil || len(raw) > MaxBytes {
		fail("limits", "config_too_large", nil)
	} else {
		add("limits", CheckPass, "", map[string]any{"bytes": len(raw)})
	}

	// Basics.
	if tz := cand.Basics.Timezone; tz != "" {
		if _, err := time.LoadLocation(tz); err != nil || strings.Contains(tz, "..") {
			fail("basics.timezone", "timezone_invalid", nil)
		} else {
			add("basics.timezone", CheckPass, "", nil)
		}
	}
	if len(cand.Basics.EventName) > 128 {
		fail("basics.event_name", "event_name_too_long", nil)
	}

	// Big screen: the event layout (any stage layout, decided on site), the
	// teams' order on that stage (stage_groups: the layout's rows, teams
	// permuted) and its own language.
	bs := cand.Bigscreen
	bsLayout, bsKnown := players.LayoutByID(bs.Layout)
	bsSized := true
	if bsKnown {
		bsLayout, bsSized = bsLayout.WithTeamSize(bs.TeamSize)
	}
	switch {
	case bs.Language != "zh-CN" && bs.Language != "en-US":
		fail("bigscreen.language", "unsupported_language", nil)
	case bs.Layout != "" && !bsKnown:
		add("bigscreen.layout", CheckFail, "stage_layout_unknown", map[string]any{"layout": bs.Layout})
	case bs.TeamSize != 0 && (!bsKnown || !bsSized):
		add("bigscreen.team_size", CheckFail, "team_size_invalid", map[string]any{"layout": bs.Layout, "team_size": bs.TeamSize})
	default:
		if err := checkStageGroups(bs.StageGroups); err != nil {
			fail("bigscreen.stage_groups", "stage_groups_invalid", err)
		} else if bsKnown && len(bs.StageGroups) > 0 {
			if err := bsLayout.CheckRows(bs.StageGroups); err != nil {
				fail("bigscreen.stage_groups", "stage_groups_layout_mismatch", err)
			} else {
				add("bigscreen", CheckPass, "", nil)
			}
		} else {
			add("bigscreen", CheckPass, "", nil)
		}
	}

	// Team display names (RC.4 F): metadata of the team numbers.
	var layoutTeams []int
	if bsKnown {
		layoutTeams = bsLayout.Teams
	}
	if outside, err := CheckTeamNames(bs.TeamNames, layoutTeams); err != nil {
		params := map[string]any{}
		if te, ok := err.(*TeamNameError); ok {
			params["team"], params["detail"] = te.Team, te.Reason
		}
		add("bigscreen.team_names", CheckFail, "team_names_invalid", params)
	} else if len(outside) > 0 {
		sort.Ints(outside)
		add("bigscreen.team_names", CheckWarn, "team_names_outside_layout", map[string]any{"teams": outside})
	}

	// Collection: the collection runtime's own validator; credential
	// references are only checked to exist.
	var collTargets []string
	if cand.Collection != nil {
		var wf collect.WorkspaceFile
		if err := StrictInto(cand.Collection, &wf); err != nil {
			fail("collection", "collection_invalid", err)
		} else {
			wf.ID = ws
			DeriveCollection(&wf, cand.Infra, cand.Monitor)
			w, err := collect.ValidateWorkspace(wf, ev.Env)
			if errors.Is(err, collect.ErrNoCommunity) {
				fail("collection", ReasonCommunityMissing, err)
			} else if err != nil {
				fail("collection", "collection_invalid", err)
			} else {
				add("collection", CheckPass, "", map[string]any{"targets": len(w.Targets)})
				for _, t := range w.Targets {
					collTargets = append(collTargets, t.Address.String())
				}
			}
		}
	} else {
		add("collection", CheckNotApplicable, "section_not_managed", nil)
	}

	// Infrastructure.
	var lineTargets, infraAddrs, playerAddrs []string
	// infraVLANs: business VLANs defined in the managed infra section; with
	// them the module is configured even without schema-1 mappings (VB-10).
	infraVLANs := 0
	if cand.Infra != nil {
		var wf infra.WorkspaceFile
		if err := StrictInto(cand.Infra, &wf); err != nil {
			fail("infra", "infra_invalid", err)
		} else {
			wf.ID = ws
			over := DeriveInfra(&wf, cand.Collection, cand.Monitor, nil)
			if _, err := infra.Validate(wf); err != nil {
				fail("infra", "infra_invalid", err)
			} else {
				add("infra", CheckPass, "", nil)
			}
			if over > 0 {
				add("infra", CheckWarn, ReasonDevicesOverLimit, map[string]any{"over": over, "max": infra.MaxGateways})
			}
			infraAddrs = infraAddresses(wf)
			if wf.Wireless != nil && wf.Wireless.PublishTargets {
				// B2 wireless gate: AP target publication stays off.
				fail("infra.wireless.publish_targets", "ap_publication_gate_closed", nil)
			}
			for _, l := range wf.ISP.Lines {
				if l.MetricTarget != "" {
					lineTargets = append(lineTargets, l.MetricTarget)
				}
			}
			infraVLANs = len(wf.BusinessVLANs)
			if cand.RemoteOB.Enabled && len(cand.RemoteOB.Mappings) == 0 && len(wf.Tunnels) == 0 {
				add("remote_ob", CheckWarn, "remote_ob_unconfigured", nil)
			}
		}
	} else {
		add("infra", CheckNotApplicable, "section_not_managed", nil)
		if cand.RemoteOB.Enabled && len(cand.RemoteOB.Mappings) == 0 {
			add("remote_ob", CheckWarn, "remote_ob_unconfigured", nil)
		}
	}
	if cand.BusinessVLAN.Enabled && len(cand.BusinessVLAN.Mappings) == 0 && infraVLANs == 0 {
		add("business_vlan", CheckWarn, "business_vlan_unconfigured", nil)
	}
	for name, m := range map[string]Module{"remote_ob": cand.RemoteOB, "business_vlan": cand.BusinessVLAN} {
		for _, mp := range m.Mappings {
			if mp.Name == "" || mp.Interface == "" {
				fail(name+".mappings", "mapping_incomplete", nil)
				break
			}
			if _, err := netip.ParseAddr(mp.Target); err != nil {
				fail(name+".mappings", "mapping_target_invalid", nil)
				break
			}
		}
	}

	// Monitoring: Ping targets, thresholds, groups, custom policy / DNS,
	// players (seats, stages, teams) and topology bindings.
	var pingTargets []string
	if cand.Monitor != nil {
		var wf ping.WorkspaceFile
		if err := StrictInto(cand.Monitor, &wf); err != nil {
			fail("monitor", "monitor_invalid", err)
		} else if c, err := validatePings(ws, wf, cand); err != nil {
			fail("monitor", "monitor_invalid", err)
		} else {
			add("monitor.ping", CheckPass, "", map[string]any{"targets": len(c.Targets)})
			for _, t := range c.Targets {
				pingTargets = append(pingTargets, t.Address)
			}
			if pc, err := players.Parse(c.Players); err != nil {
				fail("monitor.players", "players_invalid", err)
			} else {
				add("monitor.players", CheckPass, "", nil)
				// D-R03: with player monitoring on, the seat runtime and the
				// event screen must show the same stage, or seats land in
				// teams the screen does not draw (or draws elsewhere). An
				// unset order on either side is the layout's physical
				// default. A mismatch blocks Apply; the stage editor writes
				// both sides in one draft, so they are applied atomically.
				if pc.Enabled && bs.Layout == "" {
					add("monitor.players.layout", CheckWarn, "players_stage_unset", map[string]any{"players": pc.Layout.ID})
				} else if pc.Enabled && bsKnown {
					want := bs.StageGroups
					if len(want) == 0 {
						want = bsLayout.Groups
					}
					if pc.Layout.ID != bs.Layout || !reflect.DeepEqual(pc.Rows, want) {
						add("monitor.players.layout", CheckFail, "players_stage_mismatch", map[string]any{"bigscreen": bs.Layout, "players": pc.Layout.ID})
					} else if bsSized && pc.Layout.TeamSize != bsLayout.TeamSize {
						add("monitor.players.team_size", CheckFail, "players_team_size_mismatch", map[string]any{"bigscreen": bsLayout.TeamSize, "players": pc.Layout.TeamSize})
					}
				}
				for _, e := range pc.Static {
					playerAddrs = append(playerAddrs, e.Address)
				}
			}
			if _, err := topology.Parse(c.Topology); err != nil {
				fail("monitor.topology", "topology_invalid", err)
			} else {
				add("monitor.topology", CheckPass, "", nil)
			}
		}
	} else {
		add("monitor", CheckNotApplicable, "section_not_managed", nil)
	}

	// Integrations and notifications.
	if in := cand.Integrations.LibreNMS; in.Enabled {
		u, err := url.Parse(in.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			fail("integrations.librenms", "integration_url_invalid", nil)
		}
	}
	if u := cand.Integrations.UniFi; u.Filled() {
		ok := true
		bad := func(reason string) { ok = false; fail("integrations.unifi", reason, nil) }
		if !unifi.ValidURL(u.URL) {
			bad("unifi_url_invalid")
		}
		if u.Username == "" || len(u.Password) == 0 {
			bad("unifi_account_missing")
		}
		wf := infra.WorkspaceFile{ID: ws}
		DeriveWireless(&wf, u, true)
		if _, err := infra.Validate(wf); err != nil {
			bad("unifi_sites_invalid")
		}
		if ok {
			add("integrations.unifi", CheckPass, "", nil)
		}
	}
	// Diagnostics (V2.0-D F01/R08): read on request, validated here.
	d := cand.Diagnostics.DHCP
	if d.Kind != "" {
		codes := dhcp.ValidateConfig(d.Config())
		if len(codes) > 0 {
			for _, c := range codes {
				fail("diagnostics.dhcp", c, nil)
			}
		} else {
			switch d.Kind {
			case dhcp.KindCiscoTelnet:
				if len(d.Password) == 0 {
					add("diagnostics.dhcp", CheckWarn, "dhcp_password_not_set", nil)
				} else {
					add("diagnostics.dhcp", CheckPass, "", nil)
				}
			case dhcp.KindCiscoSSH:
				warns := false
				if len(d.Password) == 0 {
					add("diagnostics.dhcp", CheckWarn, "dhcp_password_not_set", nil)
					warns = true
				}
				if strings.TrimSpace(d.SSHHostKey) == "" {
					add("diagnostics.dhcp", CheckWarn, dhcp.ErrHostKeyUntrusted, nil)
					warns = true
				}
				if d.SSHLegacyAlgorithms {
					add("diagnostics.dhcp", CheckWarn, "dhcp_ssh_legacy_algorithms_enabled", nil)
					warns = true
				}
				if !warns {
					add("diagnostics.dhcp", CheckPass, "", nil)
				}
			default:
				add("diagnostics.dhcp", CheckPass, "", nil)
			}
		}
	}
	if codes := iperf.ValidateSettings(cand.Diagnostics.IPerf); len(codes) > 0 {
		for _, c := range codes {
			fail("diagnostics.iperf", c, nil)
		}
	} else if cand.Diagnostics.IPerf.Enabled && cand.Diagnostics.IPerf.AllowInternal {
		add("diagnostics.iperf", CheckWarn, "iperf_internal_allowed", nil)
	}
	for _, code := range ValidateNotification(cand.Notifications.Feishu) {
		fail("notifications", code, nil)
	}
	bot := cand.Notifications.FeishuBot
	if f := cand.Notifications.Feishu; f.Enabled && len(f.Webhook) == 0 && bot != nil && bot.Enabled {
		add("notifications", CheckPass, "", nil) // the app posts the alerts
	} else if f.Enabled && len(f.Webhook) == 0 {
		fail("notifications", "notify_webhook_not_set", nil)
	} else if f.Enabled && len(f.SignSecret) == 0 {
		add("notifications", CheckWarn, "notify_sign_secret_not_set", nil)
	} else if f.Enabled {
		add("notifications", CheckPass, "", nil)
	}
	if codes := ValidateFeishuBot(cand.Notifications.FeishuBot); len(codes) > 0 {
		for _, c := range codes {
			fail("notifications.feishu_bot", c, nil)
		}
	} else if b := cand.Notifications.FeishuBot; b != nil && b.Enabled {
		add("notifications.feishu_bot", CheckPass, "", nil)
	}

	// Evidence completeness: a source that could not be read never counts
	// as "no conflict" (UNKNOWN fails closed).
	unavailable := append([]string(nil), ev.Unavailable...)
	for _, o := range ev.Others {
		if o.Unreadable {
			unavailable = append(unavailable, "workspace:"+o.WorkspaceID)
		}
	}
	if len(unavailable) > 0 {
		sort.Strings(unavailable)
		add("evidence", CheckFail, "evidence_unavailable", map[string]any{"sources": unavailable})
	}

	// Cross-Workspace conflicts against other active Workspaces: their
	// applied configuration and their runtime claims (inventory, Ping
	// windows, player bindings, Custom Ping, dynamic ISP lines).
	owners := map[string][]Holder{}
	for a, hs := range ev.Claims {
		owners[a] = append(owners[a], hs...)
	}
	for _, o := range ev.Others {
		if !o.Active || o.WorkspaceID == ws || o.Unreadable {
			continue
		}
		for _, a := range configAddresses(o.Aggregate) {
			owners[a] = append(owners[a], Holder{WorkspaceID: o.WorkspaceID, Kind: ClaimConfig})
		}
	}
	exclusive := map[string]bool{ClaimDevice: true, ClaimConfig: true, ClaimPlayer: true, ClaimISP: true}
	crossCheck := func(id, reason, status string, addrs []string, kinds map[string]bool, managed bool) {
		clash := false
		seen := map[string]bool{}
		for _, a := range addrs {
			if seen[a] {
				continue
			}
			seen[a] = true
			for _, h := range owners[a] {
				if h.WorkspaceID == ws || !kinds[h.Kind] {
					continue
				}
				add(id, status, reason, map[string]any{"address": a, "workspace": h.WorkspaceID, "claim": h.Kind})
				clash = true
				break
			}
		}
		if !clash && managed {
			add(id, CheckPass, "", nil)
		}
	}
	crossCheck("cross_workspace.collection", "collection_target_in_other_workspace", CheckFail, collTargets, exclusive, cand.Collection != nil)
	crossCheck("cross_workspace.infra", "infra_address_in_other_workspace", CheckFail, infraAddrs, exclusive, cand.Infra != nil)
	crossCheck("cross_workspace.players", "player_address_in_other_workspace", CheckFail, playerAddrs,
		map[string]bool{ClaimDevice: true, ClaimConfig: true, ClaimPlayer: true}, len(playerAddrs) > 0)
	crossCheck("cross_workspace.ping", "ping_target_claimed_by_other_workspace", CheckWarn, pingTargets,
		map[string]bool{ClaimDevice: true, ClaimPlayer: true, ClaimPing: true, ClaimCustom: true}, len(pingTargets) > 0)

	// Stable identity of bound devices: a WAN line bound to an address
	// that is not an active management address of a known device stays
	// unbound (Unknown) at runtime.
	for _, t := range lineTargets {
		if _, ok := ev.DeviceAddresses[t]; !ok {
			add("identity.bindings", CheckWarn, "binding_device_unknown", map[string]any{"address": t})
		}
	}

	add("prometheus_rules", CheckNotApplicable, "no_generated_rules", nil)

	for _, c := range r.Checks {
		switch c.Status {
		case CheckFail:
			r.Errors++
		case CheckWarn:
			r.Warnings++
		}
	}
	r.OK = r.Errors == 0
	r.Diff, _ = Compute(base, cand)
	r.Impact = impactOf(base, cand, r.Diff)
	return r
}

// validatePings checks the Ping section as the runtime loads it.
func validatePings(ws string, wf ping.WorkspaceFile, cand Aggregate) (ping.Config, error) {
	DerivePings(&wf, cand.Collection, cand.Infra, nil)
	return ping.Validate(ws, wf)
}

// infraAddresses lists the device addresses an infra section binds
// (firewall VIP and units, WAN discovery targets, fixed WAN metric
// targets).
func infraAddresses(wf infra.WorkspaceFile) []string {
	var out []string
	if wf.Firewall != nil {
		if wf.Firewall.VIP != "" {
			out = append(out, wf.Firewall.VIP)
		}
		for _, u := range wf.Firewall.Units {
			out = append(out, u.Address)
		}
	}
	out = append(out, wf.ISP.DiscoveryTargets...)
	for _, l := range wf.ISP.Lines {
		if l.MetricTarget != "" {
			out = append(out, l.MetricTarget)
		}
	}
	return out
}

// configAddresses lists the exclusive addresses another Workspace's
// applied configuration holds: collection targets, infra device addresses
// and static player addresses. An unparsable section contributes nothing
// (it was validated when that revision was applied).
func configAddresses(a Aggregate) []string {
	var out []string
	if a.Collection != nil {
		var wf collect.WorkspaceFile
		if StrictInto(a.Collection, &wf) == nil {
			for _, t := range wf.Targets {
				out = append(out, t.Address)
			}
		}
	}
	if a.Infra != nil {
		var wf infra.WorkspaceFile
		if StrictInto(a.Infra, &wf) == nil {
			out = append(out, infraAddresses(wf)...)
		}
	}
	if a.Monitor != nil {
		var wf ping.WorkspaceFile
		if StrictInto(a.Monitor, &wf) == nil && len(wf.Players) > 0 {
			if pc, err := players.Parse(wf.Players); err == nil {
				for _, e := range pc.Static {
					out = append(out, e.Address)
				}
			}
		}
	}
	return out
}

// StrictInto decodes raw into v, refusing unknown fields and trailing data.
func StrictInto(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data")
	}
	return nil
}

func checkStageGroups(groups [][]int) error {
	if len(groups) > 64 {
		return fmt.Errorf("at most 64 stage groups")
	}
	seen := map[int]bool{}
	for _, g := range groups {
		if len(g) > 64 {
			return fmt.Errorf("at most 64 teams per group")
		}
		for _, t := range g {
			if t < 1 || t > 256 || seen[t] {
				return fmt.Errorf("team numbers must be unique and 1-256")
			}
			seen[t] = true
		}
	}
	return nil
}

// sanitize bounds a validator message; validators never include secrets
// (collection errors name no community), but the text is diagnostic only.
func sanitize(s string) string {
	if len(s) > 240 {
		s = s[:240]
	}
	return s
}

// ModuleOf maps a section to the runtime modules an apply must reload.
var ModuleOf = map[string][]string{
	"collection":    {"collection"},
	"infra":         {"infra"},
	"monitor":       {"ping", "players", "topology"},
	"basics":        {"projection"},
	"bigscreen":     {"projection"},
	"remote_ob":     {"projection"},
	"business_vlan": {"projection"},
	"integrations":  {"infra", "ping"},
	"notifications": {},
	"diagnostics":   {},
}

func impactOf(base, cand Aggregate, d Diff) Impact {
	im := Impact{Modules: modulesOf(d), Reasons: []string{}, Risk: "low", Level: LevelOf(d)}
	for _, c := range d.Changes {
		if c.Op == "removed" && (c.Section == "collection" || c.Section == "monitor" || c.Section == "infra") {
			im.Risk = "high"
			im.Reasons = appendOnce(im.Reasons, "monitoring_removed")
		}
		if c.Secret {
			im.Reasons = appendOnce(im.Reasons, "secret_changed")
		}
	}
	if (base.Collection != nil) != (cand.Collection != nil) || (base.Monitor != nil) != (cand.Monitor != nil) || (base.Infra != nil) != (cand.Infra != nil) {
		im.Risk = "high"
		im.Reasons = appendOnce(im.Reasons, "section_management_changed")
	}
	if im.Risk == "low" && im.Level != LevelDisplay {
		for _, m := range im.Modules {
			if m != "projection" {
				im.Risk = "medium"
				im.Reasons = appendOnce(im.Reasons, "runtime_reload")
				break
			}
		}
	}
	return im
}

func appendOnce(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// Config is the DHCP reader configuration of the source, without its
// secrets (the caller unseals the passwords when it needs them).
func (d DHCPSource) Config() dhcp.Config {
	return dhcp.Config{
		Kind:                d.Kind,
		Address:             d.Address,
		Port:                d.Port,
		URL:                 d.URL,
		Credentials:         dhcp.Credentials{Username: d.Username},
		SSHHostKey:          d.SSHHostKey,
		SSHLegacyAlgorithms: d.SSHLegacyAlgorithms,
		RefreshSeconds:      d.RefreshSeconds,
	}
}
