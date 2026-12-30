package app

import (
	"context"
	"io"
	"os"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/discover"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/intake"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// newCollection builds the collection runtime when it is enabled (B1);
// nothing is scheduled until Serve applies the collection file.
func (a *App) newCollection() (*collect.Engine, *sched.Scheduler, error) {
	cfg := sched.DefaultConfig()
	cfg.Global, cfg.PerWorkspace, cfg.PerSource = a.Config.CollectionConcurrency, a.Config.CollectionConcurrency, a.Config.CollectionConcurrency
	cfg.QueueLimit = a.Config.CollectionQueueLimit
	cfg.MinPeriod = collect.TaskMinPeriod
	s, err := sched.New(cfg)
	if err != nil {
		return nil, nil, err
	}
	a.epochs = snmp.NewEpochTracker(4 * collect.MaxTargetsPerWorkspace)
	dial := snmp.Dialer(snmp.DialOwn)
	if a.SNMPReader != nil {
		dial = a.SNMPReader.Dial
	}
	e := collect.NewEngine(collect.Deps{Scheduler: s, Dial: dial, Intake: intake.New(a.Inventory, intake.DefaultPolicy(), nil), Inventory: a.Inventory,
		Active: collect.StoreChecker(a.Store.Reader()), Limits: snmp.DefaultLimits(), MaxFDBRows: snmp.DefaultMaxFDBRows, MaxNeighbors: 2000, MaxARPRows: 16384,
		FDB:    snmp.NewFDBCache(snmp.DefaultFDBLimits(), 15*time.Minute),
		ARP:    snmp.NewARPCache(snmp.DefaultARPLimits(), 15*time.Minute),
		Epochs: a.epochs})
	if a.SNMPReader != nil {
		a.SNMPReader.soon = e.ReadSoon // the jobs have the names of the classes
	}
	if a.Infra != nil {
		e.SetWANSink(a.Infra)
	}
	if a.UniFi != nil {
		e.SetAPs(func(ws string) []collect.AP {
			r, _ := a.UniFi.Get(ws)
			out := make([]collect.AP, 0, len(r.APs))
			for _, x := range r.APs {
				out = append(out, collect.AP{MAC: snmp.NormalizeMAC(x.MAC), Address: x.IP})
			}
			return out
		})
	}
	a.Finder = discover.New(a.Store, a.Logger)
	a.Finder.Probe, a.Finder.QuickProbe = discover.SNMPProbe(dial), discover.SNMPQuickProbe(dial)
	a.Finder.OnChange = a.applyFoundSwitches
	return e, s, nil
}

// applyCollectionFile re-reads the collection file and applies it composed
// with the managed (database) sections of active Workspaces (C4). A file
// that does not parse keeps its last parsed plan (its error names no
// secret); managed sections still apply.
func (a *App) applyCollectionFile(ctx context.Context) {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	file := a.last.collectionFile
	if plan, failed := readPlanFile(a, a.Config.CollectionFile, "collection file", func(r io.Reader) (collect.Plan, error) {
		return collect.ParseFile(r, collect.OSEnv())
	}); failed != "" {
		a.Collection.PlanRejected(failed)
	} else {
		file = &plan
	}
	var base collect.Plan
	if file != nil {
		base = *file
	}
	a.last.collectionFile = file
	managed, ok := a.managedConfigs(ctx, "collection")
	if !ok {
		return
	}
	plan, revs, errs := a.composeCollection(base, managed)
	now := time.Now()
	a.configureDiscovery(ctx, plan)
	whole := a.withFoundTargets(plan)
	if a.SNMPReader != nil {
		a.SNMPReader.followDevices(whole)
	}
	if err := a.Collection.Apply(ctx, whole); err != nil {
		a.Logger.Warn("collection plan not applied", "error", err.Error())
		for ws := range revs {
			errs[ws] = "collection_plan_rejected"
		}
	} else {
		a.last.collection = map[string]collect.Workspace{}
		for _, w := range plan.Workspaces {
			a.last.collection[w.ID] = w
		}
	}
	configured := map[string]bool{}
	for _, w := range plan.Workspaces {
		configured[w.ID] = len(w.Targets) > 0 || w.Discovery != nil
	}
	a.track("collection", revs, configured, errs, now)
}

// runCollection applies the file at start and on every reload interval
// (Workspace lifecycle changes take effect then), expires links whose
// evidence ran out, and stops the scheduler on shutdown.
func (a *App) runCollection(ctx context.Context) {
	a.collectionSched.Start()
	var finding sync.WaitGroup
	defer finding.Wait()
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), a.Config.ShutdownTimeout.D())
		defer cancel()
		if err := a.collectionSched.Stop(stop); err != nil {
			a.Logger.Warn("collection runs cancelled at shutdown")
		}
	}()
	a.applyCollectionFile(ctx)
	finding.Go(func() { a.Finder.Run(ctx) })
	tick := time.NewTicker(a.Config.CollectionReloadInterval.D())
	defer tick.Stop()
	look := time.NewTicker(15 * time.Second)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-look.C:
			a.Collection.LookForAPs(ctx, now)
		case now := <-tick.C:
			a.applyCollectionFile(ctx)
			a.Collection.ExpireLinks(ctx, now)
		}
	}
}

// collectedPortStates serves the collector's port states to the topology.
func (a *App) collectedPortStates(ws string, now time.Time) map[string]map[string]topology.PortState {
	out := map[string]map[string]topology.PortState{}
	for dev, ports := range a.Collection.DevicePortStates(ws, now) {
		m := make(map[string]topology.PortState, len(ports))
		for id, p := range ports {
			m[id] = topology.PortState{Status: p.Status, AdminDown: p.Shut, At: p.At}
		}
		out[dev] = m
	}
	return out
}

// readPlanFile parses the plan file at path. When the file cannot be read
// or is rejected it logs why (what names the file) and returns that reason;
// the caller then keeps its last plan.
func readPlanFile[T any](a *App, path, what string, parse func(io.Reader) (T, error)) (_ T, failed string) {
	var zero T
	f, err := os.Open(path)
	if err != nil {
		a.Logger.Warn(what+" unreadable; keeping the current plan", "error", err.Error())
		return zero, what + " unreadable"
	}
	plan, err := parse(f)
	_ = f.Close()
	if err != nil {
		a.Logger.Warn(what+" rejected; keeping the current plan", "error", err.Error())
		return zero, what + " rejected"
	}
	return plan, ""
}
