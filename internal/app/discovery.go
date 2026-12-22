package app

import (
	"context"
	"net/netip"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/discover"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// Switches found by address range (internal/discover) are added to the
// running plans, never to the configuration: no revision is written when a
// switch is plugged in or taken away. A device configured by hand always
// wins over the same address found in a range.

// configureDiscovery hands the ranges of the active Workspaces to the
// finder. Caller holds applyMu.
func (a *App) configureDiscovery(ctx context.Context, plan collect.Plan) {
	if a.Finder == nil {
		return
	}
	active := a.workspaceActive()
	specs := map[string]collect.Discovery{}
	listed := map[netip.Addr]bool{}
	for _, w := range plan.Workspaces {
		for _, t := range w.Targets {
			listed[t.Address] = true
		}
		if w.Discovery == nil {
			continue
		}
		// A failed read is not "inactive": discovery goes on.
		if ok, err := active(ctx, w.ID); ok || err != nil {
			specs[w.ID] = *w.Discovery
		}
	}
	for _, c := range a.last.infra {
		if c.Firewall == nil {
			continue
		}
		addrs := []string{c.Firewall.VIP}
		for _, u := range c.Firewall.Units {
			addrs = append(addrs, u.Address)
		}
		for _, s := range addrs {
			if x, err := netip.ParseAddr(s); err == nil {
				listed[x] = true
			}
		}
	}
	a.Finder.Configure(ctx, specs, listed)
}

// applyFoundSwitches re-applies the plans after a sweep changed the found
// switches.
func (a *App) applyFoundSwitches(ctx context.Context) {
	if a.Collection != nil {
		a.applyCollectionFile(ctx)
	}
	if a.Infra != nil {
		a.applyInfraFile(ctx)
	}
	if a.Ping != nil {
		a.applyMonitorFile(ctx)
	}
}

func foundName(x discover.Found) string {
	if x.Name != "" {
		return x.Name
	}
	return x.Address.String()
}

// withFoundTargets returns plan with the found switches as SNMP targets.
func (a *App) withFoundTargets(plan collect.Plan) collect.Plan {
	if a.Finder == nil {
		return plan
	}
	out := collect.Plan{Workspaces: append([]collect.Workspace(nil), plan.Workspaces...)}
	for i, w := range out.Workspaces {
		if w.Discovery == nil {
			continue
		}
		targets := append([]collect.Target(nil), w.Targets...)
		for _, x := range a.Finder.Found(w.ID) {
			if len(targets) < collect.MaxTargetsPerWorkspace {
				targets = append(targets, w.Discovery.Target(x.Address))
			}
		}
		out.Workspaces[i].Targets = targets
	}
	return out
}

// withFoundPings returns c with the found switches as Ping targets; the
// stage group follows the device name as for a target listed by hand.
func (a *App) withFoundPings(c ping.Config) ping.Config {
	if a.Finder == nil {
		return c
	}
	have := map[string]bool{}
	for _, t := range c.Targets {
		have[t.Address] = true
	}
	targets := append([]ping.TargetFile(nil), c.Targets...)
	for _, x := range a.Finder.Found(c.WorkspaceID) {
		addr := x.Address.String()
		if have[addr] || len(targets) >= ping.MaxConfiguredTargets {
			continue
		}
		name := foundName(x)
		if !ping.ValidName(name) {
			name = addr
		}
		const job = "infra-dist-ping"
		targets = append(targets, ping.TargetFile{ID: job + ":" + addr, Job: job, Address: addr, Name: name})
	}
	c.Targets = targets
	return c
}

// withFoundGateways returns c with the found switches in the device list
// of the infrastructure page.
func (a *App) withFoundGateways(c infra.Config) infra.Config {
	if a.Finder == nil {
		return c
	}
	have, names := map[string]bool{}, map[string]bool{}
	for _, g := range c.Gateways {
		have[g.Address], names[g.Name] = true, true
	}
	gateways := append([]infra.Gateway(nil), c.Gateways...)
	for _, x := range a.Finder.Found(c.WorkspaceID) {
		addr := x.Address.String()
		if have[addr] || len(gateways) >= infra.MaxGateways {
			continue
		}
		// Names identify a gateway: a second "Switch" gets its address.
		name := foundName(x)
		if names[name] {
			name += " (" + addr + ")"
		}
		names[name] = true
		gateways = append(gateways, infra.FoundSwitch(name, addr))
	}
	c.Gateways = gateways
	return c
}

// discoveryOnlySwept reports whether ws lists no device by hand and its
// present ranges have been swept once.
func (a *App) discoveryOnlySwept(ws string) bool {
	if a.Finder == nil {
		return false
	}
	a.applyMu.Lock()
	w, ok := a.last.collection[ws]
	a.applyMu.Unlock()
	if !ok || len(w.Targets) > 0 {
		return false
	}
	st, ok := a.Finder.Status(ws)
	return ok && !st.LastSweep.IsZero()
}
