package app

import (
	"context"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// resumeWatch remembers which addresses the last Ping views reported down.
type resumeWatch map[string]map[string]bool // workspace -> address -> down

// step folds the current view of ws and returns the addresses that went
// from down to up. An unknown state proves neither: a down address stays
// remembered until it is seen up or leaves the view.
func (w resumeWatch) step(ws string, v *ping.View, now time.Time) []string {
	if v == nil || !validAt(v.ValidUntil, now) {
		return nil
	}
	up, down, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, t := range v.Targets {
		seen[t.Address] = true
		switch targetPingState(true, t, now) {
		case pingUpNow:
			up[t.Address] = true
		case pingDownNow:
			down[t.Address] = true
		}
	}
	var back []string
	was := w[ws]
	next := map[string]bool{}
	for a := range down {
		if !up[a] {
			next[a] = true
		}
	}
	for a := range was {
		switch {
		case up[a]:
			back = append(back, a)
		case seen[a]:
			next[a] = true
		}
	}
	w[ws] = next
	return back
}

// runCollectionResume polls a device again as soon as its Ping recovers.
func (a *App) runCollectionResume(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	w := resumeWatch{}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			list, err := a.alertScopes(ctx)
			if err != nil {
				continue
			}
			live := map[string]bool{}
			for _, s := range list {
				if !s.Active {
					continue
				}
				live[s.ID] = true
				v, _ := a.Ping.Get(s.ID)
				for _, addr := range w.step(s.ID, v, now) {
					if n := a.Collection.Resume(s.ID, addr); n > 0 {
						a.Logger.Info("device answers again; collecting now", "workspace", s.ID, "tasks", n)
					}
				}
			}
			for ws := range w {
				if !live[ws] {
					delete(w, ws)
				}
			}
		}
	}
}
