package ping

import (
	"context"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// gatewayProbeJobs are the configured infrastructure gateway probes whose
// history the event screen reads directly (ISP gateways and game servers).
// They are not Ping view targets, so the target-resolving Read never finds
// them (RC.4 E).
var gatewayProbeJobs = map[string]bool{"infra-isp-ping": true, "infra-srv-ping": true}

// ProbeTrend reads the ICMP history of one configured infrastructure
// gateway probe of ws over [from, to]: job + target_ip of the current
// infrastructure configuration, and only series ws's own probes wrote
// (workspace_id), so the same address probed by another Workspace never
// contributes (RC.4 R03). The caller bounds from to the probe's proven
// start. Player and custom targets are refused: they keep their identity
// windows.
func (h *Historian) ProbeTrend(ctx context.Context, ws, job, addr string, from, to time.Time, interval time.Duration) (HistorySegment, error) {
	h.Init()
	if ws == "" {
		return HistorySegment{}, apperr.New(apperr.CodeBadRequest, "workspace required")
	}
	if !gatewayProbeJobs[job] {
		return HistorySegment{}, apperr.New(apperr.CodeBadRequest, "not a gateway probe")
	}
	if !to.After(from) || to.Sub(from) > MaxRawSpan {
		return HistorySegment{}, apperr.New(apperr.CodeBadRequest, "invalid probe trend range")
	}
	select {
	case h.sem <- struct{}{}:
	default:
		h.rejected.Add(1)
		return HistorySegment{}, apperr.New(apperr.CodeRateLimited, "too many history reads")
	}
	defer func() { <-h.sem }()
	ctx, cancel := context.WithTimeout(ctx, h.Timeout)
	defer cancel()
	t := Target{Key: job + "|" + addr, Job: job, Address: addr, Scope: "ok", scopeWS: ws}
	return h.segment(ctx, t, Window{Address: addr, From: from, To: to}, interval)
}
