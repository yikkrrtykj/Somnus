package ping

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

func policyFixture(rng *rand.Rand, n int) (Config, []Target, []CustomTarget, map[string]DNSState, infra.Bindings) {
	addr := func() string { return fmt.Sprintf("10.20.%d.%d", rng.IntN(3), 1+rng.IntN(40)) }
	var cfg Config
	cfg.WorkspaceID = "alpha"
	cfg.Custom.Enabled = true
	cfg.Custom.AllowedCIDRs = []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")}
	cfg.Custom.ReservedCIDRs = []netip.Prefix{netip.MustParsePrefix("10.20.2.0/28")}
	var targets []Target
	for i := 0; i < n/4; i++ {
		targets = append(targets, Target{Address: addr(), Job: "core"})
	}
	states := map[string]DNSState{}
	var customs []CustomTarget
	for i := 0; i < n; i++ {
		c := CustomTarget{ID: fmt.Sprintf("c%d", i), Kind: KindIPv4, Address: addr(), Enabled: rng.IntN(5) != 0}
		if rng.IntN(4) == 0 {
			c.Kind, c.Address = KindDNS, fmt.Sprintf("h%d.example", i)
			states[c.ID] = DNSState{IP: addr()}
		}
		customs = append(customs, c)
	}
	b := infra.Bindings{Holders: map[string][]string{}}
	for i := 0; i < n/4; i++ {
		ws := []string{"alpha"}
		if rng.IntN(2) == 0 {
			ws = append(ws, "beta")
		}
		b.Holders[addr()] = ws
	}
	return cfg, targets, customs, states, b
}

// customPolicySet must answer exactly what buildCustomPolicy(...).Check
// answers, for every custom target and every address, duplicates included.
func TestCustomPolicySetMatchesBuildCustomPolicy(t *testing.T) {
	r := &Runtime{}
	for seed := uint64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewPCG(seed, 7))
		cfg, targets, customs, states, b := policyFixture(rng, 30)
		for _, hasAttr := range []bool{false, true} {
			ps := newCustomPolicySet(cfg.WorkspaceID, cfg, targets, customs, states, b, hasAttr)
			for _, c := range customs {
				want := r.buildCustomPolicy(cfg.WorkspaceID, cfg, targets, customs, states, nil, b, hasAttr, c.ID)
				for x := 0; x < 3; x++ {
					for y := 0; y <= 41; y++ {
						a := netip.AddrFrom4([4]byte{10, 20, byte(x), byte(y)})
						wantCode, _ := want.Check(a)
						if got := ps.check(a, c, states); got != wantCode {
							t.Fatalf("seed %d attr %v self %s %s: got %s want %s", seed, hasAttr, c.ID, a, got, wantCode)
						}
					}
				}
			}
		}
	}
}

func BenchmarkCustomTargets(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 2))
	cfg, targets, customs, states, bind := policyFixture(rng, 400)
	r := &Runtime{}
	st := &wsPing{leases: map[string]int64{}, endpointSeen: map[string]time.Time{}}
	now := time.Now()
	b.ReportAllocs()
	for b.Loop() {
		r.customTargets(st, cfg, customs, states, targets, nil, bind, true, now)
	}
}
