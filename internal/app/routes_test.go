package app

import (
	"reflect"
	"testing"

	"github.com/yikkrrtykj/somnus/internal/ping"
	"github.com/yikkrrtykj/somnus/internal/routetrace"
)

// What can be traced: game servers, what was added on the Ping page, the
// gateways of the lines. Never a switch, a player or the firewall itself.
func TestTraceable(t *testing.T) {
	target := func(group, key, address, custom string) ping.Result {
		return ping.Result{Target: ping.Target{Group: group, Key: key, Name: key, Address: address, CustomID: custom}}
	}
	got := traceable([]ping.Result{
		target(ping.GroupCore, "core", "10.0.0.1", ""), target(ping.GroupStage, "stage", "10.0.0.2", ""), target(ping.GroupWAN, "outside", "198.51.100.2", ""),
		target(ping.GroupPlayer, "player", "10.1.0.5", ""), target(ping.GroupAP, "ap", "10.2.0.5", ""), target(ping.GroupFirewallVIP, "fw", "10.0.0.254", ""),
		target(ping.GroupISP, "infra-isp-ping|198.51.100.1", "198.51.100.1", ""),
		target(ping.GroupCustom, "custom:c1:r3", "203.0.113.9", "c1"), target(ping.GroupCustom, "custom:c2:r1", "203.0.113.5", "c2"),
		target(ping.GroupServer, "infra-srv-ping|203.0.113.5", "203.0.113.5", ""),
	})
	want := []routetrace.Target{
		{Key: "infra-srv-ping|203.0.113.5", Name: "infra-srv-ping|203.0.113.5", Group: "server", Address: "203.0.113.5"},
		{Key: "custom:c1", Name: "custom:c1:r3", Group: "custom", Address: "203.0.113.9"},
		{Key: "custom:c2", Name: "custom:c2:r1", Group: "custom", Address: "203.0.113.5"},
		{Key: "infra-isp-ping|198.51.100.1", Name: "infra-isp-ping|198.51.100.1", Group: "isp", Address: "198.51.100.1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

// How they answer goes by the same keys; what is not known is not "up".
func TestRouteReadings(t *testing.T) {
	rtt, loss := 30.0, 0.0
	target := func(group, key, reach string) ping.Result {
		return ping.Result{Target: ping.Target{Group: group, Key: key, Address: "203.0.113.5"}, Reachability: reach, RTTms: &rtt, Loss: &loss}
	}
	custom := target(ping.GroupCustom, "custom:c1:r3", "up")
	custom.CustomID = "c1"
	got := routeReadings([]ping.Result{custom, target(ping.GroupServer, "s", "down"), target(ping.GroupISP, "g", "stale"), target(ping.GroupCore, "core", "up")})
	want := []routetrace.Reading{
		{Key: "custom:c1", Address: "203.0.113.5", Up: true, RTTms: &rtt, Loss: &loss},
		{Key: "s", Address: "203.0.113.5", RTTms: &rtt, Loss: &loss},
		{Key: "g", Address: "203.0.113.5", RTTms: &rtt, Loss: &loss},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}
