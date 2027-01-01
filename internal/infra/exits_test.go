package infra

import (
	"reflect"
	"testing"
)

// The lines found on the firewall, those typed and the gateways typed are the
// same lines told in three ways.
func TestExits(t *testing.T) {
	found := []Line{
		{Name: "Telecom", Gateway: "198.51.100.1", WANIP: "198.51.100.2", Origin: OriginDiscovered, State: LineCurrent, Observation: ObservationLogical},
		{Name: "Unicom", WANIP: "198.51.101.2", Origin: OriginManualFixed, State: LineCurrent, Observation: ObservationLogical},
		{Name: "Gone", Gateway: "198.51.102.1", Origin: OriginDiscovered, State: LineHistorical, Observation: ObservationLogical},
		{Name: "Telecom unit 2", Gateway: "198.51.103.1", Origin: OriginDiscovered, State: LineCurrent, Observation: ObservationMember},
	}
	cfg := Config{ISP: ISPConfig{AutoDiscovery: true, Lines: []ISPLineFile{{Name: "telecom"}, {Name: "unicom", Gateway: "198.51.101.1"}, {Name: "Mobile"}}},
		Gateways: []Gateway{{GatewayFile: GatewayFile{Name: "Mobile", Kind: "isp_gateway", Address: "198.51.104.1"}}, {GatewayFile: GatewayFile{Name: "Core", Kind: "core", Address: "10.0.0.1"}},
			{GatewayFile: GatewayFile{Name: "Telecom gateway", Kind: "isp_gateway", Address: "198.51.100.1"}}}}
	want := []Exit{{"Telecom", "198.51.100.1", "198.51.100.2"}, {"Unicom", "198.51.101.1", "198.51.101.2"}, {"Mobile", "198.51.104.1", ""}}
	if got := exits(cfg, found); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	cfg.ISP = ISPConfig{}
	cfg.Gateways = nil
	if got := exits(cfg, found); len(got) != 1 || got[0].Name != "Unicom" {
		t.Fatalf("found lines count without discovery: %+v", got)
	}
}
