package ping

import (
	"context"
	"testing"
)

// A disabled custom target no longer probes its address, so it must not keep
// a player target on that address from being published.
func TestDisabledCustomTargetFreesPlayerAddress(t *testing.T) {
	s, c := newCustomStore(t)
	ctx := context.Background()
	g := &allowGuard{}
	off := false
	if _, err := s.Create(ctx, g, "w1", CustomChange{Name: sp("on"), Group: sp("Remote"), Kind: sp(KindIPv4), Address: sp("10.20.0.1")}, openPolicy); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, g, "w1", CustomChange{Name: sp("off"), Group: sp("Remote"), Kind: sp(KindIPv4), Address: sp("10.20.0.2"), Enabled: &off}, openPolicy); err != nil {
		t.Fatal(err)
	}
	cfg, err := Validate("w1", WorkspaceFile{Custom: CustomFile{Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(Options{Reader: &promqlFake{}, Now: c.now, Custom: s})
	rt.Apply([]Config{cfg})
	out, dropped, err := rt.ValidatePlayerTargets(ctx, "w1", []Target{playerTarget("10.20.0.1"), playerTarget("10.20.0.2")})
	if err != nil {
		t.Fatal(err)
	}
	if dropped["10.20.0.1"] != PlayerOccupiedCustom {
		t.Fatalf("enabled custom address not held: %v", dropped)
	}
	if len(out) != 1 || out[0].Address != "10.20.0.2" {
		t.Fatalf("disabled custom address still held: out=%+v dropped=%v", out, dropped)
	}
}
