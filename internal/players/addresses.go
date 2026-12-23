package players

import (
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// A PC that got a new address keeps the old one in the gateway's ARP for
// minutes to hours, so its MAC shows two. V1 pinged both and kept the one
// that answers (filter_reachable_targets); V2 does the same with the
// player-ping probes: the seat keeps its address while that answers, and
// only when it does not are the other addresses probed as candidates.

// withCandidates is every player result of v, candidates included (the
// wireless devices without a seat are none).
func withCandidates(v *ping.View) []ping.Result {
	var c []ping.Result
	for _, r := range v.Candidates() {
		if r.Team != 0 {
			c = append(c, r)
		}
	}
	if len(c) == 0 {
		return v.Targets
	}
	return append(append(make([]ping.Result, 0, len(v.Targets)+len(c)), v.Targets...), c...)
}

// withCandidateTargets appends the candidates as probe-only targets.
func withCandidateTargets(ts []ping.Target, candidates []Entry) []ping.Target {
	if len(candidates) == 0 {
		return ts
	}
	have := make(map[string]bool, len(ts))
	for _, t := range ts {
		have[t.Address] = true
	}
	for _, e := range candidates {
		if have[e.Address] {
			continue
		}
		have[e.Address] = true
		t := TargetsFromEntries([]Entry{e})[0]
		t.Candidate = true
		ts = append(ts, t)
	}
	return ts
}

// chooseAddresses settles which address of a MAC with several represents
// its seat: the one the seat already has while it answers, otherwise one
// that answers, otherwise the one it had (it may be rebooting), otherwise
// the newest in ARP. While the chosen one does not answer, the others are
// candidates.
func (r *Runtime) chooseAddresses(ws string, gen int64, c Config, disc *DiscoverResult, results []ping.Result, srcErr string, now time.Time) {
	if len(disc.Alternates) == 0 {
		return
	}
	had := map[string]Entry{}
	r.mu.Lock()
	if st := r.ws[ws]; st != nil && st.gen == gen && st.seenGen == gen {
		for a, p := range st.seen {
			had[a] = p.e
		}
	}
	r.mu.Unlock()
	trusted := trustedResults(results, srcErr, now)
	answers := func(e Entry) bool {
		res, ok := trusted[okKey(e)]
		return ok && res.State != "down"
	}
	maxAge := c.ARPMaxAge
	if maxAge <= 0 {
		maxAge = 5 * time.Minute
	}
	for _, es := range [][]Entry{disc.Wired, disc.Wireless} {
		for i, first := range es {
			alts := disc.Alternates[first.Address]
			if len(alts) == 0 || alts[0].Network != first.Network {
				continue
			}
			options := append([]Entry{first}, alts...)
			pick, current := 0, -1
			for j, o := range options {
				if p, ok := had[o.Address]; ok && p.Team == o.Team && p.Seat == o.Seat && p.Network == o.Network {
					current = j
					break
				}
			}
			if current >= 0 {
				pick = current
			}
			if !answers(options[pick]) {
				for j, o := range options {
					if answers(o) {
						pick = j
						break
					}
				}
			}
			chosen := options[pick]
			es[i] = chosen
			if at := disc.ARPObservedAt[chosen.Address]; pick != 0 && !at.IsZero() {
				disc.EarliestExp = minExp(disc.EarliestExp, at.Add(maxAge))
			}
			if !answers(chosen) {
				for j, o := range options {
					if j != pick {
						disc.Candidates = append(disc.Candidates, o)
					}
				}
			}
		}
	}
}
