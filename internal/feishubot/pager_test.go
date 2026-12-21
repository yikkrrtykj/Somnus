package feishubot

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func cardTitle(c map[string]any) string {
	return c["header"].(map[string]any)["title"].(map[string]any)["content"].(string)
}

// pageButtons returns the page numbers of a card's page buttons.
func pageButtons(t *testing.T, c map[string]any) (session string, pages []string) {
	t.Helper()
	raw, _ := json.Marshal(c)
	var v struct {
		Body struct {
			Elements []struct {
				Tag     string `json:"tag"`
				Columns []struct {
					Elements []struct {
						Behaviors []struct {
							Value map[string]string `json:"value"`
						} `json:"behaviors"`
					} `json:"elements"`
				} `json:"columns"`
			} `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for _, e := range v.Body.Elements {
		for _, col := range e.Columns {
			for _, b := range col.Elements {
				for _, beh := range b.Behaviors {
					if beh.Value["action"] == ActionPage {
						session = beh.Value["session"]
						pages = append(pages, beh.Value["page"])
					}
				}
			}
		}
	}
	return session, pages
}

func manyDevices(n int) Network {
	net := Network{At: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
	for i := 0; i < n; i++ {
		net.Devices = append(net.Devices, Device{Name: fmt.Sprintf("sw-%03d", i), Address: fmt.Sprintf("10.0.%d.%d", i/200, i%200+1), State: StateUp})
	}
	return net
}

func TestPagerTurnsInspectionIntoOnePagedCard(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	p := NewPager(func() time.Time { return now })
	cards := NetworkCards(manyDevices(80), "zh-CN", "SG", time.UTC)
	if len(cards) < 3 {
		t.Fatalf("fixture has %d pages", len(cards))
	}
	single := NetworkCards(manyDevices(2), "zh-CN", "SG", time.UTC)
	if got := p.Paginate("ev", "oc_a", "zh-CN", single); len(got) != 1 {
		t.Fatal("a one-page answer changed")
	} else if _, b := pageButtons(t, got[0]); len(b) != 0 {
		t.Fatalf("a one-page answer got buttons %v", b)
	}
	out := p.Paginate("ev", "oc_a", "zh-CN", cards)
	if len(out) != 1 || cardTitle(out[0]) != cardTitle(cards[0]) {
		t.Fatalf("paginated answer: %d cards", len(out))
	}
	session, b := pageButtons(t, out[0])
	if session == "" || strings.Join(b, ",") != "2" {
		t.Fatalf("first page buttons %q %v", session, b)
	}
	press := func(page string, mutate func(*CardAction)) map[string]any {
		a := CardAction{ChatID: "oc_a", Value: map[string]string{"action": ActionPage, "ws": "ev", "session": session, "page": page}}
		if mutate != nil {
			mutate(&a)
		}
		return p.Page(a, "zh-CN")
	}
	last := fmt.Sprint(len(cards))
	for i := 2; i <= len(cards); i++ {
		resp := press(fmt.Sprint(i), nil)
		c := resp["card"].(map[string]any)["data"].(map[string]any)
		if cardTitle(c) != cardTitle(cards[i-1]) {
			t.Fatalf("page %d shows %q", i, cardTitle(c))
		}
		_, b := pageButtons(t, c)
		want := fmt.Sprintf("%d,%d", i-1, i+1)
		if fmt.Sprint(i) == last {
			want = fmt.Sprint(i - 1)
		}
		if strings.Join(b, ",") != want {
			t.Fatalf("page %d buttons %v, want %s", i, b, want)
		}
	}
	// The stored cards are not changed by showing them.
	again := press("1", nil)["card"].(map[string]any)["data"].(map[string]any)
	if _, b := pageButtons(t, again); strings.Join(b, ",") != "2" {
		t.Fatalf("page 1 again %v", b)
	}
	for name, m := range map[string]func(*CardAction){
		"other chat":      func(a *CardAction) { a.ChatID = "oc_b" },
		"other workspace": func(a *CardAction) { a.Value["ws"] = "other" },
		"unknown session": func(a *CardAction) { a.Value["session"] = "nope" },
		"page past end":   func(a *CardAction) { a.Value["page"] = "99" },
		"bad page":        func(a *CardAction) { a.Value["page"] = "x" },
	} {
		if resp := press("1", m); resp["card"] != nil || resp["toast"] == nil {
			t.Fatalf("%s accepted: %v", name, resp)
		}
	}
	now = now.Add(PageTTL)
	if resp := press("2", nil); resp["card"] != nil || !strings.Contains(fmt.Sprint(resp["toast"]), "过期") {
		t.Fatalf("expired session: %v", resp)
	}
}

// A full store falls back to separate cards rather than dropping pages.
func TestPagerFullStoreKeepsAllCards(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	p := NewPager(func() time.Time { return now })
	cards := NetworkCards(manyDevices(80), "en-US", "", time.UTC)
	for i := 0; i < maxPageSessions; i++ {
		if got := p.Paginate("ev", "oc_a", "en-US", cards); len(got) != 1 {
			t.Fatalf("session %d not stored", i)
		}
	}
	if got := p.Paginate("ev", "oc_a", "en-US", cards); len(got) != len(cards) {
		t.Fatalf("full store sent %d of %d cards", len(got), len(cards))
	}
	now = now.Add(PageTTL)
	if got := p.Paginate("ev", "oc_a", "en-US", cards); len(got) != 1 {
		t.Fatal("expired sessions were not released")
	}
}
