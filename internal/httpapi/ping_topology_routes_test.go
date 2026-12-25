package httpapi_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

var ipv4 = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)

// A whole MAC address: "02:00" alone also matches a time such as 03:02:00.
var macAddress = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(:[0-9a-f]{2}){5}\b`)

// B3 over HTTP: custom Ping writes (RBAC), and what the published Ping,
// players and screen views hold for a reader with and without identity
// values.
func TestB3PingAndPlayersRoutes(t *testing.T) {
	e := setup(t)
	rd := &emptyReader{}
	pl := &players.Runtime{}
	custom := &ping.CustomStore{Store: e.store}
	rt := ping.NewRuntime(ping.Options{Reader: rd, Custom: custom, Players: pl})
	pl.Ping = rt
	pcfg, err := ping.Validate("demo", ping.WorkspaceFile{
		Targets: []ping.TargetFile{{Job: "infra-core-ping", Address: "192.0.2.50", Name: "core"}},
		Custom:  ping.CustomFile{Enabled: true},
		Players: json.RawMessage(`{"enabled":true,"layout":"tournament-64-332","static":["1-1=10.10.1.11"],"macs":{"10.10.1.11":"02:00:00:00:00:01"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	plc, err := players.Parse(pcfg.Players)
	if err != nil {
		t.Fatal(err)
	}
	pl.Apply(map[string]players.Config{"demo": plc})
	rt.Apply([]ping.Config{pcfg})
	e2 := e.serve(httpapi.Deps{Ping: rt, Custom: custom, History: ping.NewHistorian(nil, custom), Players: pl})
	oper, viewer := e2.login("oper"), e2.login("viewer")
	ctx := context.Background()
	// C-R02: player targets are offered by the players refresh (after
	// validation), then the Ping refresh sees them.
	pl.Refresh(ctx)
	rt.Refresh(ctx, "demo")
	pl.Refresh(ctx)

	// Custom Ping: operator writes (CSRF), viewer cannot.
	change := map[string]any{"name": "dns", "group": "Remote", "kind": "ipv4", "address": "9.9.9.9", "enabled": true}
	viewer.do("POST", "/api/v2/workspaces/demo/ping/custom", change, 403, "X-CSRF-Token", viewer.csrf)
	oper.do("POST", "/api/v2/workspaces/demo/ping/custom", change, 403)
	created := data(oper.do("POST", "/api/v2/workspaces/demo/ping/custom", change, 201, "X-CSRF-Token", oper.csrf))
	id := created["id"].(string)
	oper.do("POST", "/api/v2/workspaces/demo/ping/custom", change, 409, "X-CSRF-Token", oper.csrf)
	bad := map[string]any{"name": "x", "group": "Remote", "kind": "ipv4", "address": "10.10.1.11", "enabled": true}
	// A player address is taken (V1: duplicate of the player network).
	if m := oper.do("POST", "/api/v2/workspaces/demo/ping/custom", bad, 409, "X-CSRF-Token", oper.csrf); !strings.Contains(m["error"].(map[string]any)["message"].(string), "duplicate_ip") {
		t.Fatalf("player address: %v", m)
	}
	bad["address"] = "not-an-ip"
	oper.do("POST", "/api/v2/workspaces/demo/ping/custom", bad, 400, "X-CSRF-Token", oper.csrf)
	oper.do("PATCH", "/api/v2/workspaces/demo/ping/custom/"+id, map[string]any{"expected_revision": 9, "change": change}, 409, "X-CSRF-Token", oper.csrf)
	rt.Refresh(ctx, "demo")
	pl.Refresh(ctx)

	pingView, _ := rt.Get("demo")
	for _, identity := range []bool{true, false} {
		if raw := string(pingView.Body(identity)); !strings.Contains(raw, "192.0.2.50") || !strings.Contains(raw, "10.10.1.11") {
			t.Fatalf("ping view (identity %v): %s", identity, raw)
		}
	}
	published, _ := pl.Get("demo")
	var pv map[string]any
	if err := json.Unmarshal(published.Body(true), &pv); err != nil {
		t.Fatal(err)
	}
	if pv["layout"].(map[string]any)["id"] != "tournament-64-332" || len(pv["teams"].([]any)) != 16 {
		t.Fatalf("players: %v", pv["layout"])
	}
	if raw := published.Body(false); macAddress.Match(raw) {
		t.Fatalf("viewer players view leaks identity values: %s", raw)
	}
	// Without a session: the screen, and nothing that writes.
	if raw := published.ScreenBody(); ipv4.Match(raw) || macAddress.Match(raw) || strings.Contains(string(raw), "evidence") || !strings.Contains(string(raw), `"rows"`) {
		t.Fatalf("screen projection: %s", raw)
	}
	tv := &client{env: &e2}
	tv.do("POST", "/api/v2/workspaces/demo/ping/custom", change, 401)
	// Delete with the expected revision.
	oper.do("DELETE", "/api/v2/workspaces/demo/ping/custom/"+id+"?expected_revision=1", nil, 204, "X-CSRF-Token", oper.csrf)
}

// B3-6 over HTTP: the published topology and its Inspector.
func TestB3TopologyRoutes(t *testing.T) {
	e := setup(t)
	rec := &topology.Recorder{Store: e.store}
	rt := &topology.Runtime{Store: e.store, Recorder: rec}
	rt.Apply(map[string]topology.Config{"demo": {Enabled: true, RefreshSeconds: 15}})
	e2 := e.serve(httpapi.Deps{Topology: rt})
	oper, viewer := e2.login("oper"), e2.login("viewer")
	oper.do("GET", "/api/v2/workspaces/demo/topology/nodes/x", nil, 503)
	if err := rt.RefreshOne(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}
	published, _ := rt.Get("demo")
	var v map[string]any
	if err := json.Unmarshal(published.Body(true), &v); err != nil {
		t.Fatal(err)
	}
	nodes := v["nodes"].([]any)
	if len(nodes) == 0 || v["seq"].(float64) < 1 {
		t.Fatalf("topology: %v", v)
	}
	for _, n := range nodes {
		if n.(map[string]any)["kind"] == "ap" {
			t.Fatal("AP node")
		}
	}
	id := nodes[0].(map[string]any)["id"].(string)
	in := data(oper.do("GET", "/api/v2/workspaces/demo/topology/nodes/"+id, nil, 200))
	if in["node"].(map[string]any)["id"] != id {
		t.Fatalf("inspector: %v", in)
	}
	oper.do("GET", "/api/v2/workspaces/demo/topology/nodes/nope", nil, 404)
	viewer.do("GET", "/api/v2/workspaces/demo/topology/nodes/"+id, nil, 200)
}
