package app

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/dhcp"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/logging"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

func TestDHCPPoolSignals(t *testing.T) {
	var leased, requests atomic.Int64
	var refuse, twins atomic.Bool
	var onRead atomic.Pointer[func()]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if refuse.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if f := onRead.Load(); f != nil {
			(*f)()
		}
		body, _ := io.ReadAll(r.Body)
		if twins.Load() {
			// Two networks with one display name; the second is full.
			if strings.Contains(string(body), "config-get") {
				_, _ = io.WriteString(w, `[{"result":0,"arguments":{"Dhcp4":{"subnet4":[
					{"id":1,"subnet":"10.1.0.0/24","user-context":{"name":"players"},"pools":[{"pool":"10.1.0.1 - 10.1.0.200"}]},
					{"id":2,"subnet":"10.3.0.0/24","user-context":{"name":"players"},"pools":[{"pool":"10.3.0.1 - 10.3.0.200"}]}]}}}]`)
				return
			}
			_, _ = io.WriteString(w, `[{"result":0,"arguments":{"result-set":{"columns":["subnet-id","total-addresses","assigned-addresses","declined-addresses"],"rows":[[1,200,100,0],[2,200,200,0]]}}}]`)
			return
		}
		if strings.Contains(string(body), "config-get") {
			_, _ = io.WriteString(w, `[{"result":0,"arguments":{"Dhcp4":{"subnet4":[
				{"id":1,"subnet":"10.1.0.0/24","user-context":{"name":"players"},"pools":[{"pool":"10.1.0.1 - 10.1.0.200"}]},
				{"id":2,"subnet":"10.2.0.0/29","pools":[{"pool":"10.2.0.1 - 10.2.0.5"}]}]}}}]`)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"result":0,"arguments":{"result-set":{"columns":["subnet-id","total-addresses","assigned-addresses","declined-addresses"],"rows":[[1,200,%d,0],[2,5,5,0]]}}}]`, leased.Load())
	}))
	defer srv.Close()
	cfg := config.Default()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	testutil.Database(t, cfg.DatabasePath())
	cfg.Listen = "127.0.0.1:0"
	ctx := context.Background()
	a, err := Open(ctx, cfg, logging.New(io.Discard, slog.LevelError), ModeServe)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO workspaces (id, name, mode, status, created_at) VALUES ('w', 'w', 'live', 'active', '2026-11-30T00:00:00Z')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fp, kind := "r1", dhcp.KindKea
	now := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	a.DHCP = &dhcp.Service{Now: func() time.Time { return now }, Provider: func(context.Context, string) (dhcp.Config, string, error) {
		return dhcp.Config{Kind: kind, URL: srv.URL}, fp, nil
	}}
	read := func(n int64) notify.Signal {
		t.Helper()
		leased.Store(n)
		now = now.Add(dhcpWatchEvery)
		a.dhcpWatchOnce(ctx, now)
		sigs := a.dhcpSignals("w", now)
		// The five-address network is full on purpose and is left out.
		if len(sigs) != 1 {
			t.Fatalf("%d signals: %+v", len(sigs), sigs)
		}
		return sigs[0]
	}
	for _, c := range []struct {
		leased int64
		want   notify.Status
		value  string
	}{{100, notify.StatusOK, "50"}, {165, notify.StatusHold, "82.5"}, {170, notify.StatusProblem, "85"}, {200, notify.StatusProblem, "100"}, {159, notify.StatusOK, "79.5"}} {
		if s := read(c.leased); s.Status != c.want || s.Detail[notify.DetailValue] != c.value || s.Detail[notify.DetailThreshold] != "85" {
			t.Fatalf("%d leased: %+v", c.leased, s)
		}
	}

	// A refused login is not tried again until the configuration changes.
	refuse.Store(true)
	read(180)
	n := requests.Load()
	for range 5 {
		now = now.Add(dhcpWatchEvery)
		a.dhcpWatchOnce(ctx, now)
	}
	if got := requests.Load(); got != n {
		t.Fatalf("%d more logins after the refusal", got-n)
	}
	if s := a.dhcpSignals("w", now); s[0].Status != notify.StatusUnknown {
		t.Fatalf("an old reading still counts: %+v", s[0])
	}
	refuse.Store(false)
	fp = "r2"
	if s := read(180); s.Status != notify.StatusProblem {
		t.Fatalf("after a new configuration: %+v", s)
	}
	// Another configuration is applied: the old server's reading is gone at
	// once, also when the change comes in the middle of a read.
	a.forgetDHCP("w")
	if s := a.dhcpSignals("w", now); len(s) != 0 {
		t.Fatalf("the old source still counts: %+v", s)
	}
	fp = "r2b"
	change := func() { a.forgetDHCP("w") }
	onRead.Store(&change)
	now = now.Add(dhcpWatchEvery)
	a.dhcpWatchOnce(ctx, now)
	if s := a.dhcpSignals("w", now); len(s) != 0 {
		t.Fatalf("a read that began before the change was kept: %+v", s)
	}
	onRead.Store(nil)
	twins.Store(true)
	now = now.Add(dhcpWatchEvery)
	a.dhcpWatchOnce(ctx, now)
	if s := a.dhcpSignals("w", now); len(s) != 2 || s[0].Status != notify.StatusOK || s[1].Status != notify.StatusProblem || s[0].Key == s[1].Key {
		t.Fatalf("two pools of one name: %+v", s)
	}
	// DHCP removed from the configuration.
	fp, kind = "r3", ""
	now = now.Add(dhcpWatchEvery)
	a.dhcpWatchOnce(ctx, now)
	if s := a.dhcpSignals("w", now); len(s) != 0 {
		t.Fatalf("still reported: %+v", s)
	}
}
