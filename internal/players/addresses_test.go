package players

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// step shows the gateway's ARP (ips, all with the PC's MAC), the addresses
// that answer, and refreshes like production: 5 s apart.
func (g *graceRig) step(arp []string, up ...string) {
	g.t.Helper()
	g.at(5 * time.Second)
	g.gone()
	for _, ip := range arp {
		g.on(ip, gMAC1, 1)
	}
	offered := map[string]bool{}
	g.ping.candidate = map[string]bool{}
	for _, tg := range g.pl.PingTargets(gWS) {
		offered[tg.Address] = true
		g.ping.candidate[tg.Address] = tg.Candidate
	}
	g.ping.res = map[string]graceRes{}
	for _, ip := range arp {
		switch {
		case !offered[ip]:
		case slices.Contains(up, ip):
			g.ping.res[ip] = graceRes{1, 1, "up", []time.Time{g.now}}
		default:
			g.ping.res[ip] = graceRes{1, 1, "down", nil}
		}
	}
	g.refresh()
}

// wantSeat: the seat has exactly one entry, at ip, in status.
func (g *graceRig) wantSeat(status, ip string) {
	g.t.Helper()
	st, es := g.seat(1, 1)
	if st != status || len(es) != 1 || es[0].Address != ip {
		g.t.Fatalf("seat %s %+v, want %s at %s", st, es, status, ip)
	}
}

// The PC gets a new DHCP address while the gateway still lists the old one
// for hours: the seat follows the PC instead of disappearing.
func TestSeatFollowsANewAddressWhileARPKeepsTheOldOne(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	for range 3 {
		g.step([]string{gIP1}, gIP1)
	}
	g.wantSeat(StatusOnline, gIP1)

	both := []string{gIP1, gIP2}
	g.step(both, gIP2) // the old address stops answering: the new one is probed
	g.wantSeat(StatusOffline, gIP1)
	if !g.published(gIP2) {
		t.Fatal("the other address is not probed")
	}
	g.step(both, gIP2)
	g.wantSeat(StatusOnline, gIP2)
	for range 5 {
		g.step(both, gIP2)
	}
	g.wantSeat(StatusOnline, gIP2)
	if g.published(gIP1) {
		t.Fatal("the old address is still probed although the new one answers")
	}
	if p, _ := g.pl.Get(gWS); strings.Contains(strings.Join(p.Warnings, " "), "multiple_ips") {
		t.Fatalf("warnings %v", p.Warnings)
	}
}

// First seen with two addresses: whichever answers takes the seat.
func TestSeatWithTwoAddressesAtFirstSight(t *testing.T) {
	for _, up := range []string{gIP1, gIP2} {
		g := newGraceRig(t, graceCfg)
		for range 3 {
			g.step([]string{gIP1, gIP2}, up)
		}
		g.wantSeat(StatusOnline, up)
	}
}

// Both answer (a PC with two addresses): the seat stays on the one it has.
func TestSeatDoesNotFlipBetweenTwoLiveAddresses(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.step([]string{gIP2}, gIP2)
	g.step([]string{gIP2}, gIP2)
	for range 5 {
		g.step([]string{gIP1, gIP2}, gIP1, gIP2)
		g.wantSeat(StatusOnline, gIP2)
	}
}

// The PC is off: the seat goes offline at the address it had, it does not
// vanish, and it comes back at either address.
func TestSeatOfflineWithTwoAddresses(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	both := []string{gIP1, gIP2}
	for range 3 {
		g.step(both, gIP1)
	}
	for range 3 {
		g.step(both)
		g.wantSeat(StatusOffline, gIP1)
	}
	g.step(both, gIP2)
	g.wantSeat(StatusOnline, gIP2)
}

// A MAC with many addresses is not a player's PC.
func TestTooManyAddressesOfAMACAreNotDiscovered(t *testing.T) {
	g := newGraceRig(t, graceCfg)
	g.step([]string{gIP1, gIP2, "10.10.1.13", "10.10.1.14", "10.10.1.15"})
	if st, _ := g.seat(1, 1); st != StatusNotDiscovered {
		t.Fatalf("seat %s", st)
	}
	if p, _ := g.pl.Get(gWS); !strings.Contains(strings.Join(p.Warnings, " "), "wired_mac_multiple_ips") {
		t.Fatalf("warnings %v", p.Warnings)
	}
}
