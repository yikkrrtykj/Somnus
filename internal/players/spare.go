package players

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// A stage may have a spare switch whose ports carry the same "team X-Y"
// descriptions as the one in use. The seat is where its PC is:
//
//   - a port that is down is no candidate while another one is up;
//   - of several ports that are up, the one with a PC (a MAC with an address);
//   - with a PC on more than one of them, the seat stays where it was, or is
//     on the first one by address when it was on neither, and is marked;
//   - one PC seen on two ports was moved: the later sight counts;
//   - what could not be read changes nothing.

// portRef is a port by its lasting identity.
type portRef struct{ device, port string }

type pcCand struct {
	mac   string
	arpAt time.Time
}

type pcOnPort struct {
	mac  string
	seen time.Time
}

// movedAfter is how much later a PC has to be seen on another port to have
// been moved there: two reads of the seat lane.
const movedAfter = 2 * collect.SeatFDBPeriod

func portKey(p collect.DeviceSeatPort) string { return p.Address + "#" + strconv.Itoa(p.IfIndex) }

// severalPorts are the seats described on more than one port, but for those
// whose port is configured: that one is the seat's.
func severalPorts(list []collect.DeviceSeatPort, configured map[SeatKey]SeatPort) map[SeatKey][]collect.DeviceSeatPort {
	bySeat := map[SeatKey][]collect.DeviceSeatPort{}
	taken := map[string]bool{}
	for _, sp := range configured {
		taken[sp.Device+"#"+strconv.Itoa(sp.IfIndex)] = true
	}
	for _, p := range list {
		k := SeatKey{Team: p.Team, Seat: p.Seat}
		if _, fixed := configured[k]; !fixed && !taken[portKey(p)] {
			bySeat[k] = append(bySeat[k], p)
		}
	}
	for k, ps := range bySeat {
		if len(ps) < 2 {
			delete(bySeat, k)
			continue
		}
		sort.SliceStable(ps, func(i, j int) bool {
			if ps[i].Address != ps[j].Address {
				return ps[i].Address < ps[j].Address
			}
			return ps[i].IfIndex < ps[j].IfIndex
		})
	}
	return bySeat
}

// pcsOnPorts finds the PCs on the ports of several. ok is false when it
// could not be read.
func pcsOnPorts(ctx context.Context, ws string, several map[SeatKey][]collect.DeviceSeatPort, cands []pcCand, fdb FDBLookup, pol inventory.FDBEvidencePolicy, now time.Time) (pcs map[string][]pcOnPort, ok bool) {
	if fdb == nil {
		return nil, false
	}
	meta := map[string]SeatPortMeta{}
	for _, ps := range several {
		for _, p := range ps {
			meta[portKey(p)] = SeatPortMeta{DeviceID: p.DeviceID, PortID: p.PortID}
		}
	}
	pcs = map[string][]pcOnPort{}
	for _, c := range cands {
		locs, err := fdb.LookupFDBEvidence(ctx, ws, c.mac, pol, now)
		if err != nil {
			return nil, false
		}
		for _, l := range locs {
			pk := l.Address + "#" + strconv.Itoa(l.IfIndex)
			m, candidate := meta[pk]
			if !candidate || l.Evidence.Level != inventory.FDBConfirmed && l.Evidence.Level != inventory.FDBSuspected || !stableOnSeat(l, m, time.Time{}) {
				continue
			}
			pcs[pk] = append(pcs[pk], pcOnPort{c.mac, l.ObservedAt})
		}
	}
	return pcs, true
}

// choosePort returns the port of a seat, and the port with another PC (-1:
// none). known: pcs is what was read.
func choosePort(ports []collect.DeviceSeatPort, pcs map[string][]pcOnPort, known bool, current portRef) (chosen, other int) {
	at := -1
	for i, p := range ports {
		if current.port != "" && p.DeviceID == current.device && p.PortID == current.port {
			at = i
		}
	}
	if !known {
		return max(at, 0), -1
	}
	var up, taken []int
	for i, p := range ports {
		if p.OperStatus != 0 && p.OperStatus != 1 {
			continue
		}
		up = append(up, i)
		if len(pcs[portKey(p)]) > 0 {
			taken = append(taken, i)
		}
	}
	taken = withoutMoved(ports, pcs, taken)
	prefer := func(of []int) int {
		for _, i := range of {
			if i == at {
				return i
			}
		}
		return of[0]
	}
	switch {
	case len(taken) > 1:
		chosen = prefer(taken)
		for _, i := range taken {
			if i != chosen && !samePCs(pcs[portKey(ports[i])], pcs[portKey(ports[chosen])]) {
				return chosen, i
			}
		}
		return chosen, -1
	case len(taken) == 1:
		return taken[0], -1
	case len(up) > 0:
		return prefer(up), -1
	}
	return max(at, 0), -1
}

// withoutMoved leaves out the ports whose PCs were all seen later on
// another of the ports.
func withoutMoved(ports []collect.DeviceSeatPort, pcs map[string][]pcOnPort, taken []int) []int {
	var out []int
	for _, i := range taken {
		stays := false
		for _, pc := range pcs[portKey(ports[i])] {
			moved := false
			for _, j := range taken {
				for _, q := range pcs[portKey(ports[j])] {
					moved = moved || j != i && q.mac == pc.mac && q.seen.Sub(pc.seen) > movedAfter
				}
			}
			stays = stays || !moved
		}
		if stays {
			out = append(out, i)
		}
	}
	return out
}

func samePCs(a, b []pcOnPort) bool {
	in := map[string]bool{}
	for _, p := range b {
		in[p.mac] = true
	}
	for _, p := range a {
		if !in[p.mac] {
			return false
		}
	}
	return true
}
