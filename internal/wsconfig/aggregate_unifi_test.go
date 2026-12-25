package wsconfig_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// A new event has its APs on. With no controller filled in that is no
// mistake and reads nothing; one box alone is told.
func TestNewEventUniFi(t *testing.T) {
	check := func(edit func(*wsconfig.UniFi)) string {
		cand := wsconfig.Default()
		edit(&cand.Integrations.UniFi)
		var out []string
		for _, c := range wsconfig.Preflight("w", wsconfig.Default(), 0, 0, cand, wsconfig.Evidence{}, time.Now()).Checks {
			if c.ID == "integrations.unifi" {
				out = append(out, string(c.Status)+" "+c.Reason)
			}
		}
		m := wsconfig.Managed{UniFi: cand.Integrations.UniFi}
		if read := m.InfraSection() != nil; read != cand.Integrations.UniFi.Filled() {
			t.Errorf("infra section %v", read)
		}
		return strings.Join(out, ", ")
	}
	if !wsconfig.Default().Integrations.UniFi.Enabled {
		t.Fatal("off in a new event")
	}
	if got := check(func(*wsconfig.UniFi) {}); got != "" {
		t.Errorf("nothing filled in: %s", got)
	}
	if got := check(func(u *wsconfig.UniFi) { u.URL = "https://192.0.2.5" }); !strings.Contains(got, "unifi_account_missing") {
		t.Errorf("address alone: %s", got)
	}
	if got := check(func(u *wsconfig.UniFi) { u.Password = json.RawMessage(`{"$secret":{"value":"x"}}`) }); !strings.Contains(got, "unifi_url_invalid") {
		t.Errorf("password alone: %s", got)
	}
}
