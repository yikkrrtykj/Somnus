package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/yikkrrtykj/somnus/internal/infra"
	"github.com/yikkrrtykj/somnus/internal/notify"
	"github.com/yikkrrtykj/somnus/internal/ping"
	"github.com/yikkrrtykj/somnus/internal/timefmt"
)

// What stops the monitor itself: no room on the disk, no new Ping data, and
// a clock that was set back. Each shows on System Health and has an alert,
// since nothing else tells of a monitor that has gone quiet.

// ---- Disk ------------------------------------------------------------------

type diskSpace struct {
	Free  uint64 `json:"free_bytes"`
	Total uint64 `json:"total_bytes"`
}

const gib = 1 << 30

// diskFullBelow is where writes begin to fail soon.
const diskFullBelow = 200 << 20

func diskOf(dir string) (d diskSpace, ok bool) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil || fs.Blocks == 0 {
		return d, false
	}
	return diskSpace{Free: fs.Bavail * uint64(fs.Bsize), Total: fs.Blocks * uint64(fs.Bsize)}, true
}

// low is the free space below which there is an alert: a tenth of the disk,
// at least 1 and at most 5 GiB (half of a disk too small for that). It comes
// long before the disk is full, because an alert has to be stored to be sent.
func (d diskSpace) low() uint64 {
	return min(max(min(d.Total/10, 5*gib), gib), d.Total/2)
}

func (d diskSpace) status() notify.Status {
	switch low := d.low(); {
	case d.Free < low:
		return notify.StatusProblem
	case d.Free < low+low/5:
		return notify.StatusHold
	}
	return notify.StatusOK
}

// ---- Ping data -------------------------------------------------------------

// samplingLate is how old the newest Ping sample of all may be. The slowest
// targets are read every five seconds.
const samplingLate = 30 * time.Second

// samplingOf tells whether Ping data still arrives, and if not, what most
// likely stopped.
func samplingOf(v *ping.View, now time.Time) (notify.Status, string) {
	watched, probe := 0, 0
	for _, t := range v.Targets {
		if t.Scope != "ok" || t.Reason == infra.ReasonNeverAnswered {
			continue
		}
		watched++
		if t.SampleAt != nil {
			if at, err := timefmt.Parse(*t.SampleAt); err == nil && now.Sub(at) <= samplingLate {
				return notify.StatusOK, ""
			}
		}
		if t.Reason == "scrape_failed" || t.Reason == "probe_missing_at_scrape" {
			probe++
		}
	}
	if watched == 0 {
		return notify.StatusUnknown, ""
	}
	if at, err := timefmt.Parse(v.ComputedAt); err == nil && now.Sub(at) > 2*samplingLate {
		return notify.StatusProblem, notify.StoppedMonitor
	}
	for job, e := range v.SourceErrors {
		if e != "" && !pingNonProm[job] {
			return notify.StatusProblem, notify.StoppedPrometheus
		}
	}
	if probe > 0 {
		return notify.StatusProblem, notify.StoppedProbe
	}
	return notify.StatusProblem, notify.StoppedData
}

// ---- Clock -----------------------------------------------------------------

const (
	clockEvery = 5 * time.Second
	// clockStep: Prometheus goes on stamping with the old time when the clock
	// is set back, until that time comes round again. A shorter wait than its
	// restart is waited out.
	clockStep = 20 * time.Second
	// clockSlack: smaller steps pass by themselves before anybody notices.
	clockSlack = 2 * time.Minute
	// clockSure is how long the stored data has to lie ahead before it is
	// corrected: a server without a clock battery starts in the past until
	// it reaches a time server.
	clockSure = time.Minute
	// clockMost is the largest step that is corrected. More is no time zone
	// taken for another; it is told and left to a person.
	clockMost = 26 * time.Hour
)

// clockGuard finds a clock that was set back (storage.ShiftFuture).
type clockGuard struct {
	mu    sync.Mutex
	ahead time.Duration // how far the stored data lies ahead now
	since time.Time     // when that was first seen
	back  time.Duration // to be corrected once everything has stopped
	tried bool          // it cannot be corrected
}

// see takes one reading and reports whether it is time to correct it.
func (g *clockGuard) see(ahead time.Duration, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ahead <= clockSlack {
		g.ahead, g.since, g.tried = 0, time.Time{}, false
		return false
	}
	g.ahead = ahead
	if g.since.IsZero() {
		g.since = now
	}
	return !g.tried && ahead <= clockMost && now.Sub(g.since) >= clockSure
}

func (g *clockGuard) giveUp() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tried = true
}

func (g *clockGuard) read() time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ahead
}

// watchClock stops the service when its data has to be corrected: only then
// is nobody else writing, and no part of it remembers a time to come. systemd
// starts it again.
func (a *App) watchClock(ctx context.Context, stop func()) {
	t := time.NewTicker(clockEvery)
	defer t.Stop()
	last := time.Now()
	for {
		now := time.Now()
		// The difference to the clock that only runs forward.
		step := now.Round(0).Sub(last.Round(0)) - now.Sub(last)
		last = now
		if step.Abs() >= clockStep {
			a.Logger.Warn("the server clock was set", "by", step.Round(time.Second).String())
			if a.epochs != nil {
				a.epochs.ClockSet(step)
			}
			if step < 0 {
				a.restartPrometheus(ctx)
			}
		}
		if step <= -clockSlack && a.stopFor(ctx, now, -step) {
			stop()
			return
		}
		ahead, err := a.Store.Ahead(ctx, now)
		if err != nil && ctx.Err() == nil {
			a.Logger.Warn("clock check failed", "error", err.Error())
		}
		if err == nil && a.clock.see(ahead, now) {
			// It happened before this program started.
			if a.stopFor(ctx, now, ahead) {
				a.restartPrometheus(ctx)
				stop()
				return
			}
			a.clock.giveUp()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// stopFor tries the correction and, when it works, notes it for correctClock.
func (a *App) stopFor(ctx context.Context, now time.Time, back time.Duration) bool {
	if _, err := a.Store.ShiftFuture(ctx, now, back, true); err != nil {
		a.Logger.Error("stored times cannot be corrected", "error", err.Error())
		return false
	}
	a.clock.mu.Lock()
	a.clock.back = back
	a.clock.mu.Unlock()
	a.Logger.Warn("the clock was set back: stopping to correct the stored times", "by", back.Round(time.Second).String())
	return true
}

// restartPrometheus ends the Prometheus of this installation; systemd starts
// it again.
func (a *App) restartPrometheus(ctx context.Context) {
	if a.Config.OwnPrometheus == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+a.Config.OwnPrometheus+"/-/quit", nil)
	if err == nil {
		var resp *http.Response
		if resp, err = (&http.Client{Transport: &http.Transport{}}).Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = errors.New(resp.Status)
			}
		}
	}
	if err != nil {
		a.Logger.Warn("Prometheus not restarted", "error", err.Error())
		return
	}
	a.Logger.Info("Prometheus restarted after the clock was set back")
}

// correctClock runs after every worker has ended.
func (a *App) correctClock(ctx context.Context) {
	a.clock.mu.Lock()
	back := a.clock.back
	a.clock.mu.Unlock()
	if back <= 0 {
		return
	}
	n, err := a.Store.ShiftFuture(ctx, time.Now(), back, false)
	if err != nil {
		a.Logger.Error("stored times not corrected", "error", err.Error())
		return
	}
	if err := notify.ShiftSeen(filepath.Join(a.Config.DataDir, seenFileName), time.Now(), back); err != nil {
		a.Logger.Warn("seen devices not corrected", "error", err.Error())
	}
	a.Logger.Info("stored times corrected", "by", back.Round(time.Second).String(), "rows", n)
}

// ---- Alerts and System Health ----------------------------------------------

func (a *App) selfSignals(ws string, now time.Time) []notify.Signal {
	mk := func(class string, st notify.Status, d map[string]string) notify.Signal {
		return notify.Signal{Key: notify.CategoryWANData + ":" + class, Category: notify.CategoryWANData, Class: class, Subject: "Somnus", Status: st, Detail: d}
	}
	var out []notify.Signal
	if d, ok := diskOf(a.Config.DataDir); ok {
		out = append(out, mk(notify.ClassMonitorDisk, d.status(), map[string]string{notify.DetailValue: gigabytes(d.Free), notify.DetailTotal: gigabytes(d.Total)}))
	}
	if a.Ping != nil {
		if v, ok := a.Ping.Get(ws); ok {
			st, why := samplingOf(v, now)
			var d map[string]string
			if why != "" {
				d = map[string]string{notify.DetailStopped: why}
			}
			out = append(out, mk(notify.ClassMonitorData, st, d))
		}
	}
	clock, d := notify.StatusOK, map[string]string(nil)
	if ahead := a.clock.read(); ahead > clockMost {
		clock, d = notify.StatusProblem, map[string]string{notify.DetailValue: strconv.Itoa(int(ahead.Hours()))}
	}
	return append(out, mk(notify.ClassMonitorClock, clock, d))
}

func gigabytes(n uint64) string { return strconv.FormatFloat(float64(n)/gib, 'f', 1, 64) }

// sendingState is how the Feishu cards of ws fare, on System Health: with a
// webhook that is no longer valid the group stays quiet, as if all were well.
func sendingState(state, code string) componentState {
	switch state {
	case notify.DeliveringOK:
		return componentState{State: "ok"}
	case notify.DeliveringFailed:
		return componentState{State: "down", Reason: "feishu_failed:" + code}
	case notify.DeliveringRetrying:
		return componentState{State: "degraded", Reason: "feishu_retrying:" + code}
	case notify.DeliveringUntried:
		return componentState{State: "unknown", Reason: "feishu_untried"}
	}
	return componentState{State: "disabled", Reason: cmp.Or(code, "feishu_off")}
}

// selfStates are the same three on System Health, and the Feishu cards.
func (a *App) selfStates(ws string, now time.Time, hb *healthBody) {
	if d, ok := diskOf(a.Config.DataDir); ok {
		hb.Components["disk"] = d
		st := componentState{State: "ok"}
		switch {
		case d.Free < diskFullBelow:
			st = componentState{State: "down", Reason: "disk_full"}
		case d.Free < d.low():
			st = componentState{State: "degraded", Reason: "disk_low"}
		}
		hb.ComponentStates["disk"] = st
	}
	if a.Ping != nil {
		st := componentState{State: "unknown", Reason: "not_yet_published"}
		if v, ok := a.Ping.Get(ws); ok {
			switch s, why := samplingOf(v, now); s {
			case notify.StatusOK:
				st = componentState{State: "ok"}
			case notify.StatusProblem:
				st = componentState{State: "down", Reason: "stopped_" + why}
			default:
				st = componentState{State: "disabled", Reason: "no_ping_targets"}
			}
		}
		hb.ComponentStates["sampling"] = st
	}
	st := componentState{State: "ok"}
	if ahead := a.clock.read(); ahead > clockMost {
		st = componentState{State: "down", Reason: "clock_wrong"}
	} else if ahead > 0 {
		st = componentState{State: "degraded", Reason: "clock_set_back"}
	}
	hb.ComponentStates["clock"] = st
	if a.Notify != nil {
		hb.ComponentStates["feishu"] = sendingState(a.Notify.Delivering(ws))
	}
}
