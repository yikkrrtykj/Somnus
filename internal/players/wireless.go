package players

import (
	"net/netip"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// The devices in the wireless ranges. V1 scanned the ranges and gave every
// address that answered a team and a seat by counting, which said nothing
// about who it was. Here a device has a seat only when its MAC is the one
// of a seat; a phone on a cable and on WiFi shows two different MACs, so it
// stays without one. The list says which addresses are there, and the probe
// says which of them answer.

// Guest is an address in the wireless ranges that belongs to no seat.
type Guest struct {
	Address string
	MAC     string
	// SeenAt is when a gateway last listed it.
	SeenAt time.Time
}

// MaxGuests bounds the probed wireless devices of one Workspace (V1
// PLAYER_WIRELESS_SCAN_MAX_HOSTS).
const MaxGuests = 512

// sortGuests orders by address and cuts to MaxGuests, dropping the ones
// listed longest ago.
func sortGuests(gs []Guest) []Guest {
	if len(gs) > MaxGuests {
		sort.Slice(gs, func(i, j int) bool {
			if !gs[i].SeenAt.Equal(gs[j].SeenAt) {
				return gs[i].SeenAt.After(gs[j].SeenAt)
			}
			return addrLess(gs[i].Address, gs[j].Address)
		})
		gs = gs[:MaxGuests]
	}
	sort.Slice(gs, func(i, j int) bool { return addrLess(gs[i].Address, gs[j].Address) })
	return gs
}

func addrLess(a, b string) bool {
	x, _ := netip.ParseAddr(a)
	y, _ := netip.ParseAddr(b)
	return x.Less(y)
}

// withGuests appends the devices as probe-only targets: no row, no count
// and no alert comes from them.
func withGuests(ts []ping.Target, gs []Guest) []ping.Target {
	have := make(map[string]bool, len(ts))
	for _, t := range ts {
		have[t.Address] = true
	}
	for _, g := range gs {
		if have[g.Address] {
			continue
		}
		ts = append(ts, ping.Target{Key: infra.PlayerPingJob + "|" + g.Address, Job: infra.PlayerPingJob, Category: ping.CategoryPlayer,
			Group: ping.GroupPlayer, Name: g.Address, Address: g.Address, Origin: ping.OriginPlayer, Network: NetworkWireless, Scope: "ok", Candidate: true})
	}
	return ts
}

// keepWireless records the devices disc found and returns the ones to
// probe. A discovery that could not read everything keeps the earlier list.
func (r *Runtime) keepWireless(ws string, gen int64, disc *DiscoverResult) []Guest {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.ws[ws]
	if st == nil || st.gen != gen {
		return nil
	}
	if !disc.Incomplete {
		st.guests, st.wireless = disc.Guests, map[string]string{}
		for a, m := range disc.MACs {
			if contains(st.cfg.WirelessCIDRs, a) {
				st.wireless[a.String()] = m
			}
		}
	}
	return st.guests
}

// WirelessDevice is one device in the wireless ranges. Team and Seat are 0
// when nothing says whose it is.
type WirelessDevice struct {
	Address string `json:"address"`
	MAC     string `json:"mac"`
	Team    int    `json:"team"`
	Seat    int    `json:"seat"`
	// State is the probe's: up, degraded, down, or unknown without a
	// current sample.
	State string   `json:"state"`
	RTTms *float64 `json:"rtt_ms"`
	Loss  *float64 `json:"loss"`
}

// WirelessDevices lists the devices in the wireless ranges of ws, by
// address; ok is false when no wireless range is configured.
func (r *Runtime) WirelessDevices(ws string) (out []WirelessDevice, ranges []netip.Prefix, ok bool) {
	r.mu.Lock()
	st := r.ws[ws]
	if st == nil || len(st.cfg.WirelessCIDRs) == 0 {
		r.mu.Unlock()
		return nil, nil, false
	}
	ranges = st.cfg.WirelessCIDRs
	mac := make(map[string]string, len(st.wireless))
	for a, m := range st.wireless {
		mac[a] = m
	}
	targets := append([]ping.Target(nil), st.targets...)
	r.mu.Unlock()

	now := r.now()
	results := map[string]ping.Result{}
	if r.Ping != nil {
		if v, ok := r.Ping.Get(ws); ok && v.SourceErrors[infra.PlayerPingJob] == "" && v.ValidUntilTime().After(now) {
			for _, rs := range [][]ping.Result{v.Targets, v.Candidates()} {
				for _, x := range rs {
					if x.Job == infra.PlayerPingJob && !x.Expired(now) {
						results[x.Address] = x
					}
				}
			}
		}
	}
	out = []WirelessDevice{}
	for _, t := range targets {
		a, err := netip.ParseAddr(t.Address)
		if err != nil || !contains(ranges, a) || t.Candidate && t.Team != 0 {
			continue
		}
		d := WirelessDevice{Address: t.Address, MAC: mac[t.Address], Team: t.Team, Seat: t.Seat, State: "unknown"}
		if x, ok := results[t.Address]; ok {
			switch x.State {
			case "up", "degraded", "down":
				d.State, d.RTTms, d.Loss = x.State, x.RTTms, x.Loss
			}
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return addrLess(out[i].Address, out[j].Address) })
	return out, ranges, true
}
