package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/live"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// applyMonitorFile re-reads the monitor file and applies it, composed with
// the managed (database) sections, for the active Workspaces. A file that
// does not parse keeps its last parsed plan; managed sections still apply.
func (a *App) applyMonitorFile(ctx context.Context) {
	a.applyMu.Lock()
	defer a.applyMu.Unlock()
	file := a.last.monitorFile
	if parsed, failed := readPlanFile(a, a.Config.MonitorFile, "monitor file", ping.ParseFile); failed == "" {
		file = parsed
		if file == nil {
			file = []ping.Config{}
		}
	}
	a.last.monitorFile = file
	managed, ok := a.managedConfigs(ctx, "ping", "players", "topology")
	if !ok {
		return
	}
	cfgs, revs, errs := a.composeMonitor(ctx, file, managed)
	cfgs, foundOnly := a.addFoundMonitor(cfgs, errs)
	now := time.Now()
	configured := map[string]map[string]bool{"ping": {}, "players": {}, "topology": {}}
	defer func() {
		for m, c := range configured {
			a.track(m, revs, c, errs, now)
		}
	}()
	active := a.workspaceActive()
	own(ctx, a, "monitor", cfgs, active, func(c ping.Config) (string, []string) {
		var out []string
		for _, t := range c.Targets {
			out = append(out, t.Address)
		}
		return c.WorkspaceID, out
	})
	a.last.foundPing = foundOnly
	var keep []ping.Config
	pcfgs := map[string]players.Config{}
	tcfgs := map[string]topology.Config{}
	// keepPrevious keeps the plan a Workspace already runs with (if any) when
	// this reload cannot decide a new one for it. Only that Workspace is
	// held back; every other Workspace still applies, revokes and prunes.
	keepPrevious := func(ws string) {
		prev, had := a.last.monitor[ws]
		if !had {
			return
		}
		pc, _ := players.Parse(prev.Players)
		tc, _ := topology.Parse(prev.Topology)
		keep = append(keep, prev)
		pcfgs[ws] = pc
		tcfgs[ws] = tc
		configured["ping"][ws] = true
		configured["players"][ws] = pc.Enabled
		configured["topology"][ws] = tc.Enabled
	}
	for _, c := range cfgs {
		ok, err := active(ctx, c.WorkspaceID)
		if err != nil {
			// A failed read is not "inactive": the Workspace keeps the
			// plan it runs with and the revision is reported as failed,
			// so an apply is never verified as revoked by accident.
			a.Logger.Warn("workspace status unreadable; keeping the current plan", "workspace", c.WorkspaceID, "error", err.Error())
			a.markActiveCheckFailed(c.WorkspaceID, revs, errs)
			keepPrevious(c.WorkspaceID)
			continue
		}
		if !ok {
			continue
		}
		pc, err := players.Parse(c.Players)
		var tc topology.Config
		if err == nil {
			tc, err = topology.Parse(c.Topology)
		}
		if err != nil {
			a.Logger.Warn("monitor plan rejected; keeping the current plan", "workspace", c.WorkspaceID, "error", err.Error())
			errs[c.WorkspaceID] = "monitor_plan_rejected"
			keepPrevious(c.WorkspaceID)
			continue
		}
		keep = append(keep, a.withCustomPings(a.withFoundAPs(a.withOutsideAddresses(ctx, a.withFoundLines(ctx, a.withFoundPings(c))))))
		pcfgs[c.WorkspaceID] = pc
		tcfgs[c.WorkspaceID] = tc
		configured["ping"][c.WorkspaceID] = !foundOnly[c.WorkspaceID]
		configured["players"][c.WorkspaceID] = pc.Enabled
		configured["topology"][c.WorkspaceID] = tc.Enabled
	}
	// Authorization windows of the configured targets are persisted before
	// any target becomes effective (V2.0-C C5, fail-closed): when they
	// cannot be written, no new or changed target starts; each still
	// active Workspace keeps the targets it ran with (whose windows are
	// unchanged) and a Workspace that left active is still removed.
	// Retried on every reload.
	if err := a.syncTargetWindows(ctx, keep, time.Now()); err != nil {
		a.Logger.Warn("ping target windows not persisted; new targets withheld", "error", err.Error())
		for ws := range revs {
			errs[ws] = "window_sync_failed"
		}
		safe := keep[:0:0]
		for _, c := range keep {
			if prev, ok := a.last.monitor[c.WorkspaceID]; ok {
				safe = append(safe, prev)
			} else {
				delete(pcfgs, c.WorkspaceID)
				delete(tcfgs, c.WorkspaceID)
			}
		}
		keep = safe
		for _, c := range keep {
			pc, _ := players.Parse(c.Players)
			tc, _ := topology.Parse(c.Topology)
			pcfgs[c.WorkspaceID], tcfgs[c.WorkspaceID] = pc, tc
		}
	}
	// Players first: the next Ping refresh probes the new player targets.
	a.Players.Apply(pcfgs)
	a.Answered.SetAuto(autoPings(keep))
	a.Ping.Apply(keep)
	a.Topology.Apply(tcfgs)
	if a.infraPingDir != nil {
		if err := a.infraPingDir.Sync(keep); err != nil {
			a.Logger.Warn("standalone infra ping target publish failed", "error", err.Error())
		}
	}
	a.last.monitor = map[string]ping.Config{}
	for _, c := range keep {
		a.last.monitor[c.WorkspaceID] = c
	}
	ids := make([]string, 0, len(keep))
	activeSet := make(map[string]bool, len(keep))
	for _, c := range keep {
		ids = append(ids, c.WorkspaceID)
		activeSet[c.WorkspaceID] = true
	}
	a.invCache.Prune(activeSet)
	a.infraCache.Prune(activeSet)
	a.eventWANCache.Prune(activeSet)
	a.stageCache.Prune(activeSet)
	a.health.SetWorkspaces(ids)
	a.Live.SetWorkspaces(ids)
	a.signalHealth()
}

// runMonitor applies the monitor file at start and every reload interval
// and runs the Ping refresher until ctx ends.
func (a *App) runMonitor(ctx context.Context) {
	if a.Infra != nil {
		a.applyInfraFile(ctx) // the Ping plan includes the found WAN lines
	}
	a.applyMonitorFile(ctx)
	// Shutdown waits for these: the final checkpoint and Store.Close
	// follow this function's return, and a refresher still writing then
	// fails.
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { a.Ping.Run(ctx) })
	wg.Go(func() { a.Players.Run(ctx, a.Config.MonitorRefreshInterval.D()) })
	// Topology: each Workspace refreshes on its own period; the tick only
	// checks which are due.
	wg.Go(func() { a.Topology.Run(ctx, time.Second) })
	wg.Go(func() { a.runHealth(ctx) })
	wg.Go(func() { a.runLive(ctx) })
	if a.Collection != nil {
		wg.Go(func() { a.runCollectionResume(ctx) })
	}
	tick := time.NewTicker(a.Config.CollectionReloadInterval.D())
	defer tick.Stop()
	aps := time.NewTicker(5 * time.Second)
	defer aps.Stop()
	known := a.apLists()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			a.applyMonitorFile(ctx)
		case <-aps.C:
			// An AP that was just found (or left) does not wait for the
			// next reload.
			if now := a.apLists(); now != known {
				known = now
				a.applyMonitorFile(ctx)
			}
		}
	}
}

// newMonitor builds the B3 runtime: its own Prometheus client and limits
// (never the metrics API's), the custom target store and, only when a
// directory is configured, the custom target file publisher.
func (a *App) newMonitor() error {
	client, err := prom.NewClient(a.Config.PrometheusURL, infra.ClientLimits())
	if err != nil {
		return err
	}
	var dir *ping.TargetDir
	if a.Config.MonitorCustomTargetDir != "" {
		d, err := ping.OpenTargetDir(a.Config.MonitorCustomTargetDir)
		if err != nil {
			return err
		}
		dir = &d
	}
	if a.Config.MonitorInfraTargetDir != "" {
		id, err := ping.OpenInfraTargetDir(a.Config.MonitorInfraTargetDir)
		if err != nil {
			return err
		}
		a.infraPingDir = &id
	}
	a.Custom = &ping.CustomStore{Store: a.Store}
	var extraClaims func() map[string]map[string]bool
	if a.Infra != nil {
		extraClaims = a.Infra.TargetAddrClaims
	}
	if a.Answered == nil {
		a.Answered = infra.NewAnswered(filepath.Join(a.Config.DataDir, "ping_answered.json"))
	}
	a.Ping = ping.NewRuntime(ping.Options{
		Answered:        a.Answered,
		Pinger:          a.Pinger,
		Reader:          client,
		Custom:          a.Custom,
		TargetDir:       dir,
		Players:         a.Players,
		Attributor:      infra.StoreAttributor{Store: a.Store},
		ActiveWorkspace: collect.StoreChecker(a.Store.Reader()),
		ExtraClaims:     extraClaims,
		Store:           a.Store,
		Interval:        a.Config.MonitorRefreshInterval.D(),
		RedactKey:       a.redactKey,
		Logger:          a.Logger,
	})
	a.History = &ping.Historian{
		Reader:     client,
		Windows:    a.Custom,
		Custom:     a.Custom,
		Attributor: infra.StoreAttributor{Store: a.Store},
		Store:      a.Store,
		Claims:     a.Ping.TargetClaims,
		Retention:  ping.MaxHistorySpan,
		Timeout:    5 * time.Second,
		Now:        time.Now,
	}
	// Finish wiring Historian defaults cleanly.
	a.History.Init()
	var pdir *players.TargetDir
	if a.Config.MonitorPlayerTargetDir != "" {
		pd, err := players.OpenTargetDir(a.Config.MonitorPlayerTargetDir)
		if err != nil {
			return err
		}
		pdir = &pd
	}
	// Players derive from the published Ping view and discovery inputs; FDB/ARP
	// are attached once collection runs.
	a.Players = &players.Runtime{
		Store:           a.Store,
		TargetDir:       pdir,
		ActiveWorkspace: collect.StoreChecker(a.Store.Reader()),
		Logger:          a.Logger,
	}
	a.Ping.SetPlayers(a.Players)
	// Player targets are checked for occupancy before any file write.
	a.Players.Validator = a.Ping
	a.Players.Ping = a.Ping
	a.Topology = &topology.Runtime{Store: a.Store, Recorder: &topology.Recorder{Store: a.Store}, Ping: a.Ping, Logger: a.Logger,
		// The Inspector excerpts the current-generation B2 snapshot (in
		// memory; nothing when B2 is off).
		Infra: func(ws string) (*infra.Snapshot, bool) {
			if a.Infra == nil {
				return nil, false
			}
			full, _, ok := a.Infra.GetPair(ws)
			return full.Snapshot, ok && full.Snapshot != nil
		},
		// C9 / C-R01: port counters read at the refresh and attributed
		// through the B0/B2 binding history (the Inspector GET only
		// serialises the published values).
		PortMetrics: infra.PortReader{Reader: client, Attributor: infra.StoreAttributor{Store: a.Store}, First: func(ws string) map[string]bool {
			if a.Ports == nil {
				return nil
			}
			return a.Ports.limited(ws)
		}}.Read}
	a.healthWake = make(chan struct{}, 1)
	a.Live = live.NewComposer(a.liveSources(), nil)
	return nil
}

// LiveComposeInterval is the unified snapshot composition tick: it only
// compares published versions, so it is cheap.
const LiveComposeInterval = 500 * time.Millisecond

// runLive composes the unified snapshot until ctx ends.
func (a *App) runLive(ctx context.Context) {
	t := time.NewTicker(LiveComposeInterval)
	defer t.Stop()
	for {
		a.Live.Compose()
		select {
		case <-ctx.Done():
			a.Live.Close()
			return
		case <-t.C:
		}
	}
}

// servePingCounters offers the counters of the dense pings to the local
// Prometheus. Without them the charts show the loss of the probes.
func (a *App) servePingCounters(ctx context.Context) {
	l, err := net.Listen("tcp", a.Config.PingListen)
	if err != nil {
		a.Logger.Warn("ping counters are not offered, charts show the loss of the 2 s probes", "error", err.Error())
		return
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", a.Pinger)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		a.Logger.Warn("ping counters stopped", "error", err.Error())
	}
}
