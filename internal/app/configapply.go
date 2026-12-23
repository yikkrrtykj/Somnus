package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/backupkey"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/v1import"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// V2.0-C C4: the runtimes take each Workspace's configuration from two
// sources. A Workspace whose active revision manages a section (schema 2,
// non-null section) runs that section from the database; the runtime files
// stay authoritative for every other Workspace and section. A managed
// section that the runtime rejects keeps that Workspace's previously applied
// entry (never a partial plan), and the module reports the failure for the
// revision so the apply operation can recover it.

// keyringSealer seals configuration secrets with a key derived from the
// instance keyring per Workspace (salt) and purpose. Secrets sealed under
// a since-revoked backup key still open (revocation is about trusting
// backups, not about live device credentials); this is logged once so the
// operator can enter the secret again, which seals it under the active key.
type keyringSealer struct {
	k   *backupkey.Keyring
	log *slog.Logger
}

// revokedSecretWarned keeps the warning to once per Workspace and key id.
var revokedSecretWarned sync.Map

func (a *App) sealer() keyringSealer { return keyringSealer{a.Keys, a.Logger} }

func (s keyringSealer) KeyID() string { return s.k.ActiveID() }
func (s keyringSealer) Key(kid, ws string) ([]byte, error) {
	key, revoked, err := s.k.DeriveOpenKey(kid, []byte(ws), "monitor-v2 config secret")
	if err == nil && revoked && s.log != nil {
		if _, seen := revokedSecretWarned.LoadOrStore(ws+"\x00"+kid, true); !seen {
			s.log.Warn("configuration secret is sealed under a revoked backup key; enter it again to re-seal it under the active key",
				"workspace", ws, "key_id", kid)
		}
	}
	return key, err
}

// lastApplied keeps, per module, the entries each Workspace last ran with
// (the fallback when a managed section is rejected at load time).
type lastApplied struct {
	collection map[string]collect.Workspace
	infra      map[string]infra.Config
	monitor    map[string]ping.Config
	// File plans that parsed last (a file that stops parsing keeps them).
	collectionFile *collect.Plan
	infraFile      *infra.Plan
	monitorFile    []ping.Config
	// foundPing are the Workspaces that are in the monitor plan only for
	// their found switches (discovery.go).
	foundPing map[string]bool
}

// managedConfigs reads the managed sections. A read failure is never "not
// managed" (C-R03): the caller keeps every current runtime plan and marks
// the modules' loaded Workspaces managed_read_failed, so no managed
// Workspace silently falls back to its file entry.
func (a *App) managedConfigs(ctx context.Context, modules ...string) (map[string]wsconfig.Managed, bool) {
	m, err := wsconfig.ManagedConfigs(ctx, a.Store.Reader())
	if err != nil {
		a.Logger.Warn("managed configuration unreadable; keeping the current runtime plans", "error", err.Error())
		now := time.Now()
		for _, mod := range modules {
			for ws, l := range a.Loaded.Workspaces(mod) {
				a.Loaded.SetError(mod, ws, l.Revision, now, ReasonManagedReadFailed)
			}
		}
		return nil, false
	}
	return m, true
}

// Reasons of a module load that did not take the managed revision.
const (
	ReasonManagedReadFailed  = "managed_read_failed"
	ReasonManagedUndecodable = "managed_revision_undecodable"
	// ReasonActiveCheckFailed: the Workspace's status could not be read,
	// so the module kept the plan it ran with.
	ReasonActiveCheckFailed = "active_workspace_check_failed"
)

// workspaceActive reports whether a Workspace is active; activeCheck
// replaces the store read in tests.
func (a *App) workspaceActive() collect.WorkspaceChecker {
	if a.activeCheck != nil {
		return a.activeCheck
	}
	return collect.StoreChecker(a.Store.Reader())
}

// markActiveCheckFailed reports the failed status read on a managed
// Workspace's loaded revision (file-only Workspaces have none).
func (a *App) markActiveCheckFailed(ws string, revs map[string]int, errs map[string]string) {
	if _, managed := revs[ws]; managed && errs[ws] == "" {
		errs[ws] = ReasonActiveCheckFailed
	}
}

// composeManaged merges a module's file entries (byID, in order) with the
// managed sections: a valid section replaces the Workspace's entry; an
// undecodable revision or a rejected section keeps the last applied entry,
// or drops the Workspace when there is none.
func composeManaged[T any](byID map[string]T, order []string, managed map[string]wsconfig.Managed, last map[string]T, rejected string,
	section func(wsconfig.Managed) json.RawMessage, build func(ws string, raw json.RawMessage) (T, error)) ([]T, map[string]int, map[string]string) {
	revs, errs := map[string]int{}, map[string]string{}
	set := func(ws string, v T) {
		if _, ok := byID[ws]; !ok {
			order = append(order, ws)
		}
		byID[ws] = v
	}
	keep := func(ws, reason string) {
		errs[ws] = reason
		if prev, ok := last[ws]; ok {
			set(ws, prev)
		} else {
			delete(byID, ws)
		}
	}
	for ws, m := range managed {
		revs[ws] = m.Revision
		if m.Undecodable {
			keep(ws, ReasonManagedUndecodable)
			continue
		}
		raw := section(m)
		if raw == nil {
			continue
		}
		if v, err := build(ws, raw); err != nil {
			keep(ws, rejected)
		} else {
			set(ws, v)
		}
	}
	var out []T
	for _, id := range order {
		if v, ok := byID[id]; ok {
			out = append(out, v)
		}
	}
	return out, revs, errs
}

// composeCollection merges the collection file plan with managed sections.
func (a *App) composeCollection(file collect.Plan, managed map[string]wsconfig.Managed) (collect.Plan, map[string]int, map[string]string) {
	byID, order := map[string]collect.Workspace{}, []string{}
	for _, w := range file.Workspaces {
		byID[w.ID] = w
		order = append(order, w.ID)
	}
	ws, revs, errs := composeManaged(byID, order, managed, a.last.collection, "collection_rejected",
		func(m wsconfig.Managed) json.RawMessage { return m.Collection },
		func(ws string, raw json.RawMessage) (collect.Workspace, error) {
			var wf collect.WorkspaceFile
			if err := wsconfig.StrictInto(raw, &wf); err != nil {
				return collect.Workspace{}, err
			}
			wf.ID = ws
			wsconfig.DeriveCollection(&wf)
			return collect.ValidateWorkspace(wf, a.collectEnv())
		})
	return collect.Plan{Workspaces: ws}, revs, errs
}

func (a *App) composeInfra(ctx context.Context, file infra.Plan, managed map[string]wsconfig.Managed) (infra.Plan, map[string]int, map[string]string) {
	byID, order := map[string]infra.Config{}, []string{}
	for _, c := range file.Workspaces {
		if _, dup := byID[c.WorkspaceID]; !dup {
			order = append(order, c.WorkspaceID)
		}
		byID[c.WorkspaceID] = c
	}
	out, revs, errs := composeManaged(byID, order, managed, a.last.infra, "infra_rejected",
		func(m wsconfig.Managed) json.RawMessage { return m.InfraSection() },
		func(ws string, raw json.RawMessage) (infra.Config, error) {
			var wf infra.WorkspaceFile
			if err := wsconfig.StrictInto(raw, &wf); err != nil {
				return infra.Config{}, err
			}
			if wf.Wireless != nil && wf.Wireless.PublishTargets {
				// The B2 wireless gate: AP target publication stays off.
				return infra.Config{}, errors.New("ap publication gate closed")
			}
			wf.ID = ws
			wsconfig.DeriveInfra(&wf, managed[ws].Collection, managed[ws].Monitor, a.deviceNames(ctx, ws))
			wsconfig.DeriveWireless(&wf, managed[ws].UniFi, !a.Config.ShadowMode)
			return infra.Validate(wf)
		})
	sortInfra(out)
	return infra.Plan{Workspaces: out}, revs, errs
}

func (a *App) composeMonitor(ctx context.Context, file []ping.Config, managed map[string]wsconfig.Managed) ([]ping.Config, map[string]int, map[string]string) {
	byID, order := map[string]ping.Config{}, []string{}
	for _, c := range file {
		if _, dup := byID[c.WorkspaceID]; !dup {
			order = append(order, c.WorkspaceID)
		}
		byID[c.WorkspaceID] = c
	}
	out, revs, errs := composeManaged(byID, order, managed, a.last.monitor, "monitor_rejected",
		func(m wsconfig.Managed) json.RawMessage { return m.MonitorSection() },
		func(ws string, raw json.RawMessage) (ping.Config, error) {
			var wf ping.WorkspaceFile
			if err := wsconfig.StrictInto(raw, &wf); err != nil {
				return ping.Config{}, err
			}
			wsconfig.DerivePings(&wf, managed[ws].Collection, managed[ws].Infra, a.deviceNames(ctx, ws))
			return ping.Validate(ws, wf)
		})
	if out == nil {
		out = []ping.Config{}
	}
	sortPing(out)
	return out, revs, errs
}

// deviceNames finds the name a device of ws gave itself (SNMP sysName, as
// the inventory holds it) by its management address. The names are read
// once, when the first one is asked for; unread, an address stands in until
// the next reload.
func (a *App) deviceNames(ctx context.Context, ws string) wsconfig.Names {
	var names map[string]string
	return func(address string) string {
		if names == nil {
			names = map[string]string{}
			err := a.Store.Read(ctx, func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(ctx, `SELECT m.address, d.display_name FROM management_addresses m
					JOIN devices d ON d.workspace_id = m.workspace_id AND d.id = m.device_id
					WHERE m.workspace_id = ? AND m.valid_to IS NULL`, ws)
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
					var addr, name string
					if err := rows.Scan(&addr, &name); err != nil {
						return err
					}
					names[addr] = name
				}
				return rows.Err()
			})
			if err != nil {
				a.Logger.Warn("device names unreadable; addresses are shown until the next reload", "workspace", ws, "error", err.Error())
			}
		}
		return names[address]
	}
}

// track records the loaded revisions of a module; Workspaces whose managed
// section was rejected carry the reason.
func (a *App) track(module string, revs map[string]int, configured map[string]bool, errs map[string]string, at time.Time) {
	ok := map[string]int{}
	for ws, rev := range revs {
		if errs[ws] == "" {
			ok[ws] = rev
		}
	}
	a.Loaded.Set(module, ok, configured, at)
	for ws, reason := range errs {
		a.Loaded.SetError(module, ws, revs[ws], at, reason)
	}
}

// configDriver loads and verifies one runtime module for the executor.
type configDriver struct {
	a      *App
	module string
	apply  func(context.Context)
	verify func(ws string, loaded wsconfig.Loaded) (published, sampled string)
	// revoked reports, for a revision that turns the module off, that the
	// Workspace's targets, files, windows and caches are gone (C-R03);
	// nil: the module holds nothing per Workspace once unplanned.
	revoked func(ws string) bool
}

var errNotLoaded = errors.New("runtime did not load the revision")

func (d configDriver) Load(ctx context.Context, ws string, rev int, _ bool) error {
	d.apply(ctx)
	l, ok := d.a.Loaded.Get(d.module, ws)
	switch {
	case !ok || l.Revision != rev:
		return errNotLoaded
	case l.Error != "":
		return errors.New(l.Error)
	}
	return nil
}

func (d configDriver) Verify(_ context.Context, ws string, rev int, _ time.Time) wsconfig.Verification {
	l, ok := d.a.Loaded.Get(d.module, ws)
	if !ok || l.Revision != rev {
		return wsconfig.Verification{Loaded: wsconfig.StepPending, Published: wsconfig.StepPending, Sampled: wsconfig.StepPending}
	}
	if l.Error != "" {
		return wsconfig.Verification{Loaded: wsconfig.StepFailed, Error: l.Error}
	}
	if !l.Configured {
		// The revision turns the module off for this Workspace: verified
		// only once its targets and caches are confirmed revoked.
		pub := wsconfig.StepDone
		if d.revoked != nil && !d.revoked(ws) {
			pub = wsconfig.StepPending
		}
		return wsconfig.Verification{Loaded: wsconfig.StepDone, Published: pub, Sampled: wsconfig.StepNotApplicable}
	}
	p, s := d.verify(ws, l)
	return wsconfig.Verification{Loaded: wsconfig.StepDone, Published: p, Sampled: s}
}

// computedSince reports whether a published computed_at is not older than
// the load.
func computedSince(computedAt string, l wsconfig.Loaded) bool {
	t, err := timefmt.Parse(computedAt)
	return err == nil && !t.Before(l.At.Truncate(time.Millisecond))
}

func step(ok bool) string {
	if ok {
		return wsconfig.StepDone
	}
	return wsconfig.StepPending
}

// configDrivers are the executor's drivers of the enabled runtimes; the
// projection (basics, big screen, Remote OB / Business VLAN display) is
// read from the active revision at each read and has no runtime to load.
func (a *App) configDrivers() map[string]wsconfig.Driver {
	out := map[string]wsconfig.Driver{}
	if a.Collection != nil {
		// The other plans take the switches of this section (derive.go), so
		// they follow at once instead of at their next reload.
		out["collection"] = configDriver{a: a, module: "collection", apply: a.applyPlans,
			verify: func(ws string, l wsconfig.Loaded) (string, string) {
				st := a.Collection.Status()
				in := false
				for _, w := range st.Workspaces {
					in = in || w == ws
				}
				// Collection samples follow each target's own period; the
				// scheduled plan is the published state, a successful run of
				// a target after the load is the sample.
				sampled := false
				for _, ts := range a.Collection.Targets(ws) {
					sampled = sampled || !ts.LastSuccess.Before(l.At)
				}
				// A range with nothing listed by hand has no target to
				// wait for: its finished sweep is the evidence.
				sampled = sampled || a.discoveryOnlySwept(ws)
				return step(in && st.Plan.State == "applied" && !a.exporterPending.Load()), step(in && sampled)
			}}
	}
	if a.Infra != nil {
		out["infra"] = configDriver{a: a, module: "infra", apply: func(ctx context.Context) {
			a.applyInfraFile(ctx)
			if a.Ping != nil {
				a.applyMonitorFile(ctx) // pings the devices of this section
			}
		},
			verify: func(ws string, _ wsconfig.Loaded) (string, string) {
				full, _, ok := a.Infra.GetPair(ws)
				return step(ok && !a.exporterPending.Load()), step(ok && full.Freshness == "fresh")
			}}
	}
	if a.Ping != nil {
		thresholds := func(ctx context.Context) {
			a.applyMonitorFile(ctx)
			if a.Infra != nil {
				a.applyInfraFile(ctx) // takes the quality thresholds of this section
			}
		}
		out["ping"] = configDriver{a: a, module: "ping", apply: thresholds,
			verify: func(ws string, l wsconfig.Loaded) (string, string) {
				v, ok := a.Ping.Get(ws)
				pub := ok && computedSince(v.ComputedAt, l)
				// Sampled: a target holds a sample taken after the load; a
				// snapshot whose targets are all Unknown is no evidence.
				sampled := false
				if ok {
					for _, r := range v.Targets {
						if r.SampleAt != nil && computedSince(*r.SampleAt, l) {
							sampled = true
							break
						}
					}
				}
				if pub && len(v.Targets) == 0 {
					return step(pub), wsconfig.StepNotApplicable // nothing to ping yet
				}
				return step(pub), step(pub && len(v.SourceErrors) == 0 && sampled)
			}}
		out["ping"] = configDriver{a: a, module: "ping", apply: thresholds, verify: out["ping"].(configDriver).verify,
			revoked: func(ws string) bool { _, ok := a.Ping.Get(ws); return !ok || a.pingOnlyFound(ws) }}
		out["players"] = configDriver{a: a, module: "players", apply: a.applyMonitorFile,
			verify: func(ws string, l wsconfig.Loaded) (string, string) {
				// Published: a view computed after the load, every player
				// window written and the target file durably settled (C-R02).
				p, ok := a.Players.Get(ws)
				pub := ok && computedSince(p.ComputedAt, l) && !a.Players.WindowSyncPending()
				if a.Players.TargetDir != nil {
					ps := a.Players.PublicationStatuses()[ws]
					pub = pub && ps.DurabilityConfirmed
				}
				return step(pub), step(pub && p.PingVersion > 0)
			},
			revoked: func(ws string) bool {
				return !a.Players.Enabled(ws) && a.Players.PendingRevokes() == 0 && !a.Players.WindowSyncPending()
			}}
		out["topology"] = configDriver{a: a, module: "topology", apply: a.applyMonitorFile,
			verify: func(ws string, l wsconfig.Loaded) (string, string) {
				p, ok := a.Topology.Get(ws)
				pub := ok && computedSince(p.ComputedAt, l)
				return step(pub), step(pub)
			},
			revoked: func(ws string) bool { _, ok := a.Topology.Get(ws); return !ok }}
	}
	return out
}

// newConfig builds the configuration service and executor (C2-C4) and
// registers the lifecycle hook that cancels in-flight operations in the
// lifecycle transaction.
func (a *App) newConfig() {
	// A committed revision (Apply or recovery) refreshes the published
	// snapshot promptly: the big-screen language and layout follow it.
	onRevision := func(ws string) {
		a.forgetDHCP(ws)
		if a.Snapshots != nil {
			a.Snapshots.Notify(ws)
		}
	}
	a.Exec = &wsconfig.Executor{Store: a.Store, Audit: a.Auth.SystemAudit, OnRevision: onRevision}
	a.ConfigSvc = &wsconfig.Service{Store: a.Store, Sealer: a.sealer(), Env: a.collectEnv(), Kick: a.Exec.Kick, OnRevision: onRevision}
	// The import gate decides before any side effect of the transition: a
	// refused enable reports the import operation's real state (the
	// in-flight cancellation below would otherwise be seen as "failed").
	a.Workspaces.OnLifecycleTx(func(ctx context.Context, tx *sql.Tx, ws, _, to string, _ int64, _ time.Time) error {
		return v1import.EnableGateTx(ctx, tx, ws, to)
	})
	a.Workspaces.OnLifecycleTx(func(ctx context.Context, tx *sql.Tx, ws, _, _ string, _ int64, now time.Time) error {
		return wsconfig.CancelInFlightTx(ctx, tx, ws, now)
	})
}

func sortInfra(c []infra.Config) {
	sort.Slice(c, func(i, j int) bool { return c[i].WorkspaceID < c[j].WorkspaceID })
}

func sortPing(c []ping.Config) {
	sort.Slice(c, func(i, j int) bool { return c[i].WorkspaceID < c[j].WorkspaceID })
}

// syncTargetWindows persists the Ping target authorization windows (a
// field so tests can inject a storage failure).
func (a *App) syncTargetWindows(ctx context.Context, keep []ping.Config, now time.Time) error {
	if a.windowSync != nil {
		return a.windowSync(ctx, keep, now)
	}
	return ping.SyncTargetWindows(ctx, a.Store, keep, now)
}
