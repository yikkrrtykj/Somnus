package topology

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

func TestLAGsOf(t *testing.T) {
	nodes := []Node{{ID: "core", Kind: "switch", Role: "core", Name: "core-1"}, {ID: "a", Kind: "switch", Role: "access", Name: "stage-a"}}
	live := func(p InspectorPort, st string) InspectorPort { p.Live = livePort(st); return p }
	meta := map[string]nodeMeta{
		"core": {ManagementAddresses: []string{"10.0.0.1"}, Ports: []InspectorPort{
			lagPort("cpo", "Po1", "up", "c1"), physPort("c1", "Te1/0/1", "cpo", "up"),
			// Broken and no longer a member for the switch: still counted.
			physPort("c2", "Te2/0/1", "", "down"),
			// Taken out and in use elsewhere: not counted.
			physPort("c3", "Te1/0/9", "", "up"),
			lagPort("cpo9", "Po9", "up", "c9"), physPort("c9", "Te1/0/8", "cpo9", "up"),
		}},
		"a": {Ports: []InspectorPort{
			lagPort("apo", "Po1", "up", "a1", "a2"), physPort("a1", "Te1/1/1", "apo", "up"),
			// The counters are newer than the collector's state.
			live(physPort("a2", "Te2/1/1", "apo", "up"), "down"),
		}},
	}
	links := lagLinks{left: map[string]string{"c2": "cpo", "c3": "cpo9"},
		peers: map[string]End{"c1": {Device: "a", Port: "a1"}, "a1": {Device: "core", Port: "c1"}, "c2": {Device: "a", Port: "a2"}, "a2": {Device: "core", Port: "c2"}}}
	got := lagsOf(nodes, meta, links)
	if len(got) != 2 {
		t.Fatalf("a single-member aggregate has no redundancy to lose: %+v", got)
	}
	c, a := got[0], got[1]
	if c.Name != "Po1" || c.Address != "10.0.0.1" || len(c.Members) != 2 || c.Members[1] != (LAGMember{Port: "c2", Name: "Te2/0/1", Status: "down"}) ||
		c.Peer != "a" || c.PeerName != "stage-a" || c.PeerPort != "apo" {
		t.Fatalf("core: %+v", c)
	}
	if a.Members[1].Status != "down" || a.PeerPort != "cpo" {
		t.Fatalf("access: %+v", a)
	}
}

func TestLoadLAGLinks(t *testing.T) {
	s := testutil.Store(t)
	testutil.Workspace(t, s, "w")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(h int) string { return timefmt.Format(now.Add(time.Duration(h) * time.Hour)) }
	err := s.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO devices (workspace_id, id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at) VALUES ('w', 'd', 'switch', 'core', 'verified', 'active', 'd', ?, ?)`, at(-100), at(-100)); err != nil {
			return err
		}
		for _, p := range []string{"po1", "po2", "m1", "m2", "m3"} {
			if _, err := tx.Exec(`INSERT INTO ports (workspace_id, device_id, id, name_key, display_name, kind, state, created_at, updated_at) VALUES ('w', 'd', ?, ?, ?, 'physical', 'present', ?, ?)`, p, p, p, at(-100), at(-100)); err != nil {
				return err
			}
		}
		for _, m := range []struct {
			member, lag string
			from, to    any
		}{
			{"m1", "po2", at(-90), at(-50)}, {"m1", "po1", at(-50), at(-1)}, // left po1 last
			{"m2", "po1", at(-90), at(-80)},                            // too long ago
			{"m3", "po1", at(-90), at(-2)}, {"m3", "po2", at(-2), nil}, // moved
		} {
			if _, err := tx.Exec(`INSERT INTO lag_members (workspace_id, device_id, lag_port_id, member_port_id, valid_from, valid_to) VALUES ('w', 'd', ?, ?, ?, ?)`, m.lag, m.member, m.from, m.to); err != nil {
				return err
			}
		}
		l, err := loadLAGLinks(context.Background(), tx, "w", now)
		if err != nil {
			return err
		}
		if len(l.left) != 1 || l.left["m1"] != "po1" {
			t.Errorf("left: %v", l.left)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func livePort(st string) *infra.PortMetrics { return &infra.PortMetrics{Status: st} }
