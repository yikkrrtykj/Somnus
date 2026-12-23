package infra

import (
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
)

// distribution and stage share the infra-dist-ping job: one address under
// both is one probe, so the configuration is refused as a repeat.
func TestSameJobGatewayRefused(t *testing.T) {
	_, err := Validate(WorkspaceFile{ID: "ws", Gateways: []GatewayFile{
		{Name: "dist", Kind: "distribution", Address: "192.0.2.70"},
		{Name: "stage", Kind: "stage", Address: "192.0.2.70"},
	}})
	if err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("same job and address accepted: %v", err)
	}
	if _, err := Validate(WorkspaceFile{ID: "ws", Gateways: []GatewayFile{
		{Name: "dist", Kind: "distribution", Address: "192.0.2.70"},
		{Name: "core", Kind: "core", Address: "192.0.2.70"},
	}}); err != nil {
		t.Fatalf("different jobs on one address: %v", err)
	}
}

// A scrape interval that can never yield a rate is a configuration error.
func TestScrapeIntervalBeyondRateWindowRefused(t *testing.T) {
	for _, w := range []WorkspaceFile{
		{ID: "ws", FirewallScrapeInterval: config.Duration(60 * time.Second)},
		{ID: "ws", SwitchIfmibInterval: config.Duration(60 * time.Second)},
	} {
		if _, err := Validate(w); err == nil {
			t.Fatalf("60s interval accepted: %+v", w)
		}
	}
	if _, err := Validate(WorkspaceFile{ID: "ws", FirewallScrapeInterval: config.Duration(MaxScrapeInterval), SwitchIfmibInterval: config.Duration(MaxScrapeInterval)}); err != nil {
		t.Fatalf("30s refused: %v", err)
	}
}

// An AP over the loss or RTT threshold is degraded: it counts as lossy,
// never as unknown.
func TestWirelessDegradedAPCountedLossy(t *testing.T) {
	w := ComputeWireless(Wireless{Enabled: true}, APTargetSet{State: "current"}, nil, "", []GatewayResult{{State: Degraded}, {State: "up"}}, time.Now())
	if w.ICMP.Lossy != 1 || w.ICMP.Unknown != 0 {
		t.Fatalf("degraded AP: lossy=%d unknown=%d", w.ICMP.Lossy, w.ICMP.Unknown)
	}
}

// ifOperStatus notPresent / lowerLayerDown read down in both views.
func TestOperStatusSharedMapping(t *testing.T) {
	for v, want := range map[float64]string{1: "up", 2: "down", 6: "down", 7: "down", 3: "", 5: ""} {
		if got := operStatus(v); got != want {
			t.Fatalf("ifOperStatus %v -> %q, want %q", v, got, want)
		}
	}
}
