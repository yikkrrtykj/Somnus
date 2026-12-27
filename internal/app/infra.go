package app

import (
	"context"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

// applyInfraFile re-reads the infra file and applies it, composed with the
// managed (database) sections, for the active Workspaces. A file that does
// not parse keeps its last parsed plan; managed sections still apply.
func (a *App) applyInfraFile(ctx context.Context) {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	file := a.last.infraFile
	if plan, failed := readPlanFile(a, a.Config.InfraFile, "infra file", infra.ParseFile); failed == "" {
		file = &plan
	}
	var base infra.Plan
	if file != nil {
		base = *file
	}
	a.last.infraFile = file
	managed, ok := a.managedConfigs(ctx, "infra")
	if !ok {
		return
	}
	a.applyUniFi(managed)
	plan, revs, errs := a.composeInfra(ctx, base, managed)
	foundOnly := a.addFoundInfra(&plan, errs)
	now := time.Now()
	active := a.workspaceActive()
	own(ctx, a, "infra", plan.Workspaces, active, func(c infra.Config) (string, []string) {
		var out []string
		for _, g := range c.Gateways {
			out = append(out, g.Address)
		}
		return c.WorkspaceID, out
	})
	var keep infra.Plan
	for _, c := range plan.Workspaces {
		ok, err := active(ctx, c.WorkspaceID)
		if err != nil {
			// As for the monitor plan: a failed read keeps the current
			// plan and reports the revision as failed.
			a.Logger.Warn("workspace status unreadable; keeping the current infra plan", "workspace", c.WorkspaceID, "error", err.Error())
			a.markActiveCheckFailed(c.WorkspaceID, revs, errs)
			if prev, had := a.last.infra[c.WorkspaceID]; had {
				keep.Workspaces = append(keep.Workspaces, prev)
			}
			continue
		}
		if ok {
			keep.Workspaces = append(keep.Workspaces, a.withFoundGateways(c))
		}
	}
	a.Infra.Apply(keep)
	if a.snmpTargetDir != nil {
		auth := func(string, string, bool) string { return "" }
		var typed map[string]exporterAuth
		if a.exporterAuth != nil {
			auths, byWS := a.exporterAuths(managed)
			typed = auths
			// somnus-snmp takes any name at once and is told again when it
			// starts; the exporter has to have loaded it.
			own := a.SNMPReader.label() != ""
			err := a.exporterAuth.apply(ctx, auths)
			a.exporterPending.Store(!a.exporterAuth.holds(auths))
			if err != nil {
				a.Logger.Warn("snmp exporter credentials not applied; trying again", "error", err.Error())
			}
			auth = func(ws, address string, firewall bool) string {
				if name := byWS[ws].forAddress(address, firewall); own || a.exporterAuth.known[name] {
					return name
				}
				return "" // the exporter would refuse a name it does not know
			}
		}
		targets := infra.PublishedSNMP(keep.Workspaces, auth)
		if a.SNMPReader != nil {
			if known := a.SNMPReader.configure(ctx, typed, targets); a.SNMPReader.label() != "" {
				a.exporterPending.Store(!known)
			}
		}
		if err := a.snmpTargetDir.Sync(keep.Workspaces, targets, a.SNMPReader.label()); err != nil {
			a.Logger.Warn("standalone snmp target publish failed", "error", err.Error())
		}
	}
	a.last.infra = map[string]infra.Config{}
	for _, c := range keep.Workspaces {
		a.last.infra[c.WorkspaceID] = c
	}
	configured := map[string]bool{}
	for _, c := range keep.Workspaces {
		configured[c.WorkspaceID] = !foundOnly[c.WorkspaceID]
	}
	a.track("infra", revs, configured, errs, now)
}

// runInfra applies the infra file at start and every reload interval and
// runs the refresher until ctx ends.
func (a *App) runInfra(ctx context.Context) {
	a.applyInfraFile(ctx)
	var wg sync.WaitGroup
	defer wg.Wait() // see runMonitor
	wg.Go(func() { a.Infra.Run(ctx) })
	wg.Go(func() { a.UniFi.Run(ctx) })
	if a.SNMPReader != nil {
		wg.Go(func() { a.SNMPReader.Run(ctx) })
	}
	tick := time.NewTicker(a.Config.CollectionReloadInterval.D())
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.applyInfraFile(ctx)
		}
	}
}
