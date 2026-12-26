package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/prom"
)

// emptyReader answers every request with no series (a Prometheus that has
// none of the configured data) and counts requests.
type emptyReader struct{ calls atomic.Int64 }

func (r *emptyReader) QueryRawSamples(context.Context, string, time.Time) ([]prom.RawSeries, error) {
	r.calls.Add(1)
	return nil, nil
}

const infraFile = `{"workspaces":[{"workspace_id":"demo",
 "isp":{"auto_discovery":false,"lines":[{"name":"电信","metric_target":"192.0.2.1","metric_ifindex":3,"gateway":"203.0.113.1"}]},
 "firewall":{"name":"fw","vip":"192.0.2.1","ha_mode":"active_standby","units":[{"name":"fw-a","address":"192.0.2.11"},{"name":"fw-b","address":"192.0.2.12"}]},
 "gateways":[{"name":"core","kind":"core","address":"192.0.2.50"}]}]}`

// The published infrastructure view, with and without identity values.
func TestInfraView(t *testing.T) {
	plan, err := infra.ParseFile(strings.NewReader(infraFile))
	if err != nil {
		t.Fatal(err)
	}
	rd := &emptyReader{}
	rt := infra.NewRuntime(infra.Options{Reader: rd})
	rt.Apply(plan)
	view := func(identity bool) map[string]any {
		v, ok := rt.Get("demo", identity)
		if !ok {
			t.Fatal("no view")
		}
		raw, err := json.Marshal(v)
		var out map[string]any
		if err == nil {
			err = json.Unmarshal(raw, &out)
		}
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if _, ok := rt.Get("demo", true); ok {
		t.Fatal("a view before the first refresh")
	}
	if err := rt.Refresh(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}
	calls := rd.calls.Load()
	full := view(true)
	snap := full["snapshot"].(map[string]any)
	sum := snap["summary"].(map[string]any)
	// No data: unknown, never healthy, never zero traffic.
	// The verdict is the read-time one on the view; the body carries the
	// per-domain verdicts only, so the two never contradict.
	if full["addresses_redacted"] != false || full["all_good"] != false || full["state"] == "healthy" ||
		full["monitoring_confidence"] == "complete" || sum["all_good"] != nil || sum["state"] != nil {
		t.Fatalf("summary %v / view %v %v %v", sum, full["state"], full["all_good"], full["monitoring_confidence"])
	}
	wan := snap["wan"].(map[string]any)
	if total := wan["total"].(map[string]any); total["in_bps"] != nil || total["complete"] != false {
		t.Fatalf("wan total %v", total)
	}
	raw, _ := json.Marshal(full)
	if !strings.Contains(string(raw), "192.0.2.11") {
		t.Fatal("operator view lacks addresses")
	}
	// Viewer: the addresses, no MAC anywhere.
	viewer := view(false)
	raw, _ = json.Marshal(viewer)
	if viewer["addresses_redacted"] != true || !strings.Contains(string(raw), "192.0.2.11") || macAddress.Match(raw) {
		t.Fatalf("viewer: %s", raw)
	}
	if rd.calls.Load() != calls {
		t.Fatal("a read queried Prometheus")
	}
}
