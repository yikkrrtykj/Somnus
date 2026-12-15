package ping

import (
	"context"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// RC.4 E: a game server / ISP gateway probe has a trend even though it is
// not a Ping view target; it is attributed by job + target_ip only.
func TestProbeTrendGatewayProbe(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	f := &rangeFake{}
	f.series = append(f.series, probes(map[string]string{"job": "infra-srv-ping", "target_ip": "198.51.100.10"},
		now.Add(-15*time.Minute), now, 2*time.Second, always(1), nil, 3)...)
	// Another server's samples must never be mixed in.
	f.series = append(f.series, probes(map[string]string{"job": "infra-srv-ping", "target_ip": "198.51.100.11"},
		now.Add(-15*time.Minute), now, 2*time.Second, always(1), nil, 40)...)
	h := NewHistorian(f, nil)
	seg, err := h.ProbeTrend(context.Background(), "demo", "infra-srv-ping", "198.51.100.10", now.Add(-15*time.Minute), now, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if seg.Mode != "raw" || len(seg.Points) < 400 {
		t.Fatalf("mode %q, %d points", seg.Mode, len(seg.Points))
	}
	for _, p := range seg.Points {
		if p.RTTms != nil && *p.RTTms > 10 {
			t.Fatalf("another probe's sample leaked in: %v ms", *p.RTTms)
		}
	}
}

func TestProbeTrendRefusesIdentityTargets(t *testing.T) {
	h := NewHistorian(&rangeFake{}, nil)
	now := time.Now()
	for _, job := range []string{"player-ping", "custom-ping", "infra-core-ping", "nope"} {
		_, err := h.ProbeTrend(context.Background(), "demo", job, "10.0.0.1", now.Add(-time.Minute), now, time.Second)
		if apperr.As(err).Code != apperr.CodeBadRequest {
			t.Fatalf("%s: want bad request, got %v", job, err)
		}
	}
	if _, err := h.ProbeTrend(context.Background(), "demo", "infra-srv-ping", "10.0.0.1", now.Add(-2*time.Hour), now, time.Second); apperr.As(err).Code != apperr.CodeBadRequest {
		t.Fatalf("unbounded range accepted: %v", err)
	}
	if _, err := h.ProbeTrend(context.Background(), "demo", "infra-srv-ping", "not-an-ip", now.Add(-time.Minute), now, time.Second); err == nil {
		t.Fatal("invalid address accepted")
	}
}
