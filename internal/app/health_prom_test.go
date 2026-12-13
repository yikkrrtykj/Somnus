package app

import (
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

// TestPrometheusComponentState (UX-04): an unreachable Prometheus is its
// own component state (down), a partial failure degraded; health never
// reads "all normal" while every query fails.
func TestPrometheusComponentState(t *testing.T) {
	ok := map[string]infra.SourceStatus{"wan": {State: "ok"}, "gateway": {State: "ok"}, "ha": {State: "unconfigured"}}
	down := map[string]infra.SourceStatus{"wan": {State: "error", Error: "unavailable"}, "gateway": {State: "partial", Error: "unavailable"}, "ha": {State: "unconfigured"}}
	part := map[string]infra.SourceStatus{"wan": {State: "ok"}, "gateway": {State: "partial", Error: "timeout"}}
	for _, c := range []struct {
		name   string
		p      promEvidence
		state  string
		reason string
	}{
		{"nothing reads Prometheus", promEvidence{}, "disabled", ""},
		{"not yet published", promEvidence{pingOn: true, infraOn: true}, "unknown", "not_yet_published"},
		{"all ok", promEvidence{pingOn: true, pingPublished: true, pingJobs: map[string]bool{"player-ping": true, "infra-isp-ping": true}, pingErrs: map[string]string{}, infraOn: true, infraPublished: true, infraSources: ok}, "ok", ""},
		{"all failed", promEvidence{pingOn: true, pingPublished: true, pingJobs: map[string]bool{"player-ping": true, "infra-isp-ping": true}, pingErrs: map[string]string{"player-ping": "unavailable", "infra-isp-ping": "unavailable"}, infraOn: true, infraPublished: true, infraSources: down},
			"down", "query_failed:ping:infra-isp-ping,ping:player-ping,infra:gateway,infra:wan"},
		{"ping only, failed", promEvidence{pingOn: true, pingPublished: true, pingJobs: map[string]bool{"player-ping": true}, pingErrs: map[string]string{"player-ping": "timeout"}}, "down", "query_failed:ping:player-ping"},
		{"some failed", promEvidence{pingOn: true, pingPublished: true, pingJobs: map[string]bool{"player-ping": true, "infra-isp-ping": true}, pingErrs: map[string]string{}, infraOn: true, infraPublished: true, infraSources: part}, "degraded", "query_failed:infra:gateway"},
		{"one of two ping jobs failed", promEvidence{pingOn: true, pingPublished: true, pingJobs: map[string]bool{"player-ping": true, "infra-isp-ping": true}, pingErrs: map[string]string{"player-ping": "timeout"}}, "degraded", "query_failed:ping:player-ping"},
		{"store errors are not Prometheus", promEvidence{pingOn: true, pingPublished: true, pingJobs: map[string]bool{"player-ping": true, "infra-isp-ping": true}, pingErrs: map[string]string{"custom-ping": "store_unavailable", "attribution": "unavailable"}}, "ok", ""},
		{"nothing asked", promEvidence{pingOn: true, pingPublished: true, pingErrs: map[string]string{}}, "unknown", "no_queries"},
	} {
		got := c.p.state()
		if got.State != c.state || got.Reason != c.reason {
			t.Errorf("%s: %+v, want %s %q", c.name, got, c.state, c.reason)
		}
	}
	long := promEvidence{pingOn: true, pingPublished: true, pingErrs: map[string]string{}}
	for i := 0; i < 50; i++ {
		long.pingErrs[strings.Repeat("j", 10)+string(rune('a'+i%26))+string(rune('a'+i/26))] = "unavailable"
	}
	if r := long.state().Reason; len(r) > len("query_failed:")+200 {
		t.Fatalf("reason unbounded: %d bytes", len(r))
	}
}
