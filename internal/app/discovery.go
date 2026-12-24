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
func (a *App) applyFoundSwitches(ctx context.Context) { a.applyPlans(ctx) }

// applyPlans re-reads and applies the plans of every enabled runtime.
func (a *App) applyPlans(ctx context.Context) {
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

// addFoundInfra adds the Workspaces that have found switches but no
// infrastructure entry of their own (only a range was filled in), so their
// switches are listed too. A Workspace whose section was rejected is not
// added: that error stays visible. The names added are returned.
func (a *App) addFoundInfra(plan *infra.Plan, errs map[string]string) map[string]bool {
	added := map[string]bool{}
	if a.Finder == nil {
		return added
	}
	have := map[string]bool{}
	for _, c := range plan.Workspaces {
		have[c.WorkspaceID] = true
	}
	for _, ws := range a.Finder.Workspaces() {
		if have[ws] || errs[ws] != "" {
			continue
		}
		if c, err := infra.Validate(infra.WorkspaceFile{ID: ws}); err == nil {
			plan.Workspaces = append(plan.Workspaces, c)
			added[ws] = true
		}
	}
	sortInfra(plan.Workspaces)
	return added
}

// addFoundMonitor is addFoundInfra for the Ping plan.
func (a *App) addFoundMonitor(cfgs []ping.Config, errs map[string]string) ([]ping.Config, map[string]bool) {
	added := map[string]bool{}
	if a.Finder == nil {
		return cfgs, added
	}
	have := map[string]bool{}
	for _, c := range cfgs {
		have[c.WorkspaceID] = true
	}
	for _, ws := range a.Finder.Workspaces() {
		if have[ws] || errs[ws] != "" {
			continue
		}
		if c, err := ping.Validate(ws, ping.WorkspaceFile{}); err == nil {
			cfgs = append(cfgs, c)
			added[ws] = true
		}
	}
	sortPing(cfgs)
	return cfgs, added
}

// pingOnlyFound reports whether ws is in the Ping plan only for its found
// switches: its own monitor section is off all the same.
func (a *App) pingOnlyFound(ws string) bool {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	return a.last.foundPing[ws]
}

type ownedDevices map[netip.Addr]map[string]bool

func (o ownedDevices) add(ws, addr string) {
	x, err := netip.ParseAddr(addr)
	if err != nil {
		return
	}
	if o[x] == nil {
		o[x] = map[string]bool{}
	}
	o[x][ws] = true
}

// ownInfra and ownMonitor tell the finder which devices the active
// Workspaces list by hand, before the found ones are added: one device in
// the plans of two Workspaces is a conflict that stops both.
func (a *App) ownInfra(ctx context.Context, list []infra.Config, active collect.WorkspaceChecker) {
	if a.Finder == nil {
		return
	}
	own := ownedDevices{}
	for _, c := range list {
		if ok, err := active(ctx, c.WorkspaceID); !ok && err == nil {
			continue
		}
		for _, g := range c.Gateways {
			own.add(c.WorkspaceID, g.Address)
		}
	}
	a.Finder.Own("infra", own)
}

func (a *App) ownMonitor(ctx context.Context, list []ping.Config, active collect.WorkspaceChecker) {
	if a.Finder == nil {
		return
	}
	own := ownedDevices{}
	for _, c := range list {
		if ok, err := active(ctx, c.WorkspaceID); !ok && err == nil {
			continue
		}
		for _, t := range c.Targets {
			own.add(c.WorkspaceID, t.Address)
		}
	}
	a.Finder.Own("monitor", own)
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

// withFoundPings returns c with the found switches as Ping targets. A
// switch of a stage range is in the stage group; any other follows its
// name, as a target listed by hand does.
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
		targets = append(targets, ping.TargetFile{ID: job + ":" + addr, Job: job, Address: addr, Name: name, Stage: x.Role == "stage"})
	}
	c.Targets = targets
	return c
}

// withFoundLines returns c with the gateways of the WAN lines found on the
// firewall as Ping targets (V1 did the same). Nobody typed them, so one
// that never answers is not reported as down.
func (a *App) withFoundLines(ctx context.Context, c ping.Config) ping.Config {
	if a.Infra == nil {
		return c
	}
	found, err := a.Infra.DiscoveredGateways(ctx, c.WorkspaceID)
	if err != nil {
		a.Logger.Warn("found WAN lines unreadable; their gateways are not pinged", "workspace", c.WorkspaceID, "error", err.Error())
		return c
	}
	have := map[string]bool{}
	for _, t := range c.Targets {
		have[t.Job+"|"+t.Address] = true
	}
	targets := append([]ping.TargetFile(nil), c.Targets...)
	for _, g := range found {
		if have[g.Job+"|"+g.Address] || len(targets) >= ping.MaxConfiguredTargets {
			continue
		}
		name := g.Name
		if !ping.ValidName(name) {
			name = g.Address
		}
		targets = append(targets, ping.TargetFile{ID: g.Job + ":" + g.Address, Job: g.Job, Address: g.Address, Name: name, Auto: true})
	}
	c.Targets = targets
	return c
}

// withOutsideAddresses returns c with the address of each Internet line on
// the firewall as a Ping target: with the gateway behind it and the DNS it
// tells where a line broke. A firewall that never answers there is not
// shown as down, and no alert is raised for any of them.
func (a *App) withOutsideAddresses(ctx context.Context, c ping.Config) ping.Config {
	if a.Infra == nil {
		return c
	}
	found, err := a.Infra.OutsideAddresses(ctx, c.WorkspaceID)
	if err != nil {
		a.Logger.Warn("WAN lines unreadable; their own addresses are not pinged", "workspace", c.WorkspaceID, "error", err.Error())
		return c
	}
	targets := append([]ping.TargetFile(nil), c.Targets...)
	for _, x := range found {
		if len(targets) >= ping.MaxConfiguredTargets {
			break
		}
		name := x.Line
		if !ping.ValidName(name) {
			name = x.Address
		}
		targets = append(targets, ping.TargetFile{ID: ping.WANJob + ":" + x.Address, Job: ping.WANJob, Address: x.Address, Name: name, Auto: true})
	}
	c.Targets = targets
	return c
}

// withFoundGateways returns c with the found switches in the device list
// of the infrastructure page, asked for CPU and memory like the typed ones.
func (a *App) withFoundGateways(c infra.Config) infra.Config {
	if a.Finder == nil {
		return c
	}
	given, names := map[string]string{}, map[string]bool{} // given: name by address
	for _, g := range c.Gateways {
		given[g.Address], names[g.Name] = g.Name, true
	}
	gateways := append([]infra.Gateway(nil), c.Gateways...)
	measured := map[string]bool{}
	for _, r := range c.Resources {
		measured[r.Address] = true
	}
	resources := append([]infra.Resource(nil), c.Resources...)
	for _, x := range a.Finder.Found(c.WorkspaceID) {
		addr := x.Address.String()
		if !measured[addr] && len(resources) < infra.MaxResources {
			name := given[addr]
			if name == "" {
				name = foundName(x)
			}
			resources = append(resources, infra.FoundResource(name, addr))
		}
		if given[addr] != "" || len(gateways) >= infra.MaxGateways {
			continue
		}
		// Names identify a gateway: a second "Switch" gets its address.
		name := foundName(x)
		if names[name] {
			name += " (" + addr + ")"
		}
		names[name] = true
		gateways = append(gateways, infra.FoundSwitch(name, addr, x.Role))
	}
	c.Gateways, c.Resources = gateways, resources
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
