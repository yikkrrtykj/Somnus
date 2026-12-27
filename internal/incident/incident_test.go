package incident

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

var t0 = time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)

func ts(seconds int) string { return timefmt.Format(t0.Add(time.Duration(seconds) * time.Second)) }

// event is an outage of a device from second a to b, open with b < 0.
func event(id, device, name string, a, b int) notify.Event {
	e := notify.Event{ID: id, Key: "infra:ping|" + device, Category: notify.CategoryInfra, Subject: name, ProblemSince: ts(a), OpenedAt: ts(a + 6),
		Detail: map[string]string{notify.DetailDeviceID: device, notify.DetailAddress: "10.0.0." + device[1:]}}
	if b >= 0 {
		until, how := ts(b), notify.TransitionResolved
		e.ResolvedAt, e.Resolution = &until, &how
	}
	return e
}

// site is a core d1 with d2 below it, d3 below d2, and d4 beside.
func site() Net {
	return Net{Name: map[string]string{"d1": "Core", "d2": "FOH", "d3": "Stage-1", "d4": "Media"}, Up: map[string]string{"d1": "", "d2": "d1", "d3": "d2", "d4": "d1"},
		UpPorts: map[string][]Port{"d2": {{DeviceID: "d1", PortID: "p1", Name: "Te1/1/1"}}, "d3": {{DeviceID: "d2", PortID: "p2", Name: "Gi1/0/24"}}},
		Switch:  map[string]string{"10.0.9.1": "d3"}}
}

// What is on one branch and began together is one group, whose head is the
// nearest to the core; what is beside it or began later is another.
func TestGroups(t *testing.T) {
	ap := notify.Event{ID: "event-04", Key: "ap_icmp:ap", Category: notify.CategoryAPICMP, Subject: "AP-1", ProblemSince: ts(30), Detail: map[string]string{notify.DetailAddress: "10.0.9.1"}}
	events := []notify.Event{event("event-02", "d3", "Stage-1", 0, 100), event("event-01", "d2", "FOH", 2, 130), event("event-03", "d4", "Media", 3, 50), ap, event("event-05", "d3", "Stage-1", 400, 500)}
	got := Groups(events, site(), t0.Add(time.Hour))
	if len(got) != 3 {
		t.Fatalf("%d groups: %+v", len(got), got)
	}
	late, beside, main := got[0], got[1], got[2]
	if late.Subject != "Stage-1" || late.Seconds != 100 || beside.Subject != "Media" {
		t.Errorf("%+v %+v", late, beside)
	}
	if main.Subject != "FOH" || main.ID != "event-02" || !slices.Equal(main.Alerts, []string{"event-02", "event-01", "event-04"}) || main.Until != "" || !main.Outage {
		t.Errorf("%+v", main)
	}
	// The order they are read in changes nothing.
	slices.Reverse(events)
	if again := Groups(events, site(), t0.Add(time.Hour)); !reflect.DeepEqual(got, again) {
		t.Errorf("%+v\n%+v", got, again)
	}
}

func TestGaps(t *testing.T) {
	const step = 15 * time.Second
	at := func(i int) time.Time { return t0.Add(time.Duration(i) * step) }
	var steps []Step
	for i := 1; i <= 40; i++ {
		if i >= 20 && i < 24 { // Prometheus was off
			continue
		}
		steps = append(steps, Step{At: at(i), Up: i < 10 || i >= 14})
	}
	got := Gaps(steps, t0, at(40), step)
	want := []Gap{{From: ts(9 * 15), To: ts(13 * 15), Reason: GapMonitor, PrecisionS: 15}, {From: ts(19 * 15), To: ts(23 * 15), Reason: GapPrometheus, PrecisionS: 15}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got := Gaps(steps[:9], t0, at(9), step); len(got) != 0 {
		t.Errorf("a whole record has gaps: %+v", got)
	}
	if got := Gaps(steps[30:], t0, at(40), step); len(got) != 1 || got[0].From != ts(0) || got[0].Reason != GapPrometheus {
		t.Errorf("the record begins late: %+v", got)
	}
	if got := Gaps(nil, t0, at(9), step); len(got) != 0 {
		t.Errorf("no record at all is judged: %+v", got)
	}
}

// Nothing recorded is an empty list, never null.
func TestEmptyTimeline(t *testing.T) {
	raw, err := json.Marshal(Assemble(t0, t0.Add(time.Hour), nil, Gaps(nil, t0, t0.Add(time.Hour), time.Minute), Groups(nil, site(), t0)))
	if err != nil || strings.Contains(string(raw), "null") {
		t.Errorf("%s %v", raw, err)
	}
}

func TestChangeovers(t *testing.T) {
	var roles []Role
	for i := range 10 {
		roles = append(roles, Role{At: t0.Add(time.Duration(i) * time.Minute), Unit: "FW-A", Active: i < 5}, Role{At: t0.Add(time.Duration(i) * time.Minute), Unit: "FW-B", Active: i >= 6})
	}
	got := Changeovers(roles, time.Minute)
	if len(got) != 1 || got[0].At != ts(360) || got[0].From != "FW-A" || got[0].To != "FW-B" || got[0].PrecisionS != 60 {
		t.Errorf("%+v", got)
	}
}

func port(at int, device, id, name, state string) Entry {
	return Entry{At: ts(at), AtKind: AtReceived, PrecisionS: 1, Kind: KindPort, Source: "switch_log", Subject: site().Name[device], DeviceID: device, PortID: id, Port: name, To: state}
}

func faultOf(events []notify.Event, entries []Entry, gaps []Gap, note *Note) Fault {
	from, to, now := t0.Add(-5*time.Minute), t0.Add(30*time.Minute), t0.Add(time.Hour)
	groups := Groups(events, site(), now)
	line := Assemble(from, to, append(AlertEntries(events, from, to), entries...), gaps, groups)
	line.GapsKnown = true
	return NewFault(FaultInput{Group: groups[len(groups)-1], Events: events, Timeline: line, Net: site(), Seats: map[string][]Seat{"d3": {{Team: 1, Seat: 2}, {Team: 1, Seat: 1}}}, Note: note, Now: now})
}

// A cause is suspected only while the record it rests on is there, and
// confirmed only by what somebody wrote.
func TestFaultCauses(t *testing.T) {
	events := []notify.Event{event("event-01", "d2", "FOH", 0, 90), event("event-02", "d3", "Stage-1", 1, 95)}
	for _, c := range []struct {
		name    string
		entries []Entry
		gaps    []Gap
		want    []string // rule of each suspect
	}{
		{"nothing recorded", nil, nil, []string{RuleUpstream}},
		{"port went down before", []Entry{port(-3, "d1", "p1", "Te1/1/1", "down")}, nil, []string{RulePortDown, RuleUpstream}},
		{"port was shut", []Entry{port(-3, "d1", "p1", "Te1/1/1", "administratively down")}, nil, []string{RulePortShut, RuleUpstream}},
		{"port was disabled", []Entry{port(-3, "d1", "p1", "Te1/1/1", "err-disabled")}, nil, []string{RulePortErr, RuleUpstream}},
		{"another port", []Entry{port(-3, "d1", "p9", "Te1/1/9", "down")}, nil, []string{RuleUpstream}},
		{"long before", []Entry{port(-200, "d1", "p1", "Te1/1/1", "down")}, nil, []string{RuleUpstream}},
		{"came back before", []Entry{port(-9, "d1", "p1", "Te1/1/1", "down"), port(-3, "d1", "p1", "Te1/1/1", "up")}, nil, []string{RuleUpstream}},
		{"the record stopped", []Entry{port(-3, "d1", "p1", "Te1/1/1", "down")}, []Gap{{From: ts(-60), To: ts(20), Reason: GapMonitor, PrecisionS: 15}}, []string{RuleNoRecord}},
	} {
		f := faultOf(events, c.entries, c.gaps, nil)
		var got []string
		for _, s := range f.Suspects {
			got = append(got, s.Rule)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if !slices.Contains(f.Open, OpenCause) || !slices.Contains(f.Open, OpenAction) {
			t.Errorf("%s: nobody wrote anything, open is %v", c.name, f.Open)
		}
	}
	// One device alone, and no record: unknown, in words.
	alone := faultOf(events[:1], nil, nil, nil)
	zh := strings.Join(alone.Text("zh-CN", time.UTC).Lines(), "\n")
	if len(alone.Suspects) != 0 || !strings.Contains(zh, "现有记录不足以判断原因") || !strings.Contains(zh, "确认原因 | 待确认") || !strings.Contains(zh, "处置措施 | 待填写") {
		t.Errorf("%+v\n%s", alone.Suspects, zh)
	}
	// Below it hangs Stage-1 with its seats.
	if len(alone.Devices) != 2 || !reflect.DeepEqual(alone.Seats, []Seat{{1, 1}, {1, 2}}) {
		t.Errorf("%+v %+v", alone.Devices, alone.Seats)
	}
	written := faultOf(events, nil, nil, &Note{Cause: "光纤被踩断", Action: "换跳线", By: "ops", At: ts(600), Rev: 1})
	zh = strings.Join(written.Text("zh-CN", time.UTC).Lines(), "\n")
	if len(written.Open) != 0 || !strings.Contains(zh, "故障原因：光纤被踩断。处置情况：换跳线。") || !strings.Contains(zh, "填写人 | ops | ") {
		t.Errorf("%v\n%s", written.Open, zh)
	}
}

// The same records give the same report, and it is written in both languages.
func TestReportsAreDeterministic(t *testing.T) {
	events := []notify.Event{event("event-01", "d2", "FOH", 0, 90), event("event-02", "d3", "Stage-1", 1, 95), event("event-03", "d4", "Media", 700, -1)}
	entries := []Entry{port(-3, "d1", "p1", "Te1/1/1", "down"), port(88, "d1", "p1", "Te1/1/1", "up")}
	a, b := faultOf(events, entries, nil, nil), faultOf(events, entries, nil, nil)
	day := func() Day {
		return NewDay(DayInput{Day: "2026-12-26", Zone: "UTC", From: t0.Add(-4 * time.Hour), To: t0.Add(20 * time.Hour), Events: events, Net: site(), GapsKnown: true, Gaps: []Gap{{From: ts(3600), To: ts(3600 + 8640), Reason: GapMonitor, PrecisionS: 30}},
			Lines: []Line{{Name: "Telecom"}}, SeatLoss: []SeatLoss{{Seat{2, 1}, 0.001}, {Seat{1, 1}, 0.02}, {Seat{1, 2}, 0}}, Written: map[string]bool{"event-02": true}, Now: t0.Add(24 * time.Hour)})
	}
	for _, lang := range Languages {
		if x, y := a.Text(lang, time.UTC), b.Text(lang, time.UTC); !reflect.DeepEqual(x, y) {
			t.Errorf("two reports of the same records differ:\n%+v\n%+v", x, y)
		}
		if x, y := day().Text(lang, time.UTC), day().Text(lang, time.UTC); !reflect.DeepEqual(x, y) {
			t.Errorf("two day reports of the same records differ:\n%+v\n%+v", x, y)
		}
		for _, l := range append(a.Text(lang, time.UTC).Lines(), day().Text(lang, time.UTC).Lines()...) {
			if strings.Contains(l, "%!") || lang == "en-US" && strings.ContainsFunc(l, func(r rune) bool { return r >= 0x4e00 && r <= 0x9fff }) {
				t.Errorf("%s: %q", lang, l)
			}
		}
	}
	d := day()
	// 95 s together, and Media from second 700 to the end of the day, without
	// the gap.
	if d.Outages != 2 || d.OutageS != 95+20*3600-700-8640 || d.Longest.Subject != "Media" || len(d.Running) != 1 || len(d.Unwritten) != 1 || d.Unwritten[0].Subject != "Media" {
		t.Errorf("%+v", d)
	}
	if d.Complete == nil || *d.Complete != 0.9 || len(d.SeatLoss) != 2 || d.SeatLoss[0].Team != 1 {
		t.Errorf("%v %+v", d.Complete, d.SeatLoss)
	}
	// Told with the conclusion when much is missing.
	if zh := d.Text("zh-CN", time.UTC).Sections[0].Lines[0]; !strings.Contains(zh, "仅覆盖统计时段 90%") {
		t.Errorf("%q", zh)
	}
}

func TestProbesAroundAnOutage(t *testing.T) {
	var points []Point
	for i := -10; i <= 40; i += 2 {
		points = append(points, Point{At: ts(i), OK: i <= -2 || i > 20 || i == -10})
	}
	if ok, lost := Began(points, t0.Add(time.Second)); ok != ts(-2) || lost != ts(0) {
		t.Errorf("%s %s", ok, lost)
	}
	if got := Back(points, t0.Add(24*time.Second)); got != ts(22) {
		t.Errorf("%s", got)
	}
	if ok, lost := Began(nil, t0); ok != "" || lost != "" || Back(nil, t0) != "" {
		t.Error("something was made up without a record")
	}
}

func TestStore(t *testing.T) {
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "s.db"), storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', ?)`, ts(0))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s := Store{DB: db}
	for i, w := range []Written{{Cause: " a "}, {Cause: "b", Action: "c"}} {
		if n, err := s.Write(ctx, "w", "event-01", "ops", w, t0.Add(time.Duration(i)*time.Second)); err != nil || n.Rev != i+1 {
			t.Fatalf("%+v %v", n, err)
		}
	}
	if _, err := s.Write(ctx, "w", "event-01", "ops", Written{Cause: strings.Repeat("长", 2001)}, t0); !apperr.Is(err, apperr.CodeBadRequest) {
		t.Errorf("a note too long: %v", err)
	}
	notes, err := s.Notes(ctx, "w", []string{"event-02", "event-01"})
	if err != nil || len(notes) != 2 || notes[0].Cause != "b" || notes[1].Cause != "a" {
		t.Fatalf("%+v %v", notes, err)
	}
	if done, err := s.WithAction(ctx, "w"); err != nil || !done["event-01"] {
		t.Errorf("%v %v", done, err)
	}

	f := faultOf([]notify.Event{event("event-01", "d2", "FOH", 0, 90)}, nil, nil, &notes[0])
	body, err := NewBody(f, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	head := Saved{Kind: KindFault, Ref: "event-01", Subject: "FOH"}
	one, err := s.Save(ctx, "w", "ops", head, body, false, t0)
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.Save(ctx, "w", "ops", head, body, false, t0.Add(time.Second))
	if err != nil || one.Rev != 1 || two.Rev != 2 {
		t.Fatalf("%+v %+v %v", one, two, err)
	}
	if ok, err := s.Has(ctx, "w", KindFault, "event-01"); err != nil || !ok {
		t.Errorf("%v %v", ok, err)
	}
	list, err := s.List(ctx, "w")
	if err != nil || len(list) != 2 || list[0].ID != two.ID {
		t.Fatalf("%+v %v", list, err)
	}
	got, saved, err := s.Get(ctx, "w", one.ID)
	if err != nil || got != one || !reflect.DeepEqual(saved.Text, body.Text) {
		t.Fatalf("%+v %v", got, err)
	}
	if _, _, err := s.Get(ctx, "w", "nothing-here"); !apperr.Is(err, apperr.CodeNotFound) {
		t.Errorf("%v", err)
	}
	// Without the name of who wrote, the rest as it was.
	anon, err := saved.Anonymous()
	raw, _ := json.Marshal(anon)
	if err != nil || strings.Contains(string(raw), "ops") || !strings.Contains(string(raw), `"cause":"b"`) || !strings.Contains(string(raw), "FOH") {
		t.Errorf("%v %s", err, raw)
	}
}

// A package tells the sums of its files, and a name is no formula.
func TestPackage(t *testing.T) {
	rtt := 1.5
	line := Assemble(t0, t0.Add(time.Hour), []Entry{{At: ts(1), AtKind: AtFound, Kind: "new_device", Source: "inventory", Subject: `=HYPERLINK("x")`}}, []Gap{}, nil)
	raw, err := Packed{Timeline: line, Samples: []Sample{{Target: "FOH", Address: "10.0.0.2", At: ts(1), Valid: true, OK: true, RTTms: &rtt}}, Built: ts(9)}.Zip()
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], _ = io.ReadAll(r)
	}
	var m struct {
		SHA256 map[string]string `json:"sha256"`
	}
	if err := json.Unmarshal(files["manifest.json"], &m); err != nil || len(m.SHA256) != 3 {
		t.Fatalf("%v %s", err, files["manifest.json"])
	}
	for name, want := range m.SHA256 {
		if sum := sha256.Sum256(files[name]); hex.EncodeToString(sum[:]) != want {
			t.Errorf("%s: the sum differs", name)
		}
	}
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(files["timeline.csv"], []byte("\ufeff")))).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("%v %q", err, rows)
	}
	for _, c := range rows[1] {
		if strings.HasPrefix(c, "=") {
			t.Errorf("a formula: %q", c)
		}
	}
}

// When there are too many entries, the oldest of the players' ports go first.
func TestTimelineKeepsWhatMatters(t *testing.T) {
	entries := []Entry{{At: ts(0), Kind: "restarted", Subject: "FOH"}}
	for i := range MaxEntries + 10 {
		entries = append(entries, Entry{At: ts(i + 1), Kind: KindPort, Seat: true, To: "down"})
	}
	line := Assemble(t0, t0.Add(time.Hour), entries, nil, nil)
	if n := len(line.Entries); n != MaxEntries || line.Entries[n-1].Subject != "FOH" || line.Entries[0].At != ts(MaxEntries+10) || line.Total != MaxEntries+11 {
		t.Errorf("%d of %d, last %+v", n, line.Total, line.Entries[len(line.Entries)-1])
	}
}
