package players

import (
	"errors"
	"testing"
	"time"
)

// While discovery is incomplete a carried player's success record keeps
// moving: when it drops after answering for minutes, its seat goes red
// for the grace from its newest success, not grey at once (V1: red 300 s).
func TestCarriedPlayerGraceRunsFromNewestSuccess(t *testing.T) {
	g := newGraceRig(t, `{"enabled":true,"layout":"match-5v5","wired_cidrs":["10.10.0.0/16"],"arp_max_age_seconds":3600}`)
	g.on(gIP1, gMAC1, 1)
	t0 := g.now
	oks := []time.Time{t0}
	g.ping.res[gIP1] = graceRes{1, 1, "up", oks}
	g.refresh()
	g.arp.err = errors.New("snmp timeout") // ARP lookup keeps failing
	for i := 1; i <= 7; i++ {
		g.at(40 * time.Second)
		oks = append(oks, g.now)
		g.ping.res[gIP1] = graceRes{1, 1, "up", oks}
		g.refresh()
	}
	lastOK := g.now
	g.at(40 * time.Second) // t0+320: the PC drops, last success 40 s ago
	g.ping.res[gIP1] = graceRes{1, 1, "down", oks}
	g.refresh()
	st, es := g.seat(1, 1)
	t.Logf("since last success %s, since t0 %s: status=%s published=%v reasons=%v", g.now.Sub(lastOK), g.now.Sub(t0), st, g.published(gIP1), es[0].Reasons)
	if st != StatusOffline {
		t.Errorf("carried player down 40 s after its last success is %s, want %s", st, StatusOffline)
	}
}
