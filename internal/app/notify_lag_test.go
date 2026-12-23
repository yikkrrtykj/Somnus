package app

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

func lagView(coreMember, stageMember string) *topology.Published {
	members := func(st string) []topology.LAGMember {
		return []topology.LAGMember{{Port: "m1", Name: "Te1/0/1", Status: "up"}, {Port: "m2", Name: "Te2/0/1", Status: st}}
	}
	return &topology.Published{
		Nodes: []topology.NodeView{{Node: topology.Node{ID: "core", Role: "core"}}, {Node: topology.Node{ID: "a", Role: "access"}}},
		LAGs: []topology.LAG{
			{Device: "a", DeviceName: "stage-a", Port: "apo", Name: "Po1", Status: "up", Members: members(stageMember), Peer: "core", PeerName: "core-1", PeerPort: "cpo"},
			{Device: "core", DeviceName: "core-1", Address: "10.0.0.1", Port: "cpo", Name: "Po11", Status: "up", Members: members(coreMember), Peer: "a", PeerName: "stage-a", PeerPort: "apo"},
		},
	}
}

func wasUp(string, string) bool { return true }

func lagSig(t *testing.T, sigs []notify.Signal, port string) notify.Signal {
	t.Helper()
	for _, s := range sigs {
		if s.Key == "network:lag:"+port {
			return s
		}
	}
	t.Fatalf("no signal of %s in %+v", port, sigs)
	return notify.Signal{}
}

func TestLAGSignals(t *testing.T) {
	// Both ends see the cut: only the core's end alerts.
	sigs := lagSignals(lagView("down", "down"), nil, true, wasUp)
	if c, a := lagSig(t, sigs, "cpo"), lagSig(t, sigs, "apo"); c.Status != notify.StatusProblem || c.Suppressed || a.Status != notify.StatusProblem || !a.Suppressed ||
		c.Detail["down_ports"] != "Te2/0/1" || c.Detail["peer_device"] != "stage-a" {
		t.Fatalf("both ends: %+v %+v", c, a)
	}
	// Only the far end sees it (one-way fibre, or the core is not read).
	sigs = lagSignals(lagView("up", "down"), nil, true, wasUp)
	if c, a := lagSig(t, sigs, "cpo"), lagSig(t, sigs, "apo"); c.Status != notify.StatusOK || a.Suppressed || a.Status != notify.StatusProblem {
		t.Fatalf("far end only: %+v %+v", c, a)
	}
	// The switch behind it is off: its own card says so.
	off := []notify.Signal{{Class: notify.ClassDevice, Status: notify.StatusProblem, Detail: map[string]string{"device_id": "a"}}}
	if c := lagSig(t, lagSignals(lagView("down", "unknown"), off, true, wasUp), "cpo"); !c.Suppressed {
		t.Fatalf("peer offline: %+v", c)
	}
	// Never an alert or a recovery from a state nobody read, or an old view.
	if c := lagSig(t, lagSignals(lagView("unknown", "up"), nil, true, wasUp), "cpo"); c.Status != notify.StatusUnknown {
		t.Fatalf("unread member: %+v", c)
	}
	if c := lagSig(t, lagSignals(lagView("up", "up"), nil, false, wasUp), "cpo"); c.Status != notify.StatusUnknown {
		t.Fatalf("expired view: %+v", c)
	}
}

// A port-channel is configured before the cables are in, and with more
// members than cables: what was never up does not alert, what was up and
// went down does, also after a restart. One that is shut down does not.
func TestLAGWithoutCableIsQuiet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lag_up.json")
	a := &App{LAGUp: infra.NewAnswered(path), Logger: slog.New(slog.DiscardHandler)}
	view := func(agg string, members ...string) *topology.Published {
		v := &topology.Published{LAGs: []topology.LAG{{Device: "core", Port: "po", Name: "Po11", Status: agg}}}
		for i, st := range members {
			v.LAGs[0].Members = append(v.LAGs[0].Members, topology.LAGMember{Port: string(rune('1' + i)), Name: "Te1/0/" + string(rune('1'+i)), Status: st})
		}
		return v
	}
	check := func(step string, v *topology.Published, want notify.Status, down string) {
		t.Helper()
		s := lagSig(t, a.networkLAGs("w", v, nil, true), "po")
		if s.Status != want || s.Detail["down_ports"] != down {
			t.Fatalf("%s: %+v", step, s)
		}
	}
	check("nothing plugged in", view("down", "down", "down"), notify.StatusVoid, "")
	check("one cable", view("up", "up", "down"), notify.StatusOK, "")
	a.LAGUp = infra.NewAnswered(path) // restart
	check("that cable is out", view("down", "down", "down"), notify.StatusProblem, "Te1/0/1")
	check("both cables", view("up", "up", "up"), notify.StatusOK, "")
	a.LAGUp = infra.NewAnswered(path)
	check("the second is out", view("up", "up", "down"), notify.StatusProblem, "Te1/0/2")
	v := view("up", "up", "down")
	v.LAGs[0].Members[1].AdminDown = true
	check("shut down on the switch", v, notify.StatusOK, "")
	v = view("down", "down", "down")
	v.LAGs[0].AdminDown = true
	check("the whole channel is shut down", v, notify.StatusVoid, "")
}

func TestLAGCard(t *testing.T) {
	at := time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)
	card := func(kind, member, lag string) string {
		v := lagView(member, "up")
		v.LAGs[1].Status = lag
		s := lagSig(t, lagSignals(v, nil, true, wasUp), "cpo")
		s.Detail[notify.DetailClass] = s.Class
		return cardString(notify.Card(notify.Message{Kind: kind, Category: s.Category, Subject: s.Subject, Since: at, At: at.Add(65 * time.Second), Detail: s.Detail, Timezone: "Asia/Shanghai"}))
	}
	for _, c := range []struct {
		kind, member, lag string
		want              []string
	}{
		{"firing", "down", "up", []string{"链路聚合告警", "core-1 (10.0.0.1)", "异常接口：Te2/0/1 / Po11", "对端交换机：stage-a", "只剩 Te1/0/1 在用"}},
		{"firing", "down", "down", []string{"聚合口整组断开"}},
		{"firing", "up", "down", []string{"Po11（聚合口）", "聚合配置不一致"}},
		{"resolved", "down", "up", []string{"链路聚合恢复", "Te2/0/1", "1 分 5 秒"}},
	} {
		got := card(c.kind, c.member, c.lag)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: no %q in %s", c, w, got)
			}
		}
	}
}

func cardString(c map[string]any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(c)
	return b.String()
}
