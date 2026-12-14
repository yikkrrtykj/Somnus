package players

import (
	"errors"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
)

// RC.4 R01: contradicting identity evidence ends an old player binding
// before any retention, also while discovery is incomplete. Each case
// checks the published target file, the online count of the seat view
// and the seat's entries (what the trend and averages are read from).

// online counts the seats the event screen counts as online.
func (g *graceRig) online() int {
	p, ok := g.pl.Get(gWS)
	if !ok {
		g.t.Fatal("no players view")
	}
	n := 0
	for _, tm := range p.Teams {
		for _, s := range tm.Seats {
			switch s.Status {
			case StatusOnline, StatusLoss, StatusLatency:
				n++
			}
		}
	}
	return n
}

// entryAddrs returns the addresses of a seat's entries.
func (g *graceRig) entryAddrs(team, n int) []string {
	_, es := g.seat(team, n)
	var out []string
	for _, e := range es {
		out = append(out, e.Address)
	}
	return out
}

// startOnline: gMAC1 on seat 1-1 at gIP1, probed and online.
func startOnline(t *testing.T) *graceRig {
	g := newGraceRig(t, graceCfg)
	g.on(gIP1, gMAC1, 1)
	g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}}
	g.refresh()
	if !g.published(gIP1) || g.online() != 1 {
		t.Fatalf("baseline: published=%v online=%d", g.published(gIP1), g.online())
	}
	return g
}

func TestR01IdentityBeforeRetention(t *testing.T) {
	fdbDown := errors.New("snmp timeout")

	// Control: the same incomplete discovery without contradicting
	// evidence keeps the earlier binding. Without it the cases below would
	// pass even if nothing was ever carried.
	t.Run("control_incomplete_carries", func(t *testing.T) {
		g := startOnline(t)
		g.arp.rows = nil
		g.fdb.err = fdbDown
		g.at(10 * time.Second)
		g.refresh()
		if !g.published(gIP1) || !g.attributed(gIP1, 1, 1) {
			t.Fatal("control: an uncontradicted player must be carried through an incomplete discovery")
		}
	})

	// 1. The old address is taken by a staff device while the FDB lookup
	// fails: ARP shows another MAC on it; it answers pings.
	t.Run("staff_device_takes_ip_fdb_failed", func(t *testing.T) {
		g := startOnline(t)
		g.fdb.err = fdbDown
		g.arp.rows = []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: gIP1, MAC: gMAC2, ObservedAt: g.now, Confirmed: true}}
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}}
		g.at(10 * time.Second)
		g.refresh()
		if g.published(gIP1) || g.attributed(gIP1, 1, 1) || g.online() != 0 {
			t.Fatalf("staff device counted as the player: published=%v online=%d", g.published(gIP1), g.online())
		}
	})

	// 2. The player's MAC got a new address while another switch's
	// discovery is incomplete: the old address is not kept.
	t.Run("mac_new_ip_other_switch_incomplete", func(t *testing.T) {
		g := startOnline(t)
		g.fdb.err = fdbDown
		g.arp.rows = []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: gIP2, MAC: gMAC1, ObservedAt: g.now, Confirmed: true}}
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}} // something still answers there
		g.at(10 * time.Second)
		g.refresh()
		if g.published(gIP1) || g.attributed(gIP1, 1, 1) {
			t.Fatal("old address carried after the player's MAC moved to a new address")
		}
		if g.online() != 0 {
			t.Fatalf("an unconfirmed new address counted online: %d", g.online())
		}
	})

	// 3. The old address still pings but answers with another MAC
	// (complete discovery, no FDB for the new MAC on any seat port).
	t.Run("ip_pings_mac_changed", func(t *testing.T) {
		g := startOnline(t)
		g.arp.rows = []collect.ARPEvidenceEntry{{Address: "192.0.2.2", IP: gIP1, MAC: gMAC2, ObservedAt: g.now, Confirmed: true}}
		g.fdb.byMAC = map[string][]collect.FDBEvidenceLocation{}
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}}
		g.at(10 * time.Second)
		g.refresh()
		if g.published(gIP1) || g.online() != 0 {
			t.Fatalf("a reachable address of another device kept the seat online: published=%v online=%d", g.published(gIP1), g.online())
		}
	})

	// 4. Old identity data and the new identity's current data at once:
	// the seat shows only the new address; the old address's RTT and its
	// mean are not the seat's.
	t.Run("old_and_new_identity_data", func(t *testing.T) {
		g := startOnline(t)
		g.gone()
		g.on(gIP2, gMAC1, 1)
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now.Add(-time.Second), g.now}}
		g.ping.res[gIP2] = graceRes{1, 1, "up", []time.Time{g.now}}
		g.at(10 * time.Second)
		g.refresh()
		addrs := g.entryAddrs(1, 1)
		if len(addrs) != 1 || addrs[0] != gIP2 {
			t.Fatalf("seat entries %v, want only the new address", addrs)
		}
		if g.published(gIP1) || !g.published(gIP2) || g.online() != 1 {
			t.Fatalf("published old=%v new=%v online=%d", g.published(gIP1), g.published(gIP2), g.online())
		}
	})

	// 5. Restart inside the grace: a new process with incomplete discovery
	// trusts nothing it did not discover, even if the address answers.
	t.Run("restart_inside_grace", func(t *testing.T) {
		g := newGraceRig(t, graceCfg)
		g.fdb.err = fdbDown
		g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now.Add(-60 * time.Second), g.now}}
		g.refresh()
		if g.published(gIP1) || g.online() != 0 {
			t.Fatalf("restarted process restored an undiscovered address: published=%v online=%d", g.published(gIP1), g.online())
		}
	})
}
