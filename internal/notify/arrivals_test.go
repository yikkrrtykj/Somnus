package notify

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

func TestNewDeviceCards(t *testing.T) {
	ctx := context.Background()
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")
	now := testutil.Clock(1000)
	var cards []string
	tr := transportFunc(func(c map[string]any) error {
		h := c["card"].(map[string]any)
		head := h["header"].(map[string]any)
		cards = append(cards, head["template"].(string)+"|"+head["title"].(map[string]any)["content"].(string)+"\n"+h["elements"].([]any)[0].(map[string]any)["content"].(string))
		return nil
	})
	ep, err := ParseWebhook("abcdef123456")
	if err != nil {
		t.Fatal(err)
	}
	on := true
	var list []Device
	service := func() *Service {
		return &Service{Store: st, Transport: tr, ArrivalQuiet: 20 * time.Second,
			Scopes: func(context.Context) ([]Scope, error) { return []Scope{{ID: "ws-a", Active: true}}, nil },
			Channel: func(context.Context, string) (Channel, error) {
				return Channel{Enabled: true, Endpoint: ep, Timezone: "UTC", EventName: "冬季赛", Rules: Rules{Enabled: map[string]bool{CategoryArrival: on}}}, nil
			},
			Signals: func(string, time.Time) []Signal { return nil },
			Devices: func(context.Context, string) ([]Device, error) { return list, nil }}
	}
	s := service()
	run := func(d time.Duration) []string {
		t.Helper()
		from := len(cards)
		for end := now.Add(d); now.Before(end); now = now.Add(5 * time.Second) {
			if err := s.Tick(ctx, now); err != nil {
				t.Fatal(err)
			}
		}
		return cards[from:]
	}
	sw := func(i int) Device {
		return Device{ID: fmt.Sprintf("d%02d", i), Name: fmt.Sprintf("SW-%02d", i), Address: fmt.Sprintf("10.0.0.%d", i), Model: "C9300-48P"}
	}

	// The first scan finds 25, a few at a time: one card for all of them.
	for i := 1; i <= 25; i++ {
		list = append(list, sw(i))
		if i%5 == 0 {
			if got := run(15 * time.Second); len(got) != 0 {
				t.Fatalf("a card while devices still appear: %v", got)
			}
		}
	}
	got := run(2 * time.Minute)
	if len(got) != 1 || !strings.HasPrefix(got[0], "blue|【冬季赛】🔵 新设备上线 25 台\n🖥 SW-01 (10.0.0.1、C9300-48P)\n") || !strings.Contains(got[0], "另外还有 5 台") {
		t.Fatalf("first scan: %v", got)
	}
	if got := run(10 * time.Minute); len(got) != 0 {
		t.Fatalf("reported again: %v", got)
	}

	// A restart in the quiet time loses nothing and repeats nothing.
	list = append(list, Device{ID: "ap:aa", Name: "AP-1", Address: "10.0.1.1", Model: "U6-LR", AP: true})
	if got := run(15 * time.Second); len(got) != 0 {
		t.Fatalf("too early: %v", got)
	}
	s = service()
	if got := run(2 * time.Minute); len(got) != 1 || !strings.Contains(got[0], "🔵 新设备上线\n📶 AP：AP-1\n🌐 IP：10.0.1.1\n🔧 型号：U6-LR\n⏰") {
		t.Fatalf("one AP: %v", got)
	}

	// A device that is away and comes back is not new; a rename is one card.
	keep := list
	list = list[1:]
	run(5 * time.Minute)
	list = append([]Device(nil), keep...)
	list[0].Name = "舞台左"
	list[25].Name = "AP-renamed"
	if got := run(3 * time.Minute); len(got) != 1 || !strings.HasPrefix(got[0], "yellow|【冬季赛】🟡 设备改名\n🖥 设备：舞台左\n✏️ 名称：SW-01 → 舞台左\n") {
		t.Fatalf("rename: %v", got)
	}

	// The first real name of a device known by its address is no rename.
	list = append(list, Device{ID: "x", Name: "10.0.0.99", Address: "10.0.0.99"})
	if got := run(2 * time.Minute); len(got) != 1 {
		t.Fatalf("unnamed: %v", got)
	}
	list[len(list)-1].Name = "SW-99"
	if got := run(3 * time.Minute); len(got) != 0 {
		t.Fatalf("first name: %v", got)
	}

	// Turned off: remembered, and not reported when it is turned on.
	on = false
	list = append(list, sw(40))
	run(3 * time.Minute)
	on = true
	if got := run(3 * time.Minute); len(got) != 0 {
		t.Fatalf("after turning it on: %v", got)
	}
}

// Devices that never stop appearing are still reported.
func TestNewDeviceCardDoesNotWaitForever(t *testing.T) {
	st := testutil.Store(t)
	testutil.Workspace(t, st, "ws-a")
	now := testutil.Clock(1000)
	sent, n := 0, 0
	ep, _ := ParseWebhook("abcdef123456")
	s := &Service{Store: st, Transport: transportFunc(func(map[string]any) error { sent++; return nil }),
		Scopes: func(context.Context) ([]Scope, error) { return []Scope{{ID: "ws-a", Active: true}}, nil },
		Channel: func(context.Context, string) (Channel, error) {
			return Channel{Enabled: true, Endpoint: ep, Rules: Rules{Enabled: map[string]bool{CategoryArrival: true}}}, nil
		},
		Devices: func(context.Context, string) ([]Device, error) {
			n++
			var out []Device
			for i := range n {
				out = append(out, Device{ID: fmt.Sprint("d", i), Name: fmt.Sprint("sw", i)})
			}
			return out, nil
		}}
	for end := now.Add(6 * time.Minute); now.Before(end); now = now.Add(10 * time.Second) {
		if err := s.Tick(context.Background(), now); err != nil {
			t.Fatal(err)
		}
	}
	if sent != 1 {
		t.Fatalf("sent %d cards in 6 minutes, want 1", sent)
	}
}
