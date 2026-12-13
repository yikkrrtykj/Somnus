package wsconfig_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// VB-10: business VLANs defined in the managed infra section configure the
// module; pre-flight must not also report it as unconfigured. Without any
// VLAN the warning stays.
func TestBusinessVLANUnconfiguredOnlyWithoutVLANs(t *testing.T) {
	warned := func(cand wsconfig.Aggregate) bool {
		r := wsconfig.Preflight("ev", wsconfig.Default(), 0, 0, cand, wsconfig.Evidence{}, time.Now())
		for _, c := range r.Checks {
			if c.Reason == "business_vlan_unconfigured" {
				return true
			}
		}
		return false
	}
	bare := wsconfig.Default()
	bare.BusinessVLAN = wsconfig.Module{Enabled: true}
	if !warned(bare) {
		t.Fatal("enabled business VLAN without any VLAN is not reported")
	}
	withInfra := bare
	withInfra.Infra = json.RawMessage(`{"isp":{"lines":[],"capacity":[]},"tunnels":[],"business_vlans":[{"name":"players","purpose":"player","target":"192.0.2.1","vlan":10}],"gateways":[],"resources":[]}`)
	if warned(withInfra) {
		t.Fatal("business VLANs in the infra section reported as unconfigured")
	}
}
