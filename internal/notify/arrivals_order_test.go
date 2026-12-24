package notify

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// site is a venue whose devices and Ping results a test sets by hand.
type site struct {
	t    *testing.T
	st   *storage.Store
	s    *Service
	now  time.Time
	list []Device
	sigs map[string]Signal
	// refuse makes the transport ask for a retry.
	refuse func(title string) bool
	// quiet makes new devices wait longer than their first alert takes.
	quiet time.Duration
	mu    sync.Mutex
	cards []string // title and first line, in the order Feishu took them
}

// slowSite announces new devices after a minute, unless an alert is first.
func slowSite(t *testing.T) *site {
	h := newSite(t)
	h.quiet, h.s.ArrivalQuiet = time.Minute, time.Minute
	return h
}

func newSite(t *testing.T) *site {
	t.Helper()
	h := &site{t: t, st: testutil.Store(t), now: time.Date(2026, 12, 23, 11, 49, 0, 0, time.UTC), sigs: map[string]Signal{}}
	testutil.Workspace(t, h.st, "ws-a")
	h.restart()
	return h
}

// restart is a new process on the same data.
func (h *site) restart() {
	ep, err := ParseWebhook("abcdef123456")
	if err != nil {
		h.t.Fatal(err)
	}
	seen := h.t.TempDir() + "/seen.json"
	if h.s != nil {
		seen = h.s.SeenPath
		h.s.seenSaved = time.Time{}
		if err := h.s.keepSeen(h.now); err != nil {
			h.t.Fatal(err)
		}
	}
	h.s = &Service{Store: h.st, BurstHold: BurstHold, ArrivalQuiet: h.quiet, SeenPath: seen, Transport: transportFunc(func(c map[string]any) error {
		card := c["card"].(map[string]any)
		title := card["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
		text := card["elements"].([]any)[0].(map[string]any)["content"].(string)
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.refuse != nil && h.refuse(title) {
			return &DeliveryError{Code: "busy", Retry: true}
		}
		line, rest, _ := strings.Cut(text, "\n")
		at := rest[strings.LastIndex(rest, " ")+1:]
		h.cards = append(h.cards, title[strings.Index(title, " ")+1:]+"|"+line+"|"+at)
		return nil
	}),
		Scopes: func(context.Context) ([]Scope, error) { return []Scope{{ID: "ws-a", Active: true}}, nil },
		Channel: func(context.Context, string) (Channel, error) {
			on := map[string]bool{}
			for _, c := range Categories {
				on[c] = true
			}
			return Channel{Enabled: true, Endpoint: ep, Rules: Rules{Classes: DefaultClasses(), Withdraw: time.Hour, Enabled: on}}, nil
		},
		Signals: func(string, time.Time) []Signal {
			out := make([]Signal, 0, len(h.sigs))
			for _, s := range h.sigs {
				out = append(out, s)
			}
			return out
		},
		Devices: func(context.Context, string) ([]Device, error) { return h.list, nil }}
}

// run ticks once a second and returns the cards of that time.
func (h *site) run(d time.Duration) []string {
	h.t.Helper()
	from := len(h.cards)
	for end := h.now.Add(d); h.now.Before(end); h.now = h.now.Add(time.Second) {
		if err := h.s.Tick(context.Background(), h.now); err != nil {
			h.t.Fatal(err)
		}
	}
	return slices.Clone(h.cards[from:])
}

// until runs to a time of 2026-12-23, as the venue reads it.
func (h *site) until(clock string) []string {
	h.t.Helper()
	at, err := time.ParseInLocation("2006-01-02 15:04:05", "2026-12-23 "+clock, Location(""))
	if err != nil {
		h.t.Fatal(err)
	}
	return h.run(at.Sub(h.now))
}

func (h *site) ping(class, name, address string, up bool) {
	cat := CategoryInfra
	if class == ClassAP {
		cat = CategoryAPICMP
	}
	st := StatusProblem
	if up {
		st = StatusOK
	}
	h.sigs[address] = Signal{Key: cat + ":" + address, Category: cat, Class: class, Subject: name, Status: st, Detail: map[string]string{DetailAddress: address}}
}

func same(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("cards:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// ap is the AP of the report: the controller and Ping see it change alike.
func (h *site) ap(name string, up bool) {
	h.list = []Device{{ID: "ap:aa", Name: name, Address: "192.168.40.15", Model: "UALR6v2", AP: true, Offline: !up}}
	h.ping(ClassAP, name, "192.168.40.15", up)
}

// The report of Dec 23: a new AP is adopted, updated and renamed. Its new
// device card came last, after two outages.
func TestNewAPIsAnnouncedBeforeItsAlerts(t *testing.T) {
	for name, h := range map[string]*site{"quick": newSite(t), "waiting": slowSite(t)} {
		t.Run(name, func(t *testing.T) { replayNewAP(t, h) })
	}
}

func replayNewAP(t *testing.T, h *site) {
	h.until("19:50:00")
	h.ap("U6 LR", true)
	h.until("19:50:21")
	h.ap("U6 LR", false)
	h.until("19:50:56")
	h.ap("U6 LR", true)
	h.until("19:51:10")
	h.ap("hero", true)
	h.until("19:51:26")
	h.ap("hero", false)
	h.until("19:57:00")
	h.ap("hero", true)
	h.until("20:20:00")
	want := []string{
		"新设备上线|📶 AP：U6 LR|19:50:00",
		"AP 掉线告警|📶 AP：U6 LR (192.168.40.15)|19:50:51",
		"AP 上线恢复|📶 AP：U6 LR (192.168.40.15)|19:50:56",
		"AP 掉线告警|📶 AP：hero (192.168.40.15)|19:51:56",
		"AP 上线恢复|📶 AP：hero (192.168.40.15)|19:57:00",
	}
	same(t, h.cards, want...)

	// Neither another update nor a restart announces it again.
	h.restart()
	h.ap("hero", false)
	h.run(40 * time.Second)
	h.restart()
	h.ap("舞台 AP", true)
	same(t, h.run(20*time.Minute), "AP 上线恢复|📶 AP：舞台 AP (192.168.40.15)|20:20:40")
}

// apWithMAC is ap with the MAC that the controller gives.
func (h *site) apWithMAC(name string, up bool) {
	h.ap(name, up)
	sig := h.sigs["192.168.40.15"]
	sig.Detail[DetailMAC] = "aa"
	sig.Proven = !up
	h.sigs["192.168.40.15"] = sig
}

// An AP that was just adopted restarts its network: the group hears nothing
// of it unless it stays away for two minutes.
func TestNewAPSettlesWithoutACard(t *testing.T) {
	h := newSite(t)
	h.until("20:36:20")
	h.apWithMAC("AC HD", true)
	h.until("20:36:29")
	h.apWithMAC("AC HD", false) // 32 s, as reported
	h.until("20:37:01")
	h.apWithMAC("AC HD", true)
	h.until("20:38:00")
	h.apWithMAC("AC HD", false) // 1:50, over a restart of the monitoring
	h.until("20:38:30")
	h.restart()
	h.until("20:39:50")
	h.apWithMAC("AC HD", true)
	h.until("20:41:00")
	same(t, h.cards, "新设备上线|📶 AP：AC HD|20:36:20")

	// Longer than two minutes: told, from when it really went.
	h.apWithMAC("AC HD", false)
	h.until("20:42:59")
	same(t, h.cards[1:])
	h.until("20:43:30")
	h.apWithMAC("AC HD", true)
	h.until("20:46:00")
	same(t, h.cards[1:], "AP 掉线告警|📶 AP：AC HD (192.168.40.15)|20:43:00", "AP 上线恢复|📶 AP：AC HD (192.168.40.15)|20:43:30")
	var since string
	if err := h.st.Reader().QueryRow(`SELECT problem_since FROM alert_events ORDER BY rowid DESC LIMIT 1`).Scan(&since); err != nil || !strings.Contains(since, "12:41:00") {
		t.Fatalf("outage since %s: %v", since, err)
	}
}

// Five minutes after its arrival, and after a restart, an AP is like any
// other. A switch never waits, nor does an old AP beside new ones.
func TestOnlyNewAPsSettle(t *testing.T) {
	h := newSite(t)
	h.until("20:36:20")
	h.apWithMAC("AC HD", true)
	h.until("20:41:40")
	h.restart()
	h.until("20:41:42")
	h.apWithMAC("AC HD", false)
	same(t, h.run(29*time.Second))
	same(t, h.run(3*time.Second), "AP 掉线告警|📶 AP：AC HD (192.168.40.15)|20:42:12")
	h.apWithMAC("AC HD", true)
	h.until("20:43:00")

	// Six new APs restart together; a switch that goes with them is told at
	// once, not held for a summary of theirs.
	for i := range 6 {
		mac, addr := fmt.Sprintf("b%d", i), fmt.Sprintf("192.168.40.%d", 30+i)
		h.list = append(h.list, Device{ID: APID(mac), Name: "new-" + mac, Address: addr, AP: true})
		h.sigs[addr] = Signal{Key: CategoryAPICMP + ":" + addr, Category: CategoryAPICMP, Class: ClassAP, Subject: "new-" + mac, Status: StatusOK, Detail: map[string]string{DetailAddress: addr, DetailMAC: mac}}
	}
	h.ping(ClassDevice, "stage1", "192.168.10.11", true)
	h.run(20 * time.Second)
	from := len(h.cards)
	for i := range 6 {
		addr := fmt.Sprintf("192.168.40.%d", 30+i)
		sig := h.sigs[addr]
		sig.Status, sig.Proven = StatusProblem, true
		h.sigs[addr] = sig
	}
	h.ping(ClassDevice, "stage1", "192.168.10.11", false)
	sw := h.sigs["192.168.10.11"]
	sw.Proven = true
	h.sigs["192.168.10.11"] = sw
	h.run(2 * time.Second)
	if got := h.cards[from:]; len(got) != 1 || !strings.Contains(got[0], "stage1") {
		t.Fatalf("cards: %v", got)
	}
}

// The service restarts while the AP is down and not announced yet.
func TestNewAPIsAnnouncedAfterARestart(t *testing.T) {
	h := slowSite(t)
	h.ap("U6 LR", true)
	h.run(10 * time.Second)
	h.ap("U6 LR", false)
	h.run(5 * time.Second)
	h.restart()
	got := h.run(time.Minute)
	if len(got) != 2 || !strings.HasPrefix(got[0], "新设备上线|📶 AP：U6 LR|") || !strings.HasPrefix(got[1], "AP 掉线告警|") {
		t.Fatalf("cards: %v", got)
	}
}

// An update without an outage longer than ten seconds, and a controller
// that cannot be read for a moment, do not start the wait again.
func TestNewDeviceKeepsItsPlaceWhileAway(t *testing.T) {
	h := newSite(t)
	h.ap("U6 LR", true)
	h.run(2 * time.Second)
	h.list[0].Offline = true
	h.run(2 * time.Second)
	keep := h.list
	h.list = nil
	h.run(2 * time.Second)
	h.list = keep
	h.list[0].Offline = false
	same(t, h.run(2*time.Second), "新设备上线|📶 AP：U6 LR|19:49:00") // seconds after it appeared

	// One that was never up has not arrived.
	h.list = append(h.list, Device{ID: "ap:bb", Name: "spare", Address: "192.168.40.16", AP: true, Offline: true})
	same(t, h.run(20*time.Minute))
}

// The other devices that wait go on the same card.
func TestAlertAnnouncesEverythingThatWaits(t *testing.T) {
	h := slowSite(t)
	for i := 1; i <= 3; i++ {
		a := fmt.Sprintf("192.168.40.%d", i)
		h.list = append(h.list, Device{ID: "ap:" + a, Name: fmt.Sprint("AP-", i), Address: a, AP: true})
		h.ping(ClassAP, fmt.Sprint("AP-", i), a, true)
	}
	h.run(10 * time.Second)
	h.ping(ClassAP, "AP-2", "192.168.40.2", false)
	same(t, h.run(3*time.Minute), "新设备上线 3 台|📶 AP-1 (192.168.40.1)|19:49:00", "AP 掉线告警|📶 AP：AP-2 (192.168.40.2)|19:49:40")
}

// A switch renamed just before it goes down.
func TestRenameIsToldBeforeTheOutage(t *testing.T) {
	h := slowSite(t)
	h.list = []Device{{ID: "d1", Name: "content", Address: "192.168.10.17"}, {ID: "fw", Name: "FW-A", Address: "192.168.10.253", Firewall: true}}
	h.ping(ClassDevice, "content", "192.168.10.17", true)
	h.run(10 * time.Minute)
	h.cards = nil
	h.list[0].Name = "hero"
	h.run(5 * time.Second)
	h.ping(ClassDevice, "hero", "192.168.10.17", false)
	h.run(20 * time.Second)
	h.ping(ClassDevice, "hero", "192.168.10.17", true)
	h.run(10 * time.Minute)
	same(t, h.cards, "设备改名|🖥 设备：hero|19:59:00", "设备离线告警|🖥 设备：hero (192.168.10.17)|19:59:15", "设备上线恢复|🖥 设备：hero (192.168.10.17)|19:59:25")

	// The pair fails over and back: the other unit's name is no rename.
	h.list[1].Name = "FW-B"
	same(t, h.run(5*time.Minute))
	h.list[1].Name = "FW-A"
	same(t, h.run(5*time.Minute))
}

// A switch typed in by hand answers Ping up to five minutes before SNMP
// reads it. If it fails in between, it is announced under its typed name,
// and not again when it is read.
func TestUnreadSwitchIsAnnouncedBeforeItsAlerts(t *testing.T) {
	h := newSite(t)
	const addr = "192.168.10.31"
	old := Device{ID: UnreadID("192.168.10.9"), Name: "old", Address: "192.168.10.9", Unread: true}
	h.list = []Device{old}
	h.ping(ClassDevice, "old", old.Address, true)
	h.run(10 * time.Minute)
	h.list = []Device{old, {ID: UnreadID(addr), Name: "舞台左", Address: addr, Unread: true}}
	h.ping(ClassDevice, "舞台左", addr, true)
	same(t, h.run(4*time.Minute)) // the card waits for its name and model
	h.list = []Device{old}
	h.ping(ClassDevice, "舞台左", addr, false)
	same(t, h.run(time.Minute), "新设备上线|🖥 设备：舞台左|19:59:00", "设备离线告警|🖥 设备：舞台左 (192.168.10.31)|20:03:10")
	h.ping(ClassDevice, "舞台左", addr, true)
	h.list = []Device{old, {ID: "d9", Name: "stage-left.local", Address: addr, Model: "C9300"}}
	same(t, h.run(10*time.Minute), "设备上线恢复|🖥 设备：舞台左 (192.168.10.31)|20:04:00")
	h.restart()
	same(t, h.run(10*time.Minute))

	// A switch without SNMP that was there all along is no new device.
	h.list = nil
	h.ping(ClassDevice, "old", old.Address, false)
	same(t, h.run(time.Minute), "设备离线告警|🖥 设备：old (192.168.10.9)|20:24:10")

	// Read before anything happens: one card, with what SNMP tells.
	h.list = []Device{{ID: UnreadID("192.168.10.32"), Name: "typed", Address: "192.168.10.32", Unread: true}}
	same(t, h.run(3*time.Minute))
	h.list = []Device{{ID: "d10", Name: "SW-32", Address: "192.168.10.32"}}
	same(t, h.run(8*time.Second), "新设备上线|🖥 设备：SW-32|20:25:00")
}

// Feishu refuses a card for a while: the cards that follow it wait.
func TestCardsKeepTheirOrderWhileRetried(t *testing.T) {
	h := slowSite(t)
	h.ap("U6 LR", true)
	h.ping(ClassDevice, "SW-1", "192.168.10.1", true)
	h.run(5 * time.Second)
	left := 3
	h.refuse = func(title string) bool {
		if strings.Contains(title, "新设备上线") && left > 0 {
			left--
			return true
		}
		return false
	}
	h.ap("U6 LR", false)
	h.ping(ClassDevice, "SW-1", "192.168.10.1", false)
	h.run(35 * time.Second)
	h.ap("U6 LR", true)
	h.run(2 * time.Minute)
	same(t, h.cards, "设备离线告警|🖥 设备：SW-1 (192.168.10.1)|19:49:15", // another device does not wait
		"新设备上线|📶 AP：U6 LR|19:49:00", "AP 掉线告警|📶 AP：U6 LR (192.168.40.15)|19:49:35", "AP 上线恢复|📶 AP：U6 LR (192.168.40.15)|19:49:40")

	// A recovery does not overtake its outage, nor the next outage it.
	h.cards = nil
	left = 4
	h.refuse = func(title string) bool {
		if strings.Contains(title, "设备上线恢复") && left > 0 {
			left--
			return true
		}
		return false
	}
	h.ping(ClassDevice, "SW-1", "192.168.10.1", true)
	h.run(3 * time.Second)
	h.ping(ClassDevice, "SW-1", "192.168.10.1", false)
	h.run(2 * time.Minute)
	if len(h.cards) != 2 || !strings.HasPrefix(h.cards[0], "设备上线恢复") || !strings.HasPrefix(h.cards[1], "设备离线告警") {
		t.Fatalf("cards: %v", h.cards)
	}
	h.cards = nil
	left = 3
	h.refuse = func(title string) bool {
		if strings.Contains(title, "AP 掉线告警") && left > 0 {
			left--
			return true
		}
		return false
	}
	h.ap("U6 LR", false)
	h.run(35 * time.Second)
	h.ap("U6 LR", true)
	h.run(2 * time.Minute)
	if len(h.cards) != 2 || !strings.HasPrefix(h.cards[0], "AP 掉线告警") || !strings.HasPrefix(h.cards[1], "AP 上线恢复") {
		t.Fatalf("cards: %v", h.cards)
	}
}

// Summary cards wait for older ones and never for each other.
func TestSummaryCardsKeepTheirOrder(t *testing.T) {
	h := newSite(t)
	addr := func(i int) string { return fmt.Sprintf("192.168.40.%d", i) }
	all := func(up bool, from, to int) {
		for i := from; i <= to; i++ {
			h.ping(ClassDevice, fmt.Sprint("SW-", i), addr(i), up)
		}
	}
	all(true, 1, 6)
	h.run(3 * time.Second)
	left := 4
	h.refuse = func(title string) bool {
		if strings.Contains(title, "离线") && left > 0 {
			left--
			return true
		}
		return false
	}
	all(false, 1, 6)
	h.run(12 * time.Second)
	all(true, 1, 6)
	h.run(2 * time.Second)
	all(false, 2, 6)
	h.run(3 * time.Minute)
	want := []string{"6 个目标同时离线", "6 个目标恢复", "5 个目标同时离线"}
	var got []string
	for _, c := range h.cards {
		title, _, _ := strings.Cut(c, "|")
		got = append(got, title)
	}
	same(t, got, want...)
}

// One scan finds several switches. All answer Ping, and SNMP reads them up
// to half a minute apart: one card, soon after the last of them. One that
// SNMP never reads does not hold the card for long.
func TestSwitchesOfOneScanShareACard(t *testing.T) {
	h := newSite(t)
	h.run(10 * time.Minute)
	h.cards = nil
	unread := func(i int) Device {
		a := fmt.Sprintf("192.168.10.%d", i)
		return Device{ID: UnreadID(a), Name: a, Address: a, Unread: true}
	}
	read := func(i int) Device {
		return Device{ID: fmt.Sprint("d", i), Name: fmt.Sprint("SW-", i), Address: fmt.Sprintf("192.168.10.%d", i)}
	}
	h.list = []Device{read(1), unread(2), unread(3)}
	same(t, h.run(28*time.Second))
	h.list = []Device{read(1), read(2), unread(3)}
	same(t, h.run(27*time.Second))
	h.list = []Device{read(1), read(2), read(3)}
	same(t, h.run(8*time.Second), "新设备上线 3 台|🖥 SW-1 (192.168.10.1)|19:59:00")

	h.cards = nil
	h.list = append(h.list, read(4), unread(5))
	same(t, h.run(55*time.Second))
	if got := h.run(10 * time.Second); len(got) != 1 || !strings.HasPrefix(got[0], "新设备上线|🖥 设备：SW-4|") {
		t.Fatalf("cards: %v", got)
	}
}
