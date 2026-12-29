package players

import (
	"slices"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// The event screen says why a seat is offline and since when, and which
// switch took its seats along. No address leaves with it.
func TestProjectionTellsTheCause(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	last, long := now.Add(-25*time.Second), now.Add(-time.Hour)
	entry := func(team, seat int, addr string) Entry {
		return Entry{Team: team, Seat: seat, Address: addr, Network: NetworkWired, Source: "arp_fdb"}
	}
	wifi := entry(2, 3, "10.10.2.13")
	wifi.Network = NetworkWireless
	port := func(team, seat int, sw string) SeatPort {
		return SeatPort{Team: team, Seat: seat, Device: sw, IfIndex: 10000 + seat, Origin: SeatPortIfAlias}
	}
	const stage1, stage2 = "192.168.10.11", "192.168.10.12"
	disc := DiscoverResult{
		Wired:    []Entry{entry(1, 1, "10.10.1.11"), entry(1, 2, "10.10.1.12"), entry(1, 3, "10.10.1.13"), entry(2, 1, "10.10.2.11"), entry(2, 4, "10.10.2.14"), entry(2, 5, "10.10.2.15")},
		Wireless: []Entry{wifi},
		SeatPorts: map[SeatKey]SeatPort{{1, 1}: port(1, 1, stage1), {1, 2}: port(1, 2, stage1), {1, 3}: port(1, 3, stage1),
			{2, 1}: port(2, 1, stage2), {2, 2}: port(2, 2, stage2), {2, 3}: port(2, 3, stage2), {2, 4}: port(2, 4, stage2), {2, 5}: port(2, 5, stage2)},
		DownPorts: map[SeatKey]bool{{1, 1}: true, {2, 4}: true},
		LastOK:    map[string]time.Time{"10.10.1.11": last, "10.10.1.12": last, "10.10.1.13": now, "10.10.2.11": last, "10.10.2.13": last, "10.10.2.14": long, "10.10.2.15": long},
		Grace:     5 * time.Minute,
	}
	player := func(addr, state string) ping.Result {
		return ping.Result{Target: ping.Target{Key: "player-ping|" + addr, Job: infra.PlayerPingJob, Address: addr, Scope: "ok", Group: ping.GroupPlayer}, State: state}
	}
	sw := func(addr, name, state string) ping.Result {
		return ping.Result{Target: ping.Target{Key: addr, Address: addr, Name: name, Scope: "ok", Group: ping.GroupStage}, State: state}
	}
	results := []ping.Result{player("10.10.1.11", "down"), player("10.10.1.12", "down"), player("10.10.1.13", "up"), player("10.10.2.11", "down"), player("10.10.2.13", "down"), player("10.10.2.14", "down"), player("10.10.2.15", "down"),
		sw(stage1, "stage1", "up"), sw(stage2, "stage2 ("+stage2+")", "down")}
	cfg := Config{Layout: Layout{ID: "x", Teams: []int{1, 2}, TeamSize: 5}}
	p := &Published{View: BuildWithDiscovery(t.Context(), "ws", cfg, disc, results, nil, now)}
	out := p.projection()

	since := timefmt.Format(last)
	for _, c := range []struct {
		team, seat   int
		cause, since string
	}{
		{1, 1, CauseCable, since},
		{1, 2, CauseSilent, since}, // the port has a link: the device does not answer
		{1, 3, "", ""},
		{2, 1, CauseSwitch, since},
		{2, 2, "", ""},                            // nobody was there
		{2, 3, CauseSilent, since},                // by WiFi: the cable port tells nothing
		{2, 4, CauseCable, timefmt.Format(long)},  // out before the switch went down
		{2, 5, CauseSwitch, timefmt.Format(long)}, // off for long, and now its switch too
	} {
		if s := out.Teams[c.team-1].Seats[c.seat-1]; s.Cause != c.cause || s.Since != c.since {
			t.Errorf("%d-%d (%s): %q since %q, want %q since %q", c.team, c.seat, s.Status, s.Cause, s.Since, c.cause, c.since)
		}
	}
	if len(out.Outages) != 1 {
		t.Fatalf("outages %+v", out.Outages)
	}
	// The switch is down since its last seat answered, not since the first
	// one was gone.
	if o := out.Outages[0]; o.Name != "stage2" || !slices.Equal(o.Teams, []int{2}) || o.Seats != 4 || o.Since != since {
		t.Fatalf("outage %+v", o)
	}
}
