package infra

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Synthetic fixture (source: V1 ap_placement.py / network_inspector.py
// label usage of unpoller v2.15.3; no real capture): UNVERIFIED.
func apInfo(mac, ip, name string, at time.Time) Series {
	return Series{Labels: map[string]string{"__name__": "unpoller_device_info", "job": WirelessJob, "instance": testWL.Controller, "type": "uap",
		"mac": mac, "ip": ip, "name": name, "site_name": "default"}, Samples: []Sample{{At: at, V: 1}}}
}

func ctrlUp(v float64, at time.Time) Series {
	return Series{Labels: map[string]string{"__name__": "up", "job": WirelessJob, "instance": testWL.Controller}, Samples: []Sample{{At: at, V: v}}}
}

var testWL = Wireless{Enabled: true, Controller: "unpoller:9130", Sites: []string{"default"},
	APRanges: []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}}

func build(prev APTargetSet, s []Series, err string, at time.Time) APTargetSet {
	return BuildAPTargets(prev, s, err, testWL, nil, at)
}

func aps(n int, at time.Time) []Series {
	out := []Series{ctrlUp(1, at)}
	for i := 0; i < n; i++ {
		out = append(out, apInfo("AA:BB:CC:00:00:"+strconv.FormatInt(int64(16+i), 16), "10.20.0."+strconv.Itoa(10+i), "ap"+strconv.Itoa(i), at))
	}
	return out
}

func TestAPTargetsDedupGenerationsAndProtection(t *testing.T) {
	s := aps(12, end)
	// Duplicates: one MAC with two addresses, one address with two MACs,
	// an exact repeat (same MAC and IP) and an invalid identity.
	s = append(s, apInfo("aa-bb-cc-00-00-10", "10.20.0.10", "ap0", end),
		apInfo("aa:bb:cc:00:01:01", "10.20.1.1", "x", end), apInfo("aa:bb:cc:00:01:01", "10.20.1.2", "x", end),
		apInfo("aa:bb:cc:00:02:01", "10.20.2.1", "y", end), apInfo("aa:bb:cc:00:02:02", "10.20.2.1", "z", end),
		apInfo("zz", "10.20.3.1", "bad", end))
	set := build(APTargetSet{}, s, "", end)
	if set.State != "current" || len(set.Targets) != 12 || set.Generation != 1 || set.Excluded["mac_with_several_ips"] != 1 ||
		set.Excluded["ip_shared_by_macs"] != 2 || set.Excluded["invalid_identity"] != 1 {
		t.Fatalf("set %+v", set)
	}
	// Unchanged input: same generation.
	if again := build(set, s, "", end.Add(time.Minute)); again.Generation != 1 {
		t.Fatalf("generation bumped without change: %d", again.Generation)
	}
	// Controller read failure: previous targets held, marked stale, for as
	// long as it takes.
	failed := build(set, nil, "timeout", end.Add(time.Minute))
	if failed.State != "stale" || len(failed.Targets) != 12 || failed.SourceError != "timeout" {
		t.Fatalf("failure dropped targets: %+v", failed)
	}
	if later := build(failed, nil, "timeout", end.Add(72*time.Hour)); later.State != "stale" || len(later.Targets) != 12 || later.Generation != 1 {
		t.Fatalf("after three days: %+v", later)
	}
	// Controller scrape down: the identities are not current.
	down := build(set, append(aps(0, end), ctrlUp(0, end)), "", end)
	if down.State != "stale" || len(down.Targets) != 12 {
		t.Fatalf("scrape down: %+v", down)
	}
	// A mass drop is held once, then published when confirmed.
	drop := build(set, aps(3, end), "", end.Add(time.Minute))
	if drop.State != "held_mass_drop" || len(drop.Targets) != 12 {
		t.Fatalf("mass drop published at once: %+v", drop)
	}
	confirmed := build(drop, aps(3, end.Add(2*time.Minute)), "", end.Add(2*time.Minute))
	if confirmed.State != "current" || len(confirmed.Targets) != 3 || confirmed.Generation != 2 {
		t.Fatalf("confirmed drop: %+v", confirmed)
	}
	// Stale identities are not targets.
	old := build(APTargetSet{}, aps(2, end.Add(-5*time.Minute)), "", end)
	if len(old.Targets) != 0 {
		t.Fatalf("stale identities: %+v", old)
	}
}

// B2-R05 counterexamples: scope, ranges, set-based mass-drop
// confirmation.
func TestAPTargetsScopeRangesAndDropConfirmation(t *testing.T) {
	// Another controller's / site's identities never enter the set.
	s := aps(2, end)
	foreign := apInfo("aa:bb:cc:dd:00:01", "10.20.9.9", "foreign", end)
	foreign.Labels["instance"] = "other:9130"
	site := apInfo("aa:bb:cc:dd:00:02", "10.20.9.8", "site", end)
	site.Labels["site_name"] = "other-site"
	set := build(APTargetSet{}, append(s, foreign, site), "", end)
	if len(set.Targets) != 2 {
		t.Fatalf("out-of-scope identities: %+v", set.Targets)
	}
	// R05-b: an address outside the AP ranges (8.8.8.8) is never a target.
	set = build(APTargetSet{}, append(aps(2, end), apInfo("aa:bb:cc:dd:00:03", "8.8.8.8", "public", end)), "", end)
	if len(set.Targets) != 2 || set.Excluded["outside_ap_ranges"] != 1 {
		t.Fatalf("R05-b: %+v", set)
	}
	// Exclusion hook (address held by another Workspace's device).
	set = BuildAPTargets(APTargetSet{}, aps(3, end), "", testWL, func(ip string) string {
		if ip == "10.20.0.11" {
			return "held_by_other_workspace"
		}
		return ""
	}, end)
	if len(set.Targets) != 2 || set.Excluded["held_by_other_workspace"] != 1 {
		t.Fatalf("exclusion: %+v", set)
	}
	// R05-c: 12 APs -> set X(2) held -> a different set Y(2) is not a
	// confirmation of X: held again; Y on the next read confirms Y.
	full := build(APTargetSet{}, aps(12, end), "", end)
	x := []Series{ctrlUp(1, end.Add(time.Minute)), apInfo("aa:bb:cc:00:01:01", "10.20.1.1", "x1", end.Add(time.Minute)),
		apInfo("aa:bb:cc:00:01:02", "10.20.1.2", "x2", end.Add(time.Minute))}
	y := []Series{ctrlUp(1, end.Add(2*time.Minute)), apInfo("aa:bb:cc:00:02:01", "10.20.2.1", "y1", end.Add(2*time.Minute)),
		apInfo("aa:bb:cc:00:02:02", "10.20.2.2", "y2", end.Add(2*time.Minute))}
	h1 := build(full, x, "", end.Add(time.Minute))
	h2 := build(h1, y, "", end.Add(2*time.Minute))
	if h1.State != "held_mass_drop" || h2.State != "held_mass_drop" || len(h2.Targets) != 12 {
		t.Fatalf("R05-c a different set confirmed the drop: %+v", h2)
	}
	for i := range y {
		y[i].Samples[0].At = end.Add(3 * time.Minute)
	}
	if h3 := build(h2, y, "", end.Add(3*time.Minute)); h3.State != "current" || len(h3.Targets) != 2 || h3.Targets[0].IP != "10.20.2.1" {
		t.Fatalf("consecutive same set: %+v", h3)
	}
	// A failed read between two identical drops is not a confirmation.
	f := build(h1, nil, "timeout", end.Add(2*time.Minute))
	for i := range x {
		x[i].Samples[0].At = end.Add(3 * time.Minute)
	}
	if h := build(f, x, "", end.Add(3*time.Minute)); h.State != "held_mass_drop" {
		t.Fatalf("non-consecutive confirmation: %+v", h)
	}
	// Queries are scoped to the controller and sites.
	q := WirelessQueries(testWL)
	if len(q) != 2 || !strings.Contains(q[0].PromQL, `instance="unpoller:9130"`) || !strings.Contains(q[0].PromQL, `site_name=~"default"`) ||
		!strings.Contains(q[1].PromQL, `instance="unpoller:9130"`) {
		t.Fatalf("R05-a unscoped queries: %+v", q)
	}
	if q := WirelessQueries(Wireless{Enabled: true}); len(q) != 0 {
		t.Fatalf("unscoped wireless queried: %+v", q)
	}
}

func TestAPTargetPublishAtomicAndWirelessSummary(t *testing.T) {
	dir, err := OpenTargetDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	set := build(APTargetSet{}, aps(2, end), "", end)
	if res, err := dir.Publish("ws-a", set); err != nil || res != PublishDone {
		t.Fatal(res, err)
	}
	var doc []struct {
		Targets []string          `json:"targets"`
		Labels  map[string]string `json:"labels"`
	}
	b, _ := os.ReadFile(dir.Path("ws-a"))
	if json.Unmarshal(b, &doc) != nil || len(doc) != 2 || doc[0].Labels["display_name"] != doc[0].Targets[0] {
		t.Fatalf("file_sd %s", b)
	}
	// Every Workspace has its own file.
	if dir.Path("ws-a") == dir.Path("ws-b") || filepath.Dir(dir.Path("ws-b")) != filepath.Dir(dir.Path("ws-a")) {
		t.Fatal("paths not per Workspace")
	}
	// A path that is not a regular file (a link to another file) is never
	// written through; the target stays intact.
	victim := filepath.Join(t.TempDir(), "victim.json")
	os.WriteFile(victim, []byte("keep"), 0o644)
	if err := os.Symlink(victim, dir.Path("ws-b")); err != nil {
		t.Fatal(err)
	}
	if res, err := dir.Publish("ws-b", set); err == nil || res != PublishNotWritten {
		t.Fatal("published through a link", res)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Fatal("link target overwritten")
	}
	// No temporary file is left behind.
	entries, _ := os.ReadDir(filepath.Dir(dir.Path("ws-a")))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
	// Restart recovery: held (stale), never current.
	rec, ok := dir.Recover("ws-a")
	if !ok || rec.State != "stale" || len(rec.Targets) != 2 || rec.SourceError != "recovered_after_restart" {
		t.Fatalf("recover: %+v", rec)
	}
	// With their names when those were kept, whatever the age of the file.
	if rec.Targets[0].Name != "" || rec.Targets[0].MAC != "recovered:"+rec.Targets[0].IP {
		t.Fatalf("names from nowhere: %+v", rec.Targets)
	}
	if err := dir.Keep("ws-a", set); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(dir.Path("ws-a"), old, old); err != nil {
		t.Fatal(err)
	}
	if rec, _ := dir.Recover("ws-a"); rec.State != "stale" || len(rec.Targets) != 2 || rec.Targets[0].Name != set.Targets[0].Name || rec.Targets[0].Name == "" || !sameTargets(rec.Targets, set.Targets) {
		t.Fatalf("old file: %+v", rec)
	}
	if files, _ := filepath.Glob(filepath.Join(filepath.Dir(dir.Path("ws-a")), "*.json")); len(files) != 1 && len(files) != 2 {
		t.Fatalf("Prometheus would read %v", files)
	}
	icmpRes := []GatewayResult{{State: "up"}, {State: "down", GatewayTarget: GatewayTarget{Address: "10.20.0.11"}}, {State: "unknown"}}
	w := ComputeWireless(Wireless{Enabled: true}, set, aps(2, end), "", icmpRes, end)
	if w.Controller.Scrape != "up" || w.Controller.APState != "unverified" || w.ICMP.Total != 3 || w.ICMP.Down != 1 ||
		w.Contract != "fixture_only_unverified" || len(w.Anomalies) != 1 {
		t.Fatalf("summary %+v", w)
	}
	// Controller down does not change the AP ICMP facts.
	w = ComputeWireless(Wireless{Enabled: true}, set, []Series{ctrlUp(0, end)}, "", icmpRes, end)
	if w.Controller.Scrape != "down" || w.ICMP.Up != 1 {
		t.Fatalf("independence %+v", w)
	}
	if w := ComputeWireless(Wireless{}, set, nil, "", nil, end); w.State != "unconfigured" {
		t.Fatal("disabled")
	}
	for _, g := range APGatewayTargets(set) {
		if g.Key || g.Job != APPingJob {
			t.Fatalf("AP target counted as key infrastructure: %+v", g)
		}
	}
	// A retired list has no ICMP targets and reports no AP.
	exp := set
	exp.State = "retired"
	if len(APGatewayTargets(exp)) != 0 || ComputeWireless(Wireless{Enabled: true}, exp, aps(2, end), "", nil, end).Controller.APsReported != 0 {
		t.Fatal("retired list served as current")
	}
}

func TestTargetDirRejectsV1Overlap(t *testing.T) {
	for _, d := range []string{V1APTargetDir, "/etc/prometheus/targets", "/etc/prometheus/targets/topology/sub", "relative"} {
		if _, err := OpenTargetDir(d); err == nil {
			t.Fatalf("accepted %s", d)
		}
	}
}

// 29 APs on the controller, 27 with an address: the other two are named, so
// the page can say why it shows fewer.
func TestAPsWithoutAddressAreNamed(t *testing.T) {
	now := time.Now()
	var aps []ControllerAP
	for i := 1; i <= 29; i++ {
		ap := ControllerAP{MAC: fmt.Sprintf("02:00:00:00:01:%02x", i), IP: fmt.Sprintf("198.51.100.%d", i), Name: fmt.Sprintf("AP-%02d", i), Site: "default", Online: true}
		if i > 27 {
			ap.IP, ap.Online = "", false
		}
		aps = append(aps, ap)
	}
	w := Wireless{Enabled: true, Direct: true, Controller: "192.0.2.5"}
	set := BuildAPTargets(APTargetSet{}, ControllerSeries("192.0.2.5", aps, "", now), "", w, nil, now)
	if len(set.Targets) != 27 || set.State != "current" || !slices.Equal(set.Left, []APLeft{{"AP-28", "invalid_identity"}, {"AP-29", "invalid_identity"}}) {
		t.Fatalf("%d targets, %s, left %+v", len(set.Targets), set.State, set.Left)
	}
	if held := BuildAPTargets(set, nil, "timeout", w, nil, now); held.Left != nil || len(held.Targets) != 27 {
		t.Fatalf("a failed read says nothing about who is left out: %+v", held.Left)
	}
}

// A controller lists an AP that is off with the address it had last. DHCP
// gives that address to another AP, which is pinged and reported at once and
// not when somebody removes the first one.
func TestAPOnTheAddressOfOneThatIsOff(t *testing.T) {
	now := time.Now()
	w := Wireless{Enabled: true, Direct: true, Controller: "192.0.2.5"}
	ap := func(i int, name string, online bool, seen time.Duration) ControllerAP {
		return ControllerAP{MAC: fmt.Sprintf("02:00:00:00:02:%02x", i), IP: "192.168.11.2", Name: name, Site: "default", Online: online, LastSeen: now.Add(-seen)}
	}
	read := func(prev APTargetSet, aps ...ControllerAP) (APTargetSet, string) {
		t.Helper()
		set := BuildAPTargets(prev, ControllerSeries("192.0.2.5", aps, "", now), "", w, nil, now)
		var out []string
		for _, x := range set.Targets {
			out = append(out, x.Name)
		}
		for _, x := range set.Left {
			out = append(out, x.Name+":"+x.Reason)
		}
		return set, strings.Join(out, " ")
	}
	check := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
	}
	const off, conflict = "new old:address_taken_over", "new:ip_shared_by_macs old:ip_shared_by_macs"
	set, got := read(APTargetSet{}, ap(1, "old", false, 20*time.Hour), ap(2, "new", true, 0))
	check("the new one is online", got, off)
	used := set
	set, got = read(set, ap(1, "old", false, 20*time.Hour), ap(2, "new", false, 10*time.Second))
	check("it restarts", got, off)
	if set.Generation != used.Generation {
		t.Fatal("a restart published the list again")
	}
	_, got = read(set, ap(2, "new", true, 0))
	check("the old one is removed", got, "new")
	// The old one was pinged until the new one came.
	before, _ := read(APTargetSet{}, ap(1, "old", true, 0))
	after, got := read(before, ap(1, "old", false, time.Minute), ap(2, "new", true, 0))
	check("it takes over", got, off)
	if after.Generation != before.Generation+1 {
		t.Fatal("not published")
	}
	_, got = read(before, ap(1, "old", false, time.Minute), ap(2, "new", false, 0))
	check("the new one never came up", got, "old new:address_taken_over")
	// After a start nothing says who had it but the controller.
	_, got = read(APTargetSet{}, ap(1, "old", false, 20*time.Hour), ap(2, "new", false, time.Minute))
	check("both are off", got, off)
	_, got = read(APTargetSet{}, ap(1, "old", false, time.Minute), ap(2, "new", false, time.Minute))
	check("both are off since the same moment", got, conflict)

	// The old one is plugged in. Until DHCP gives it another address the
	// controller lists both with the same.
	set, got = read(used, ap(1, "old", true, 0), ap(2, "new", true, 0))
	check("it comes up", got, "new old:ip_shared_by_macs")
	now = now.Add(time.Minute)
	set, got = read(set, ap(1, "old", true, 0), ap(2, "new", true, 0))
	check("still", got, "new old:ip_shared_by_macs")
	moved := ap(1, "old", true, 0)
	moved.IP = "192.168.11.9"
	both, got := read(set, moved, ap(2, "new", true, 0))
	check("it has its own", got, "old new")
	if set.Generation != used.Generation || both.Generation != used.Generation+1 || !both.Targets[1].shared.IsZero() {
		t.Fatalf("%+v", both)
	}
	now = now.Add(time.Minute)
	_, got = read(set, ap(1, "old", true, 0), ap(2, "new", true, 0))
	check("a conflict that stays", got, conflict)
	_, got = read(APTargetSet{}, ap(1, "old", true, 0), ap(2, "new", true, 0))
	check("a conflict from the start", got, conflict)
}
