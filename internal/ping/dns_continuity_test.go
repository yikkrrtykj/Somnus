package ping

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

func dnsCustom(v *View, id string) CustomView {
	for _, cv := range v.Custom {
		if cv.ID == id {
			return cv
		}
	}
	return CustomView{}
}

// 重启后没有租约的域名目标立刻重新解析，不再等到存下的下次刷新时间（最长 5 分钟）。
func TestRestartReResolvesUnleasedDNSAtOnce(t *testing.T) {
	cs, c := newCustomStore(t)
	ctx := context.Background()
	dnsT, err := cs.Create(ctx, &allowGuard{}, "w1", CustomChange{Name: sp("svc"), Group: sp("Server"), Kind: sp(KindDNS), Address: sp("svc.example.com")}, openPolicy)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Validate("w1", WorkspaceFile{Custom: CustomFile{Enabled: true, Nameservers: []string{"127.0.0.1:53"}}})
	if err != nil {
		t.Fatal(err)
	}
	fp := &fakeProm{}
	res := &fixedResolver{ips: []string{"9.9.9.9"}}
	rt := NewRuntime(Options{Reader: fp, Custom: cs, NewResolver: func([]netip.AddrPort) Resolver { return res }, Now: c.now})
	rt.Apply([]Config{cfg})
	rt.Refresh(ctx, "w1")
	v, _ := rt.Get("w1")
	if dv := dnsCustom(v, dnsT.ID); dv.DNSStatus != DNSOK || dv.Generation != 1 || dv.Key == "" {
		t.Fatalf("first process: %+v", dv)
	}

	// 新进程：存下的答案仍有效，下次刷新还远，但这个进程没有核实过它。
	c.add(5 * time.Second)
	res2 := &fixedResolver{ips: []string{"9.9.9.9"}}
	rt2 := NewRuntime(Options{Reader: fp, Custom: cs, NewResolver: func([]netip.AddrPort) Resolver { return res2 }, Now: c.now})
	rt2.Apply([]Config{cfg})
	rt2.Refresh(ctx, "w1")
	if res2.n != 1 {
		t.Fatalf("restart must re-resolve at once, resolved %d times", res2.n)
	}
	second, _ := rt2.Get("w1")
	if dv := dnsCustom(second, dnsT.ID); dv.DNSStatus != DNSOK || dv.Generation != 1 || dv.Key == "" || dv.DNSError != "" {
		t.Fatalf("same answer re-verified keeps the generation and probes: %+v", dv)
	}

	// 解析失败不能借旧答案拿到租约，且 30 秒内不重复强制解析。
	c.add(5 * time.Second)
	res3 := &fixedResolver{err: DNSErrTimeout}
	rt3 := NewRuntime(Options{Reader: fp, Custom: cs, NewResolver: func([]netip.AddrPort) Resolver { return res3 }, Now: c.now})
	rt3.Apply([]Config{cfg})
	rt3.Refresh(ctx, "w1")
	v3, _ := rt3.Get("w1")
	if dv := dnsCustom(v3, dnsT.ID); dv.DNSError != "restart_pending" || dv.Key != "" {
		t.Fatalf("a failed re-check must not revive the old answer: %+v", dv)
	}
	c.add(10 * time.Second)
	rt3.Refresh(ctx, "w1")
	if res3.n != 1 {
		t.Fatalf("forced re-checks are rate limited, resolved %d times", res3.n)
	}
	c.add(25 * time.Second)
	rt3.Refresh(ctx, "w1")
	if res3.n < 2 {
		t.Fatalf("after 30s the re-check runs again, resolved %d times", res3.n)
	}
	res3.mu.Lock()
	res3.err, res3.ips = "", []string{"9.9.9.9"}
	res3.mu.Unlock()
	c.add(31 * time.Second)
	rt3.Refresh(ctx, "w1")
	v4, _ := rt3.Get("w1")
	if dv := dnsCustom(v4, dnsT.ID); dv.DNSStatus != DNSOK || dv.Key == "" {
		t.Fatalf("a later successful check grants the lease: %+v", dv)
	}
}

type rotResolver struct {
	mu  sync.Mutex
	ips []string
}

func (r *rotResolver) ResolveA(_ context.Context, _ string) Answer {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := Answer{TTL: 30}
	for _, s := range r.ips {
		a.IPs = append(a.IPs, netip.MustParseAddr(s))
	}
	return a
}

func (r *rotResolver) set(ips ...string) {
	r.mu.Lock()
	r.ips = ips
	r.mu.Unlock()
}

// holderAttr checks every address and reports held addresses.
type holderAttr struct{ held map[string][]string }

func (h *holderAttr) Resolve(_ context.Context, _ string, _ []infra.Subject, addrs []string, _, _ time.Time) (infra.Bindings, error) {
	b := infra.Bindings{Active: true, Holders: map[string][]string{}}
	for _, a := range addrs {
		b.Holders[a] = h.held[a]
	}
	return b, nil
}

// rotation sets up a DNS target whose answer moved from 9.9.9.9 (at T) to
// 8.8.8.8 (at T+50s), and returns the runtime, Prometheus, target, the two
// generations and T; the clock is left at T+65s.
func rotation(t *testing.T, opts func(*Options)) (*Runtime, *fakeProm, CustomTarget, int64, int64, time.Time, *clock) {
	t.Helper()
	cs, c := newCustomStore(t)
	ctx := context.Background()
	T := c.t
	tg, err := cs.Create(ctx, &allowGuard{}, "w1", CustomChange{Name: sp("cdn"), Group: sp("Server"), Kind: sp(KindDNS), Address: sp("cdn.example.com")}, openPolicy)
	if err != nil {
		t.Fatal(err)
	}
	fp := &fakeProm{}
	res := &rotResolver{ips: []string{"9.9.9.9"}}
	o := Options{Reader: fp, Custom: cs, NewResolver: func([]netip.AddrPort) Resolver { return res }, Now: c.now}
	if opts != nil {
		opts(&o)
	}
	cfg, err := Validate("w1", WorkspaceFile{Custom: CustomFile{Enabled: true, Publish: o.TargetDir != nil, Nameservers: []string{"127.0.0.1:53"}}})
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntime(o)
	rt.Apply([]Config{cfg})
	rt.Refresh(ctx, "w1")
	v, _ := rt.Get("w1")
	g1 := dnsCustom(v, tg.ID).Generation
	c.add(50 * time.Second)
	res.set("8.8.8.8")
	rt.Refresh(ctx, "w1")
	v, _ = rt.Get("w1")
	dv := dnsCustom(v, tg.ID)
	if dv.Generation == g1 || dv.ProbeIP != "8.8.8.8" {
		t.Fatalf("answer must rotate: %+v", dv)
	}
	c.add(15 * time.Second)
	lab := func(ip string) map[string]string {
		return map[string]string{"job": "custom-ping", "target_ip": ip, "instance": tg.ID, "custom_id": tg.ID, "workspace_id": "w1"}
	}
	cut := T.Add(50 * time.Second)
	// The old address keeps being probed until file_sd reloads: those
	// samples (down) are after its window and must not count.
	fp.series = append(fp.series, probes(lab("9.9.9.9"), T.Add(-70*time.Second), c.t, 2*time.Second,
		func(at time.Time) float64 { return map[bool]float64{true: 1, false: 0}[!at.After(cut)] }, nil, 20)...)
	fp.series = append(fp.series, probes(lab("8.8.8.8"), T.Add(53*time.Second), c.t, 2*time.Second, always(1), nil, 30)...)
	return rt, fp, tg, g1, dv.Generation, T, c
}

func customResult(t *testing.T, rt *Runtime, id string, gen int64) Result {
	t.Helper()
	v, _ := rt.Get("w1")
	r, ok := v.Target("custom:" + id + ":" + strconv.FormatInt(gen, 10))
	if !ok {
		t.Fatalf("no result for generation %d", gen)
	}
	return r
}

// CDN 换 IP 时，状态接着用上一代在它自己时间段里的取样，不从零开始。
func TestDNSRotationStitchesEarlierGeneration(t *testing.T) {
	rt, fp, tg, _, g2, _, _ := rotation(t, func(o *Options) { o.Attributor = &holderAttr{} })
	rt.Refresh(context.Background(), "w1")
	r := customResult(t, rt, tg.ID, g2)
	// Window (T+5s, T+65s]: 9.9.9.9 at T+6..50s is 23 probes, 8.8.8.8 at
	// T+53..65s is 7; the down probes of 9.9.9.9 after T+50s do not count.
	if r.Reachability != "up" || r.ValidSamples != 30 || r.Loss == nil || *r.Loss != 0 || r.QualityReason == "insufficient_coverage" || r.Address != "8.8.8.8" {
		t.Fatalf("stitched status: %+v", r)
	}
	queried := false
	for _, q := range fp.queries {
		if strings.Contains(q, `9\\.9\\.9\\.9`) {
			queried = true
		}
	}
	if !queried {
		t.Fatalf("the earlier address must be queried: %v", fp.queries)
	}
}

// 旧 IP 换走之后被别的工作区的设备持有：它那一代不拼接，只用当前代。
func TestDNSRotationSkipsAddressHeldElsewhere(t *testing.T) {
	attr := &holderAttr{}
	rt, _, tg, _, g2, _, _ := rotation(t, func(o *Options) { o.Attributor = attr })
	attr.held = map[string][]string{"9.9.9.9": {"w2"}}
	rt.Refresh(context.Background(), "w1")
	r := customResult(t, rt, tg.ID, g2)
	if r.Scope != "ok" || r.ValidSamples != 7 || r.QualityReason != "insufficient_coverage" {
		t.Fatalf("an address held elsewhere is not stitched: %+v", r)
	}
}

// 只有紧接着的、同一个地址设置下的上一代才拼接：改地址或停用再启用之后从头算。
func TestContinuityStopsAtGapsAndEndpointChanges(t *testing.T) {
	rt, _, tg, g1, g2, T, c := rotation(t, nil)
	cs := rt.o.Custom
	ctx := context.Background()
	segs, err := cs.Continuity(ctx, "w1", tg.ID, g2, c.t.Add(-time.Minute), c.t)
	if err != nil || len(segs) != 1 || segs[0].Generation != g1 || segs[0].IP != "9.9.9.9" {
		t.Fatalf("contiguous chain: %+v %v", segs, err)
	}
	if from, to := segs[0].Bounds(); !from.Equal(T) || !to.Equal(T.Add(50*time.Second)) {
		t.Fatalf("bounds: %s %s", from, to)
	}
	// Outside the window: nothing.
	if segs, _ := cs.Continuity(ctx, "w1", tg.ID, g2, T.Add(51*time.Second), c.t); len(segs) != 0 {
		t.Fatalf("ended before from: %+v", segs)
	}
	// Disable and enable at the same instant, then resolve: a new endpoint
	// window, so the old generations never continue.
	cur, _, _, _ := cs.Load(ctx, "w1")
	off, on := false, true
	t1, err := cs.Update(ctx, &allowGuard{}, "w1", tg.ID, cur[0].Revision, CustomChange{Enabled: &off}, openPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.Update(ctx, &allowGuard{}, "w1", tg.ID, t1.Revision, CustomChange{Enabled: &on}, openPolicy); err != nil {
		t.Fatal(err)
	}
	rt.Refresh(ctx, "w1")
	v, _ := rt.Get("w1")
	g3 := dnsCustom(v, tg.ID).Generation
	if g3 == 0 || g3 == g2 {
		t.Fatalf("re-enabled target must open a new generation: %+v", dnsCustom(v, tg.ID))
	}
	if segs, err := cs.Continuity(ctx, "w1", tg.ID, g3, c.t.Add(-time.Minute), c.t); err != nil || len(segs) != 0 {
		t.Fatalf("a disable ends the chain: %+v %v", segs, err)
	}
}

// 发布状态只看新地址自己的样本：只有旧 IP 的取样时，实时统计照样接续，
// 但不能说 Prometheus 已经在采新地址。
func TestDNSRotationPublicationWaitsForNewAddress(t *testing.T) {
	td, err := OpenTargetDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt, fp, tg, _, g2, T, c := rotation(t, func(o *Options) { o.Attributor = &holderAttr{}; o.TargetDir = &td })
	// Two seconds after the switch: the earlier address's last samples are
	// still fresh, and the new address has none yet.
	c.t = T.Add(52 * time.Second)
	fp.mu.Lock()
	all := fp.series
	var oldOnly []infra.Series
	for _, s := range all {
		if s.Labels["target_ip"] != "8.8.8.8" {
			oldOnly = append(oldOnly, s)
		}
	}
	fp.series = oldOnly
	fp.mu.Unlock()
	ctx := context.Background()
	rt.Refresh(ctx, "w1")
	if r := customResult(t, rt, tg.ID, g2); r.ValidSamples == 0 || r.SampleAt == nil {
		t.Fatalf("live statistics still continue from the earlier address: %+v", r)
	}
	v, _ := rt.Get("w1")
	if ps := v.PublicationStatus; ps.PrometheusConsumed == PromConsumedConfirmed || ps.NewGenerationSampled {
		t.Fatalf("old-address samples must not confirm the new publication: %+v", ps)
	}
	c.t = T.Add(65 * time.Second)
	fp.mu.Lock()
	fp.series = all
	fp.mu.Unlock()
	rt.Refresh(ctx, "w1")
	v, _ = rt.Get("w1")
	if ps := v.PublicationStatus; ps.PrometheusConsumed != PromConsumedConfirmed || !ps.NewGenerationSampled {
		t.Fatalf("samples of the new address confirm it: %+v", ps)
	}
}

// 重启后一批最多解析 32 个；被截掉的目标下一次刷新就解析，不被 30 秒限频拖住。
func TestRestartReverifyLimitOnlyChargesSelected(t *testing.T) {
	cs, c := newCustomStore(t)
	ctx := context.Background()
	n := MaxDNSInFlight*4 + 1
	for i := range n {
		if _, err := cs.Create(ctx, &allowGuard{}, "w1", CustomChange{Name: sp(fmt.Sprintf("svc%d", i)), Group: sp("Server"), Kind: sp(KindDNS), Address: sp(fmt.Sprintf("svc%d.example.com", i))}, openPolicy); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Validate("w1", WorkspaceFile{Custom: CustomFile{Enabled: true, Nameservers: []string{"127.0.0.1:53"}}})
	if err != nil {
		t.Fatal(err)
	}
	fp := &fakeProm{}
	res := &hostResolver{}
	rt := NewRuntime(Options{Reader: fp, Custom: cs, NewResolver: func([]netip.AddrPort) Resolver { return res }, Now: c.now})
	rt.Apply([]Config{cfg})
	rt.Refresh(ctx, "w1")
	c.add(time.Second)
	rt.Refresh(ctx, "w1")
	if res.n != n {
		t.Fatalf("first process resolves every target, resolved %d of %d", res.n, n)
	}

	c.add(5 * time.Second)
	res2 := &hostResolver{}
	rt2 := NewRuntime(Options{Reader: fp, Custom: cs, NewResolver: func([]netip.AddrPort) Resolver { return res2 }, Now: c.now})
	rt2.Apply([]Config{cfg})
	rt2.Refresh(ctx, "w1")
	if res2.n != MaxDNSInFlight*4 {
		t.Fatalf("one batch is capped, resolved %d", res2.n)
	}
	c.add(time.Second)
	rt2.Refresh(ctx, "w1")
	if res2.n != n {
		t.Fatalf("the target cut from the batch is re-checked on the next refresh, resolved %d of %d", res2.n, n)
	}
}

// hostResolver gives every svcN.example.com its own address 9.9.N.1.
type hostResolver struct {
	mu sync.Mutex
	n  int
}

func (h *hostResolver) ResolveA(_ context.Context, host string) Answer {
	h.mu.Lock()
	h.n++
	h.mu.Unlock()
	var i int
	fmt.Sscanf(host, "svc%d.example.com", &i)
	return Answer{TTL: 120, IPs: []netip.Addr{netip.AddrFrom4([4]byte{9, 9, byte(i), 1})}}
}
