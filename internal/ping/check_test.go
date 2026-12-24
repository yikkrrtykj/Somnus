package ping

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

func TestCheckValid(t *testing.T) {
	for _, c := range []struct {
		in, want Check
		ok       bool
	}{
		{Check{}, Check{Probe: ProbeICMP}, true},
		{Check{Probe: ProbeICMP, Port: 80}, Check{}, false},
		{Check{Probe: ProbeTCP, Port: 1935}, Check{Probe: ProbeTCP, Port: 1935}, true},
		{Check{Probe: ProbeTCP}, Check{}, false},
		{Check{Probe: ProbeTCP, Port: 70000}, Check{}, false},
		{Check{Probe: ProbeTCP, Port: 80, Path: "/"}, Check{}, false},
		{Check{Probe: ProbeHTTP}, Check{Probe: ProbeHTTP, Port: 80, Path: "/"}, true},
		{Check{Probe: ProbeHTTPS, Path: "/a/b"}, Check{Probe: ProbeHTTPS, Port: 443, Path: "/a/b"}, true},
		{Check{Probe: ProbeHTTP, Path: "/?token=x"}, Check{}, false},
		{Check{Probe: ProbeHTTP, Path: "@evil/"}, Check{}, false},
		{Check{Probe: ProbeHTTP, Path: "/a b"}, Check{}, false},
		{Check{Probe: ProbeHTTP, Path: "/" + strings.Repeat("a", 256)}, Check{}, false},
		{Check{Probe: "udp", Port: 53}, Check{}, false},
	} {
		if got, ok := c.in.valid(); ok != c.ok || ok && got != c.want {
			t.Errorf("%+v: %+v %v", c.in, got, ok)
		}
	}
}

// 已在 Ping 的地址可以再加服务检测，同一个服务只能加一次；选手网段和别的
// 赛事占用的地址不行。服务检测也不占地址，之后仍能加 Ping。
func TestServiceCheckOnAPingedAddress(t *testing.T) {
	s, _ := newCustomStore(t)
	ctx := context.Background()
	g := &allowGuard{}
	source := "infra-srv-ping"
	taken := func(netip.Addr) (string, string) { return PolicyDuplicate, source }
	add := func(check *Check, policy PolicyFunc) (CustomTarget, error) {
		return s.Create(ctx, g, "w1", CustomChange{Name: sp("推流"), Group: sp("Other"), Kind: sp(KindIPv4), Address: sp("10.0.0.5"), Check: check}, policy)
	}
	if _, err := add(nil, taken); code(err) != PolicyDuplicate {
		t.Fatalf("a second ping of the address: %v", err)
	}
	c, err := add(&Check{Probe: ProbeTCP, Port: 1935}, taken)
	if err != nil || c.Probe != ProbeTCP || c.Port != 1935 {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := add(&Check{Probe: ProbeTCP, Port: 1935}, taken); code(err) != "custom_ping_duplicate_target" {
		t.Fatalf("the same service twice: %v", err)
	}
	if _, err := add(&Check{Probe: ProbeHTTP}, taken); err != nil {
		t.Fatal(err)
	}
	for _, source = range []string{"player-network", heldByOther} {
		if _, err := add(&Check{Probe: ProbeTCP, Port: 22}, taken); code(err) != PolicyDuplicate {
			t.Fatalf("%s: %v", source, err)
		}
	}
	if _, err := add(&Check{Probe: ProbeTCP}, taken); code(err) != "custom_ping_invalid_check" {
		t.Fatalf("no port: %v", err)
	}

	source = "infra-srv-ping"

	// The check changes with the address only, and starts a new endpoint.
	kept, err := s.Update(ctx, g, "w1", c.ID, c.Revision, CustomChange{Name: sp("推流服务器")}, taken)
	if err != nil || kept.Check != c.Check || kept.EndpointRevision != c.EndpointRevision {
		t.Fatalf("%+v %v", kept, err)
	}
	if _, err := s.Update(ctx, g, "w1", c.ID, kept.Revision, CustomChange{Check: &Check{Probe: ProbeTCP, Port: 443}}, taken); code(err) != "custom_ping_invalid_fields" {
		t.Fatalf("a check without an address: %v", err)
	}
	moved, err := s.Update(ctx, g, "w1", c.ID, kept.Revision, CustomChange{Kind: sp(KindIPv4), Address: sp("10.0.0.5"), Check: &Check{Probe: ProbeTCP, Port: 443}}, taken)
	if err != nil || moved.Port != 443 || moved.EndpointRevision == c.EndpointRevision {
		t.Fatalf("%+v %v", moved, err)
	}
	ts, _, _, err := s.Load(ctx, "w1")
	if err != nil || len(ts) != 2 {
		t.Fatalf("%+v %v", ts, err)
	}

	// In the running policy too.
	cfg := Config{WorkspaceID: "w1"}
	a := netip.MustParseAddr("10.0.0.5")
	infraTargets := []Target{{Job: "infra-srv-ping", Address: "10.0.0.5"}}
	for _, targets := range [][]Target{nil, infraTargets} {
		ps := newCustomPolicySet("w1", cfg, targets, ts, nil, infra.Bindings{}, false)
		if code, _ := ps.check(a, moved.ID); code != PolicyOK {
			t.Errorf("service check with %d infrastructure targets: %s", len(targets), code)
		}
		want := PolicyOK
		if len(targets) > 0 {
			want = PolicyDuplicate
		}
		if code, _ := ps.check(a, "another ping"); code != want {
			t.Errorf("ping with %d infrastructure targets: %s", len(targets), code)
		}
		if code, _ := policy(cfg, targets, ts, nil, "another ping").Check(a); code != want {
			t.Errorf("ping with %d infrastructure targets: %s", len(targets), code)
		}
	}
	held := infra.Bindings{Holders: map[string][]string{"10.0.0.5": {"w2"}}}
	if code, _ := newCustomPolicySet("w1", cfg, nil, ts, nil, held, true).check(a, moved.ID); code != PolicyDuplicate {
		t.Errorf("held by another workspace: %s", code)
	}
}

func TestFileSDChecks(t *testing.T) {
	body, err := FileSD("ws", []PublishTarget{
		{ID: "1", IP: "10.0.0.5"},
		{ID: "2", IP: "10.0.0.5", Check: Check{Probe: ProbeTCP, Port: 1935}, Host: "live.example"},
		{ID: "3", IP: "10.0.0.6", Check: Check{Probe: ProbeHTTPS, Port: 8443, Path: "/ok"}, Host: "live.example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var groups []struct {
		Targets []string
		Labels  map[string]string
	}
	if err := json.Unmarshal(body, &groups); err != nil || len(groups) != 3 {
		t.Fatalf("%s %v", body, err)
	}
	for i, want := range []string{"10.0.0.5|||", "10.0.0.5|tcp_connect|10.0.0.5:1935|", "10.0.0.6|http_answer|https://10.0.0.6:8443/ok|live.example"} {
		l := groups[i].Labels
		if got := strings.Join([]string{groups[i].Targets[0], l["__meta_check_module"], l["__meta_check_target"], l["__meta_check_host"]}, "|"); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}
