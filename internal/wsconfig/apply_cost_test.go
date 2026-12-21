package wsconfig_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// siteSections returns a site-sized collection (switches SNMP-polled) and
// monitor (Ping targets) section; tag renames one target, as an operator's
// edit does.
func siteSections(switches, targets int, tag string) (collection, monitor json.RawMessage) {
	var cb strings.Builder
	cb.WriteString(`{"allowed_cidrs":["10.0.0.0/8"],"credentials":{"c":{"version":"2c","community_env":"SNMP_C"}},"targets":[`)
	for i := range switches {
		if i > 0 {
			cb.WriteByte(',')
		}
		fmt.Fprintf(&cb, `{"address":"10.1.%d.%d","kind":"switch","role":"access","credential":"c","capabilities":["ifmib","lag","fdb","arp"]}`, i/250, 1+i%250)
	}
	cb.WriteString(`]}`)
	var mb strings.Builder
	mb.WriteString(`{"targets":[`)
	for i := range targets {
		if i > 0 {
			mb.WriteByte(',')
		}
		name := fmt.Sprintf("dev-%04d", i)
		if i == 7 {
			name = tag + "-" + name
		}
		fmt.Fprintf(&mb, `{"job":"infra-core-ping","address":"10.2.%d.%d","name":"%s"}`, i/250, 1+i%250, name)
	}
	mb.WriteString(`],"custom":{}}`)
	return json.RawMessage(cb.String()), json.RawMessage(mb.String())
}

func siteBody(t testing.TB, tag string) json.RawMessage {
	coll, mon := siteSections(250, 1000, tag)
	return body(t, func(m map[string]any) {
		m["collection"] = coll
		m["monitor"] = mon
		m["basics"] = map[string]any{"event_name": "event " + tag}
	})
}

// Apply of a site-sized configuration onto a site-sized active revision
// (the write transaction the whole server waits on).
func BenchmarkApplySiteConfig(b *testing.B) {
	ctx := context.Background()
	f := newFx(b)
	f.exec.Drivers["collection"] = f.drv
	// A site-sized active revision to apply onto.
	d, pf := f.draftAndPreflight(b, siteBody(b, "base"))
	if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "bench-base-0"}); err != nil {
		b.Fatal(err)
	}
	rev := 2
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		f.exec.RunDue(ctx)
		f.exec.RunDue(ctx)
		d, pf := f.draftAndPreflight(b, siteBody(b, fmt.Sprintf("r%d", rev)))
		req := wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: rev, RequestKey: fmt.Sprintf("bench-req-%d", rev)}
		b.StartTimer()
		if _, _, err := f.svc.Apply(ctx, f.g(), "ev", req); err != nil {
			b.Fatal(err)
		}
		rev++
	}
}

// The alert evaluation reads the active configuration every tick.
func BenchmarkActiveSealedSiteConfig(b *testing.B) {
	ctx := context.Background()
	f := newFx(b)
	f.exec.Drivers["collection"] = f.drv
	d, pf := f.draftAndPreflight(b, siteBody(b, "base"))
	if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "bench-base-0"}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := f.svc.ActiveSealed(ctx, "ev"); err != nil {
			b.Fatal(err)
		}
	}
}

// Apply diffs the draft against the active revision it read once: the
// recorded sections, change count and modules are those of the diff
// computed independently from the stored revision and the stored draft,
// and the new revision is the draft.
func TestApplyRecordsTheDiffOfTheActiveRevision(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	f.exec.Drivers["collection"] = f.drv
	d, pf := f.draftAndPreflight(t, siteBody(t, "base"))
	if _, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 1, RequestKey: "eq-base-01"}); err != nil {
		t.Fatal(err)
	}
	f.exec.RunDue(ctx)
	f.exec.RunDue(ctx)
	d, pf = f.draftAndPreflight(t, siteBody(t, "next"))
	prev, _, err := f.svc.ActiveSealed(ctx, "ev")
	if err != nil {
		t.Fatal(err)
	}
	_, cand, err := f.loadDraftSealed(t, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := wsconfig.Compute(prev, cand)
	if err != nil {
		t.Fatal(err)
	}
	op, _, err := f.svc.Apply(ctx, f.g(), "ev", wsconfig.ApplyRequest{DraftID: d.ID, PreflightID: pf.ID, ExpectedRevision: 2, RequestKey: "eq-next-01"})
	if err != nil {
		t.Fatal(err)
	}
	mods := map[string]bool{}
	for _, s := range want.Sections {
		for _, m := range wsconfig.ModuleOf[s] {
			mods[m] = true
		}
	}
	if len(op.Modules) != len(mods) {
		t.Fatalf("modules %v, want %v", op.Modules, mods)
	}
	for _, m := range op.Modules {
		if !mods[m] {
			t.Fatalf("modules %v, want %v", op.Modules, mods)
		}
	}
	var detail string
	if err := f.st.Reader().QueryRow(`SELECT detail FROM audit_log WHERE action='workspace.config.apply' ORDER BY seq DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sections []string `json:"sections"`
		Changes  int      `json:"changes"`
		From     int      `json:"from_revision"`
		To       int      `json:"to_revision"`
	}
	if err := json.Unmarshal([]byte(detail), &got); err != nil {
		t.Fatal(err)
	}
	if got.Changes != want.Total || strings.Join(got.Sections, ",") != strings.Join(want.Sections, ",") || got.From != 2 || got.To != 3 {
		t.Fatalf("audit %s, want sections %v changes %d", detail, want.Sections, want.Total)
	}
	now, rev, err := f.svc.ActiveSealed(ctx, "ev")
	if err != nil || rev.Revision != 3 {
		t.Fatalf("active %+v %v", rev, err)
	}
	gotDigest, _ := wsconfig.Digest(now)
	wantDigest, _ := wsconfig.Digest(cand)
	if gotDigest != wantDigest {
		t.Fatal("the new revision is not the draft")
	}
}
