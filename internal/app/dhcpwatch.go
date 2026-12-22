package app

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/dhcp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// A full address pool looks like "connected, no network" to whoever joins
// next and is hard to trace. The pools are read in the background so the
// group hears about it before they run out.
const (
	dhcpWatchEvery = 5 * time.Minute
	dhcpWatchValid = 3 * dhcpWatchEvery
	dhcpPoolAlert  = 85 // percent of the usable addresses leased
	dhcpPoolClear  = 80
	// A handful of addresses (a management or transfer network) is often
	// full on purpose.
	dhcpPoolMinSize = 10
)

type dhcpPools struct {
	at    time.Time
	pools []dhcp.Pool
}

// dhcpWatch holds the last background reading of each Workspace.
type dhcpWatch struct {
	mu   sync.Mutex
	last map[string]dhcpPools
	// refused is the configuration whose login the server refused: trying
	// it again every few minutes could lock the account, so only another
	// configuration, or a read that works from the page, resumes.
	refused map[string]string
	// gen counts the configuration and lifecycle changes of each Workspace,
	// so a read that began before one is not kept after it.
	gen map[string]int
}

// forgetDHCP drops what was read from ws's DHCP source: its configuration
// or lifecycle changed, so a reading may belong to another server.
func (a *App) forgetDHCP(ws string) {
	if a.DHCP != nil {
		a.DHCP.Invalidate(ws)
	}
	w := &a.dhcpWatch
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gen == nil {
		w.gen = map[string]int{}
	}
	w.gen[ws]++
	delete(w.last, ws)
}

func dhcpLoginRefused(code string) bool {
	switch code {
	case dhcp.ErrNoPassword, dhcp.ErrNoUsername, dhcp.ErrLoginRejected, dhcp.ErrEnableFailed, dhcp.ErrHostKeyUntrusted, dhcp.ErrHostKeyMismatch:
		return true
	}
	return false
}

// runDHCPWatch reads the pools of every active Workspace until ctx ends.
func (a *App) runDHCPWatch(ctx context.Context) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.dhcpWatchOnce(ctx, time.Now())
		t.Reset(dhcpWatchEvery)
	}
}

func (a *App) dhcpWatchOnce(ctx context.Context, now time.Time) {
	list, err := a.Workspaces.List(ctx, nil)
	if err != nil {
		return
	}
	w := &a.dhcpWatch
	for _, ws := range list {
		if ws.Lifecycle != workspace.StateActive || ctx.Err() != nil {
			continue
		}
		w.mu.Lock()
		gen := w.gen[ws.ID]
		w.mu.Unlock()
		_, fp, err := a.DHCP.Provider(ctx, ws.ID)
		if err != nil {
			continue
		}
		w.mu.Lock()
		refused := w.refused[ws.ID] == fp
		w.mu.Unlock()
		read := a.DHCP.Dashboard
		if refused {
			read = func(ctx context.Context, ws string, _ bool) (dhcp.View, error) {
				return a.DHCP.CachedDashboard(ctx, ws)
			}
		}
		v, err := read(ctx, ws.ID, false)
		if err != nil {
			continue
		}
		w.mu.Lock()
		if w.last == nil {
			w.last, w.refused = map[string]dhcpPools{}, map[string]string{}
		}
		switch {
		case w.gen[ws.ID] != gen:
			// Changed while reading: the next round reads the new source.
		case !v.Configured:
			delete(w.last, ws.ID)
			delete(w.refused, ws.ID)
		case v.State == "valid" && v.Dashboard != nil:
			w.last[ws.ID] = dhcpPools{at: now, pools: v.Dashboard.Pools}
			delete(w.refused, ws.ID)
		case dhcpLoginRefused(v.Error):
			w.refused[ws.ID] = fp
		}
		w.mu.Unlock()
	}
}

// dhcpSignals reports the pools of ws that are nearly used up.
func (a *App) dhcpSignals(ws string, now time.Time) []notify.Signal {
	a.dhcpWatch.mu.Lock()
	defer a.dhcpWatch.mu.Unlock()
	last := a.dhcpWatch.last[ws]
	fresh := now.Sub(last.at) <= dhcpWatchValid
	out := make([]notify.Signal, 0, len(last.pools))
	seen := map[string]bool{}
	for _, p := range last.pools {
		// Kea subnets may share a display name: the subnet and the range tell
		// them apart, and the card shows the range.
		id := p.Name + "|" + p.Subnet + "|" + p.Range
		if p.Name == "" || seen[id] || p.Total-p.Excluded < dhcpPoolMinSize {
			continue
		}
		seen[id] = true
		s := notify.Signal{Key: "dhcp_pool:" + id, Category: notify.CategoryNetwork, Class: notify.ClassDHCPPool, Subject: p.Name,
			Status: notify.StatusUnknown, Detail: map[string]string{notify.DetailThreshold: strconv.Itoa(dhcpPoolAlert)}}
		if p.Range != "" {
			s.Detail[notify.DetailAddress] = p.Range
		}
		known := !slices.ContainsFunc(p.Unknown, func(k string) bool { return k == "total" || k == "leased" || k == "excluded" || k == "utilization" })
		if fresh && known {
			s.Detail[notify.DetailValue] = strconv.FormatFloat(p.Utilization, 'f', -1, 64)
			switch {
			case p.Utilization >= dhcpPoolAlert:
				s.Status = notify.StatusProblem
			case p.Utilization < dhcpPoolClear:
				s.Status = notify.StatusOK
			default:
				s.Status = notify.StatusHold
			}
		}
		out = append(out, s)
	}
	return out
}
