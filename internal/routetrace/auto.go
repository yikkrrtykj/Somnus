package routetrace

import (
	"context"
	"slices"
	"time"
)

// The normal ways are found by the server itself, while the network is fine:
// nobody thinks of it before the game is slow. What a good day looks like:
//
//   - the target answered for ten minutes, lost at most one ping in a
//     hundred, and its latency kept to a narrow band;
//   - the trace reached it, as fast as its pings;
//   - it is not clearly slower than the fastest normal way known. A carrier
//     that goes a longer way for days is steady too, and still not normal.
//
// A carrier has more than one good way, so several are kept and a run is
// compared with the nearest. A way marked by hand is left alone.
const (
	readEvery = 10 * time.Second
	steadyFor = 10 * time.Minute
	// steadyLoss is the most that may be lost in that time.
	steadyLoss = 0.01
	// again is when the way is looked at again, retry when the last look was
	// good for nothing. apart is between two traces, whatever their targets.
	again = 2 * time.Hour
	retry = 30 * time.Minute
	apart = time.Minute
)

// Reading is how a target answers its pings now. Without a latency or a loss
// nothing is known.
type Reading struct {
	Key, Address string
	Up           bool
	RTTms, Loss  *float64
}

// track is how a target answered lately.
type track struct {
	address   string
	at        []time.Time
	rtt, loss []float64
	// wait is until when it is left alone, after a trace that was no good.
	wait time.Time
}

// add takes a reading. One that does not answer, or an address of its own,
// begins anew, and so does a minute without any.
func (t *track) add(now time.Time, r Reading) {
	n := len(t.at)
	if !r.Up || r.Address != t.address || n > 0 && (now.Sub(t.at[n-1]) > time.Minute || now.Before(t.at[n-1])) {
		*t = track{address: r.Address, wait: t.wait}
	}
	if !r.Up || r.RTTms == nil || r.Loss == nil {
		return
	}
	t.at, t.rtt, t.loss = append(t.at, now), append(t.rtt, *r.RTTms), append(t.loss, *r.Loss)
	old := 0
	for now.Sub(t.at[old]) > steadyFor+readEvery {
		old++
	}
	t.at, t.rtt, t.loss = t.at[old:], t.rtt[old:], t.loss[old:]
}

// steady returns the usual latency when the target has been fine all along.
func (t *track) steady(now time.Time) (float64, bool) {
	// A few readings may be missing: a trace holds up the next.
	if len(t.at) < int(steadyFor/readEvery)*4/5 || now.Sub(t.at[0]) < steadyFor {
		return 0, false
	}
	lost := 0.0
	for _, l := range t.loss {
		lost += l
	}
	v := slices.Sorted(slices.Values(t.rtt))
	if lost/float64(len(t.loss)) > steadyLoss || slower(v[len(v)/10], v[len(v)*9/10]) {
		return 0, false
	}
	return v[len(v)/2], true
}

// Auto keeps the normal ways of the targets until ctx ends. read tells how
// the targets of the Workspaces answer; failed gets what could not be kept.
func (s *Service) Auto(ctx context.Context, read func(context.Context) map[string][]Reading, failed func(ws string, err error)) {
	t := time.NewTicker(readEvery)
	defer t.Stop()
	w := watch{s: s, tracks: map[[2]string]*track{}}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if ws, err := w.step(ctx, read(ctx)); err != nil && ctx.Err() == nil {
				failed(ws, err)
			}
		}
	}
}

// watch is the state of Auto.
type watch struct {
	s      *Service
	tracks map[[2]string]*track // by Workspace and target key
	last   time.Time
}

// step takes one reading of every target, and traces the one that has waited
// longest when it is time for one.
func (w *watch) step(ctx context.Context, all map[string][]Reading) (string, error) {
	if all == nil {
		return "", nil // not read, which says nothing of the targets
	}
	now := w.s.Now()
	tracks := map[[2]string]*track{}
	for ws, readings := range all {
		for _, r := range readings {
			id := [2]string{ws, r.Key}
			t := w.tracks[id]
			if t == nil {
				t = &track{address: r.Address}
			}
			t.add(now, r)
			tracks[id] = t
		}
	}
	w.tracks = tracks // those that are gone are forgotten
	if d := now.Sub(w.last); d >= 0 && d < apart {
		return "", nil
	}
	var next [2]string
	var usual float64
	var due time.Time
	lines := map[string][]Line{}
	for id, t := range tracks {
		rtt, ok := t.steady(now)
		if !ok || t.wait.After(now) {
			continue
		}
		if _, ok := lines[id[0]]; !ok {
			l, err := w.s.Lines(ctx, id[0])
			if err != nil {
				return id[0], err
			}
			lines[id[0]] = l
		}
		r := w.s.Book.Get(id[0], id[1])
		if r.manual() {
			continue
		}
		// Due at once without a normal way, or with that of another venue.
		var at time.Time
		if len(r.Normals) > 0 && !r.stale(t.address, lines[id[0]]) {
			at = r.Normals[0].At.Add(again)
			if at.After(now) && !r.Normals[0].At.After(now) {
				continue
			}
		}
		if next[1] == "" || at.Before(due) {
			next, usual, due = id, rtt, at
		}
	}
	if next[1] == "" {
		return "", nil
	}
	w.last = now
	kept, err := w.s.learn(ctx, next[0], next[1], usual)
	if !kept {
		tracks[next].wait = now.Add(retry)
	}
	return next[0], err
}

// stale reports normal ways that are those of another address or of a line
// that is not there any more: another venue, another carrier.
func (r Record) stale(address string, lines []Line) bool {
	return len(r.Normals) > 0 && (r.Normals[0].Address != address || gone(r.Normals[0].Line, lines))
}

func gone(l *Line, lines []Line) bool {
	return l != nil && !slices.ContainsFunc(lines, func(x Line) bool { return sameLine(*l, x) })
}

// sameLine goes by the router behind the line: a name is used again at the
// next venue.
func sameLine(a, b Line) bool {
	if a.Gateway != "" && b.Gateway != "" {
		return a.Gateway == b.Gateway
	}
	return a.Name == b.Name
}

// learn traces a target that has been steady and keeps the way as a normal
// one if it is. usual is the latency of its pings.
func (s *Service) learn(ctx context.Context, ws, key string, usual float64) (bool, error) {
	run, lines, err := s.trace(ctx, ws, key, true)
	if err != nil {
		if codeOf(err) != "" {
			err = nil // busy, no probe, removed meanwhile: another time
		}
		return false, err
	}
	end := run.end()
	if end == nil || end.RTTms == nil || end.Answered*5 < end.Sent*4 || slower(usual, *end.RTTms) {
		return false, nil
	}
	kept := false
	err = s.Book.change(ws, key, func(r *Record) error {
		kept = r.learn(run, *end.RTTms, lines)
		if !kept {
			return errUnchanged
		}
		return nil
	})
	return kept && err == nil, err
}

// learn adds a run to the normal ways, the newest first. It reports whether
// it is one.
func (r *Record) learn(run Run, rtt float64, lines []Line) bool {
	if r.manual() {
		return false // marked meanwhile
	}
	if r.stale(run.Address, lines) {
		r.Normals, r.Fastest = nil, 0
	}
	if len(r.Normals) > 0 {
		// The line that stands in for the usual one is not the usual one.
		if n := r.Normals[0].Line; n != nil && run.Line != nil && !sameLine(*n, *run.Line) {
			return false
		}
		if slower(r.Fastest, rtt) {
			return false
		}
		r.Fastest = min(r.Fastest, rtt)
	} else {
		r.Fastest = rtt
	}
	keep := []Run{run}
	for _, n := range r.Normals {
		// The same way again, or one that proves to be slow.
		if d := Compare(n, run); d.First == 0 && len(n.Hops) == len(run.Hops) || slower(r.Fastest, *n.end().RTTms) {
			continue
		}
		keep = append(keep, n)
	}
	r.Normals, r.Auto = keep[:min(len(keep), maxNormals)], true
	return true
}
