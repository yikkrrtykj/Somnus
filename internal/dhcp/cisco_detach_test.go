package dhcp

import (
	"context"
	"testing"
	"time"
)

// "show ip dhcp server statistics" unsupported: statistics are unknown (nil),
// never four zero counters.
func TestCiscoStatisticsUnsupportedIsUnknown(t *testing.T) {
	out := ciscoOutputs(t)
	delete(out, "show ip dhcp server statistics") // the fake answers "% Invalid input"
	f := &fakeCisco{password: "pw", enable: "en", outputs: out}
	fp := "x"
	s := &Service{Provider: provider(ciscoCfg(startCisco(t, f)), &fp), Step: time.Second, Total: 5 * time.Second}
	v, err := s.Dashboard(context.Background(), "ws", false)
	if err != nil || v.Dashboard == nil {
		t.Fatalf("%+v %v", v, err)
	}
	if v.Dashboard.Statistics != nil {
		t.Fatalf("unsupported statistics shown as %+v", *v.Dashboard.Statistics)
	}
	// Control: a supported command still yields counters.
	f2 := &fakeCisco{password: "pw", enable: "en", outputs: ciscoOutputs(t)}
	s2 := &Service{Provider: provider(ciscoCfg(startCisco(t, f2)), &fp), Step: time.Second, Total: 5 * time.Second}
	if second, err := s2.Dashboard(context.Background(), "ws", false); err != nil || second.Dashboard.Statistics == nil {
		t.Fatalf("control: %+v %v", second, err)
	}
}

// A host key probe outlives the request that started it: closing the page
// must not turn into a device timeout.
func TestProbeHostKeyDetachedFromCaller(t *testing.T) {
	f := newFakeSSHSwitch(t, false)
	host, port := f.start(t)
	fp := "x"
	s := &Service{Provider: provider(Config{Kind: KindCiscoSSH}, &fp), Step: 2 * time.Second, Total: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := s.ProbeHostKey(ctx, "ws", &HostKeyProbeRequest{Address: host, Port: port})
	if err != nil {
		t.Fatalf("probe failed after the caller left: %v", err)
	}
	if res.FingerprintSHA256 == "" {
		t.Fatalf("no fingerprint: %+v", res)
	}
}
