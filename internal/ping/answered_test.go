package ping

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
)

// Whatever is pinged without being typed is remembered once it answered:
// else its next outage would read "never answered" instead of down.
func TestAutomaticTargetsAreRemembered(t *testing.T) {
	jobs := map[string]string{GroupFirewallVIP: "infra-fw-ping", GroupFirewallUnit: "infra-fw-unit-ping", GroupISP: "infra-isp-ping", GroupWAN: WANJob, GroupAP: infra.APPingJob, GroupServer: infra.GatewayJob("peer")}
	a := infra.NewAnswered("")
	r := &Runtime{o: Options{Answered: a}}
	auto := map[string][]infra.GatewayTarget{}
	var results []Result
	for group, job := range jobs {
		auto["ws"] = append(auto["ws"], infra.GatewayTarget{Job: job, Address: "192.0.2.1"}, infra.GatewayTarget{Job: job, Address: "192.0.2.2"})
		results = append(results, Result{Target: Target{Job: job, Address: "192.0.2.1", Group: group, Origin: OriginConfigured}, Answered: true},
			Result{Target: Target{Job: job, Address: "192.0.2.2", Group: group, Origin: OriginConfigured}})
	}
	a.SetAuto(auto)
	r.markAnswered("ws", results)
	for group, job := range jobs {
		if a.Silent("ws", job, "192.0.2.1") {
			t.Errorf("%s: an answer is forgotten", group)
		}
		if !a.Silent("ws", job, "192.0.2.2") {
			t.Errorf("%s: a target that never answered counts as answered", group)
		}
	}
}
