package players

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// Everything in the wireless ranges is listed and probed. Only a MAC that
// belongs to a seat gets that seat; a phone that is also on a cable has
// another MAC there, so it is shown without one, never guessed.
func TestWirelessDevicesAreListedWithoutGuessingWhoseTheyAre(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-p")
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	td, err := OpenTargetDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	row := func(ip, mac string, own bool) collect.ARPEvidenceEntry {
		return collect.ARPEvidenceEntry{Address: "192.0.2.2", IP: ip, MAC: mac, ObservedAt: now.Add(-20 * time.Second), Confirmed: true, Own: own}
	}
	arp := &toggleARP{rows: []collect.ARPEvidenceEntry{
		row("10.10.1.11", "02:00:00:00:01:01", false), // the static seat 1-1 on its cable
		row("10.20.0.11", "02:00:00:00:01:01", false), // the same MAC on the WiFi
		row("10.20.0.12", "02:00:00:00:02:02", false), // a phone nobody can name
		row("10.20.0.13", "02:00:00:00:02:03", false), // left: does not answer
		row("10.20.0.254", "02:00:00:00:00:fe", true), // the gateway itself
		row("10.30.0.5", "02:00:00:00:03:05", false),  // another network
	}}
	clock := func() time.Time { return now }
	pr := &fakePromPing{byIP: map[string]float64{"10.10.1.11": 0.004, "10.20.0.11": 0.006, "10.20.0.12": 0.012}}
	pl := &Runtime{ARP: arp, Store: st, TargetDir: &td, ActiveWorkspace: func(context.Context, string) (bool, error) { return true, nil }, Now: clock}
	prt := ping.NewRuntime(ping.Options{Reader: pr, Players: pl, Now: clock})
	pl.Ping = prt
	pcfg, err := ping.Validate("ws-p", ping.WorkspaceFile{Players: json.RawMessage(`{
		"enabled": true, "layout": "match-5v5", "static": ["1-1=10.10.1.11"], "wired_cidrs": ["10.10.0.0/16"], "wireless_cidrs": ["10.20.0.0/24"]}`)})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Parse(pcfg.Players)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := pl.WirelessDevices("ws-p"); ok {
		t.Fatal("listed before there is a configuration")
	}
	pl.Apply(map[string]Config{"ws-p": cfg})
	prt.Apply([]ping.Config{pcfg})
	refresh := func() {
		pl.Refresh(ctx)
		prt.Refresh(ctx, "ws-p")
		pl.Refresh(ctx)
	}
	list := func() string {
		var out []string
		ds, _, ok := pl.WirelessDevices("ws-p")
		if !ok {
			t.Fatal("no wireless range")
		}
		for _, d := range ds {
			out = append(out, fmt.Sprintf("%s/%s/%d-%d/%s/%t", d.Address, d.MAC[len(d.MAC)-5:], d.Team, d.Seat, d.State, d.RTTms != nil))
		}
		return strings.Join(out, " ")
	}
	refresh()
	want := "10.20.0.11/01:01/1-1/up/true 10.20.0.12/02:02/0-0/up/true 10.20.0.13/02:03/0-0/unknown/false"
	if got := list(); got != want {
		t.Fatalf("devices\n got %s\nwant %s", got, want)
	}
	// They are probed, and are neither a row, a count nor an alert.
	raw, err := os.ReadFile(td.Path("ws-p"))
	if err != nil || !strings.Contains(string(raw), "10.20.0.12") || strings.Contains(string(raw), "10.20.0.254") || strings.Contains(string(raw), "10.30.0.5") {
		t.Fatalf("published %s %v", raw, err)
	}
	pv, _ := prt.Get("ws-p")
	for _, r := range pv.Targets {
		if r.Address == "10.20.0.12" {
			t.Fatal("a device without a seat is a row of the Ping view")
		}
	}
	v, _ := pl.Get("ws-p")
	if body, _ := json.Marshal(v.View); strings.Contains(string(body), "10.20.0.12") {
		t.Fatalf("a device without a seat is in the players view: %s", body)
	}

	// A read that failed keeps the list; one that worked replaces it.
	arp.err = errors.New("busy")
	refresh()
	if got := list(); got != want {
		t.Fatalf("after a failed read: %s", got)
	}
	arp.err, arp.rows = nil, arp.rows[:2]
	refresh()
	if got := list(); got != "10.20.0.11/01:01/1-1/up/true" {
		t.Fatalf("after they left: %s", got)
	}
}

func TestWirelessDevicesAreBounded(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var gs []Guest
	for i := range MaxGuests + 3 {
		gs = append(gs, Guest{Address: fmt.Sprintf("10.20.%d.%d", i/250, i%250+1), SeenAt: at.Add(time.Duration(i) * time.Second)})
	}
	gs = sortGuests(gs)
	if len(gs) != MaxGuests || gs[0].Address != "10.20.0.4" || gs[1].Address != "10.20.0.5" || gs[len(gs)-1].Address != "10.20.2.15" {
		t.Fatalf("%d %v %v %v", len(gs), gs[0], gs[1], gs[len(gs)-1])
	}
}
