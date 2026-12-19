package players

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// Issue #224: the games of one tournament layout differ in squad size (3
// or 4 players a team). The event sets team_size; 0 keeps the layout's
// default, any size the layout does not offer is refused.
func TestWithTeamSize(t *testing.T) {
	six, ok := LayoutByID("tournament-6")
	if !ok || six.TeamSize != 3 {
		t.Fatalf("tournament-6 default: %+v", six)
	}
	for _, c := range []struct {
		id   string
		n    int
		want int
		ok   bool
	}{
		{"tournament-6", 0, 3, true},
		{"tournament-6", 4, 4, true},
		{"tournament-6", 3, 3, true},
		{"tournament-6", 5, 3, false},
		{"tournament-64-233", 3, 3, true},
		{"tournament-64-233", 0, 4, true},
		{"match-5v5", 4, 5, false},
		{"match-5v5", 5, 5, true},
	} {
		l, _ := LayoutByID(c.id)
		got, ok := l.WithTeamSize(c.n)
		if ok != c.ok || got.TeamSize != c.want {
			t.Errorf("%s size %d: got %d ok=%v", c.id, c.n, got.TeamSize, ok)
		}
	}
	// The registry is not changed by a sized copy.
	if again, _ := LayoutByID("tournament-6"); again.TeamSize != 3 {
		t.Fatalf("registry mutated: %+v", again)
	}
}

func TestParseTeamSize(t *testing.T) {
	c, err := Parse(json.RawMessage(`{"enabled":true,"layout":"tournament-6","team_size":4}`))
	if err != nil || c.Layout.TeamSize != 4 {
		t.Fatalf("team_size 4: %+v %v", c.Layout, err)
	}
	if c, err := Parse(json.RawMessage(`{"enabled":true,"layout":"tournament-6"}`)); err != nil || c.Layout.TeamSize != 3 {
		t.Fatalf("default: %+v %v", c.Layout, err)
	}
	for _, bad := range []string{
		`{"enabled":true,"layout":"tournament-6","team_size":5}`,
		`{"enabled":true,"layout":"match-5v5","team_size":3}`,
		`{"enabled":true,"layout":"tournament-6","team_size":-1}`,
	} {
		if _, err := Parse(json.RawMessage(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

// Four players a team on the 6-team stage: seat 4 is drawn in its team,
// not reported as an extra seat; with 3 it stays an extra seat.
func TestBuildFourSeatTeams(t *testing.T) {
	raw := func(size int) json.RawMessage {
		s := `{"enabled":true,"layout":"tournament-6","static":["1-1=10.10.1.11","1-4=10.10.1.14"]`
		if size != 0 {
			s += `,"team_size":` + string(rune('0'+size))
		}
		return json.RawMessage(s + `}`)
	}
	now := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		size, seats, extra int
	}{{4, 4, 0}, {0, 3, 1}} {
		cfg, err := Parse(raw(c.size))
		if err != nil {
			t.Fatal(err)
		}
		v := Build(context.Background(), "ev", cfg, []ping.Result{res("10.10.1.11", "up", 1, 0), res("10.10.1.14", "up", 1, 0)}, fakeFDB{}, now)
		if len(v.Teams) != 6 || len(v.Teams[0].Seats) != c.seats || len(v.Extra) != c.extra {
			t.Fatalf("size %d: %d seats in team 1, %d extra", c.size, len(v.Teams[0].Seats), len(v.Extra))
		}
	}
}

// A team-size change is display-only (the seat runtime keeps its
// generation) but is not ignored: the configs differ.
func TestTeamSizeChangeIsDisplayOnly(t *testing.T) {
	a, err := Parse(json.RawMessage(`{"enabled":true,"layout":"tournament-6"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Parse(json.RawMessage(`{"enabled":true,"layout":"tournament-6","team_size":4}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfgEqual(a, b) || !displayOnly(a, b) {
		t.Fatalf("equal=%v displayOnly=%v", cfgEqual(a, b), displayOnly(a, b))
	}
	c, _ := Parse(json.RawMessage(`{"enabled":true,"layout":"tournament-6","team_size":4,"offline_grace_seconds":30}`))
	if displayOnly(b, c) && !cfgEqual(b, c) {
		t.Fatal("a grace change passed as display-only")
	}
}

// #224：只改每队人数时 Apply 保留代数和视图，下一次 Refresh 即使没有新的 Ping
// 数据也立即按新人数重画（之前 Refresh 只比较站位，人数变化要等新的 Ping 版本）。
func TestTeamSizeChangeRedrawsAtNextRefresh(t *testing.T) {
	g := newGraceRig(t, `{"enabled":true,"layout":"tournament-6","wired_cidrs":["10.10.0.0/16"]}`)
	g.on(gIP1, gMAC1, 1)
	g.ping.res[gIP1] = graceRes{1, 1, "up", []time.Time{g.now}}
	g.refresh()
	p0, _ := g.pl.Get(gWS)
	if p0.Layout.TeamSize != 3 {
		t.Fatalf("default team size: %d", p0.Layout.TeamSize)
	}
	file0 := readTargets(t, g.td, gWS)
	cfg := g.cfg
	l, ok := cfg.Layout.WithTeamSize(4)
	if !ok {
		t.Fatal("tournament-6 must offer 4 players per team")
	}
	cfg.Layout = l
	if !displayOnly(g.cfg, cfg) || cfgEqual(g.cfg, cfg) {
		t.Fatal("a team size change is not display-only")
	}
	g.pl.Apply(map[string]Config{gWS: cfg})
	g.pl.Refresh(g.ctx)
	p1, _ := g.pl.Get(gWS)
	if p1.ConfigGeneration != p0.ConfigGeneration || p1.Layout.TeamSize != 4 {
		t.Fatalf("team size not drawn at once: gen %d -> %d, size %d", p0.ConfigGeneration, p1.ConfigGeneration, p1.Layout.TeamSize)
	}
	for _, tm := range p1.Teams {
		if len(tm.Seats) != 4 {
			t.Fatalf("team %d has %d seats after the change", tm.Team, len(tm.Seats))
		}
	}
	if st, _ := g.seat(1, 1); st != StatusOnline {
		t.Fatalf("seat after a team size change: %s", st)
	}
	if readTargets(t, g.td, gWS) != file0 {
		t.Fatal("target file rewritten by a team size change")
	}
}
