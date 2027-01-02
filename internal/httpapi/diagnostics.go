package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/yikkrrtykj/somnus/internal/apperr"
	"github.com/yikkrrtykj/somnus/internal/auth"
	"github.com/yikkrrtykj/somnus/internal/dhcp"
	"github.com/yikkrrtykj/somnus/internal/infra"
	"github.com/yikkrrtykj/somnus/internal/iperf"
	"github.com/yikkrrtykj/somnus/internal/routetrace"
)

// 2.0-D F01 operator diagnostics (DHCP, iPerf3, the route to a target).
//
// Rights: the pool view is a metrics read; only a caller that also holds
// diagnostics.run may have it refresh from the device (at most once per
// 30 s), anyone else gets the cache; a forced refresh, the lease table (addresses and
// MAC), the login test, every iPerf action and the routes need diagnostics.run
// (Admin / Operator). Device-touching actions are POST (CSRF + Origin).
func diagnosticsRoutes(s *Server) []Route {
	// A read goes on when the page is left, and its answer must still go out.
	var device time.Duration
	if s.deps.DHCP != nil {
		device = s.deps.DHCP.TotalTimeout() + 5*time.Second
	}
	return []Route{
		{Method: "GET", Path: "/api/workspaces/{ws}/diagnostics/dhcp", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Timeout: device, Handler: s.dhcpView},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/dhcp/refresh", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Timeout: device, Handler: s.dhcpRefresh},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/dhcp/leases", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Timeout: device, Handler: withService(s.dhcpService, s.dhcpLeases)},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/dhcp/test", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Timeout: device, Handler: withService(s.dhcpService, s.dhcpTest)},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/dhcp/ssh-hostkey/probe", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Timeout: device, Handler: withService(s.dhcpService, s.dhcpProbeHostKey)},
		{Method: "GET", Path: "/api/workspaces/{ws}/diagnostics/iperf", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Handler: s.iperfView},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/iperf", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Handler: s.iperfStart},
		{Method: "GET", Path: "/api/workspaces/{ws}/diagnostics/iperf/{id}", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Handler: s.iperfTask},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/iperf/{id}/stop", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Handler: s.iperfStop},
		{Method: "GET", Path: "/api/workspaces/{ws}/diagnostics/route", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Handler: withService(s.routeService, s.routeView)},
		{Method: "POST", Path: "/api/workspaces/{ws}/diagnostics/route", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Timeout: 2 * routetrace.Longest, Handler: withService(s.routeService, s.routeTrace)},
		{Method: "PUT", Path: "/api/workspaces/{ws}/diagnostics/route/normal", Scope: ScopeWorkspace, Action: auth.ActionDiagnosticsRun, Handler: withService(s.routeService, s.routeNormal)},
		{Method: "GET", Path: "/api/workspaces/{ws}/infra/wan/history", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: s.wanHistory},
	}
}

func dhcpError(err error) error {
	var e *dhcp.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case dhcp.ErrBusy:
		return apperr.Reasoned(apperr.CodeConflict, e.Code, "dhcp read in progress", nil)
	case dhcp.ErrRateLimited:
		return apperr.Reasoned(apperr.CodeRateLimited, e.Code, "dhcp device session rate limit active", e.Params)
	case dhcp.ErrScopeChanged:
		return apperr.Reasoned(apperr.CodeConflict, e.Code, "dhcp scope changed during read", nil)
	case dhcp.ErrWorkspaceInactive:
		return apperr.Reasoned(apperr.CodeConflict, e.Code, "workspace is not active", nil)
	case "dhcp_address_invalid", "dhcp_port_invalid":
		return apperr.Reasoned(apperr.CodeBadRequest, e.Code, "invalid dhcp probe target", nil)
	case dhcp.ErrNotConfigured:
		return apperr.Reasoned(apperr.CodeUnavailable, e.Code, "dhcp source not configured", nil)
	}
	// Device failures are reported with their stable code and safe structured
	// params only (no device text, no secrets).
	return apperr.Reasoned(apperr.CodeUnavailable, e.Code, "dhcp source failed", e.Params)
}

func (s *Server) dhcpService() (*dhcp.Service, error) {
	if s.deps.DHCP == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "dhcp diagnostics are not enabled")
	}
	return s.deps.DHCP, nil
}

func (s *Server) dhcpRead(w http.ResponseWriter, r *http.Request, rc *requestContext, force bool) error {
	svc, err := s.dhcpService()
	if err != nil {
		return err
	}
	var v dhcp.View
	if force || rc.principal.Can(auth.ActionDiagnosticsRun, rc.ws) {
		v, err = svc.Dashboard(r.Context(), rc.ws, force)
	} else {
		// Metrics readers see the cached pool view; reading the device
		// (an SSH/HTTP login) needs diagnostics.run like refresh does.
		v, err = svc.CachedDashboard(r.Context(), rc.ws)
	}
	action := ""
	if force {
		action = "diagnostics.dhcp.refresh"
	}
	return s.finishDHCP(w, r, rc, action, v, err, func(d map[string]any) {
		d["state"], d["cached"], d["rate_limited"] = v.State, v.Cached, v.RateLimited
		if v.Error != "" {
			d["code"] = v.Error
		}
	})
}

func (s *Server) dhcpView(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return s.dhcpRead(w, r, rc, false)
}

func (s *Server) dhcpRefresh(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return s.dhcpRead(w, r, rc, true)
}

func (s *Server) dhcpLeases(svc *dhcp.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	l, err := svc.Leases(r.Context(), rc.ws)
	return s.finishDHCP(w, r, rc, "diagnostics.dhcp.leases", l, err, func(d map[string]any) {
		d["bindings"], d["arp"], d["cached"], d["rate_limited"] = len(l.Bindings), len(l.ARP), l.Cached, l.RateLimited
	})
}

func (s *Server) dhcpTest(svc *dhcp.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	res, err := svc.Test(r.Context(), rc.ws)
	return s.finishDHCP(w, r, rc, "diagnostics.dhcp.test", res, err, nil)
}

func (s *Server) dhcpProbeHostKey(svc *dhcp.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req *dhcp.HostKeyProbeRequest
	if r.Body != nil && r.ContentLength != 0 {
		var body dhcp.HostKeyProbeRequest
		if err := decodeJSON(r, w, &body); err != nil {
			return err
		}
		req = &body
	}
	res, err := svc.ProbeHostKey(r.Context(), rc.ws, req)
	return s.finishDHCP(w, r, rc, "diagnostics.dhcp.ssh_hostkey_probe", res, err, func(d map[string]any) {
		d["status"], d["key_type"], d["fingerprint_sha256"] = res.Status, res.KeyType, res.FingerprintSHA256
	})
}

// finishDHCP audits action (unless empty) with the outcome of err, the
// error code and, on success, the details detail adds; then it writes data
// or the error.
func (s *Server) finishDHCP(w http.ResponseWriter, r *http.Request, rc *requestContext, action string, data any, err error, detail func(map[string]any)) error {
	if action != "" {
		result, d := "success", map[string]any{"code": dhcp.CodeOf(err)}
		if err != nil {
			result = "failure"
		} else if detail != nil {
			detail(d)
		}
		s.auditDiag(r.Context(), rc, action, result, d)
	}
	if err != nil {
		return dhcpError(err)
	}
	writeJSON(w, http.StatusOK, envelope{Data: data})
	return nil
}

func (s *Server) auditDiag(ctx context.Context, rc *requestContext, action, result string, detail map[string]any) {
	if err := s.deps.Auth.Audit(context.WithoutCancel(ctx), rc.principal.ID, rc.ws, action, "workspace:"+rc.ws, result, detail); err != nil {
		s.deps.Logger.Warn("diagnostics audit failed", "request_id", rc.id, "error", err.Error())
	}
}

func iperfError(err error) error {
	code := iperf.CodeOf(err)
	switch code {
	case "":
		return err
	case iperf.ErrBusy:
		return apperr.Reasoned(apperr.CodeConflict, code, "an iperf3 test is already running", nil)
	case iperf.ErrNotFound:
		return apperr.Reasoned(apperr.CodeNotFound, code, "iperf3 task not found", nil)
	case iperf.ErrUnavailable:
		return apperr.Reasoned(apperr.CodeUnavailable, code, "iperf3 is not available", nil)
	case iperf.ErrTargetInternal:
		return apperr.Reasoned(apperr.CodeForbidden, code, "target not allowed", nil)
	}
	return apperr.Reasoned(apperr.CodeBadRequest, code, "invalid iperf3 request", nil)
}

func (s *Server) iperfReady(ctx context.Context, rc *requestContext) (*iperf.Runner, iperf.Settings, error) {
	if s.deps.IPerf == nil || s.deps.IPerfSettings == nil {
		return nil, iperf.Settings{}, apperr.Reasoned(apperr.CodeUnavailable, iperf.ErrUnavailable, "iperf3 is not available on this instance", nil)
	}
	set, err := s.deps.IPerfSettings(ctx, rc.ws)
	if err != nil {
		return nil, iperf.Settings{}, err
	}
	return s.deps.IPerf, set, nil
}

// iperfStatus is the page view: settings (servers), the Workspace's active
// or latest task, history and whether another Workspace holds the runner.
type iperfStatus struct {
	Enabled       bool           `json:"enabled"`
	AllowCustom   bool           `json:"allow_custom"`
	AllowInternal bool           `json:"allow_internal"`
	Servers       []iperf.Server `json:"servers"` // of the Workspace itself
	Public        []iperf.Region `json:"public"`
	Busy          bool           `json:"busy"`
	BusyElsewhere bool           `json:"busy_elsewhere"`
	Current       *iperf.Task    `json:"current"`
	History       []iperf.Task   `json:"history"`
	Limits        map[string]int `json:"limits"`
}

func (s *Server) iperfView(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	run, set, err := s.iperfReady(r.Context(), rc)
	if err != nil {
		return err
	}
	st := iperfStatus{Enabled: true, AllowCustom: true, AllowInternal: set.Internal(), Servers: set.Own(), Public: iperf.PublicRegions(),
		History: run.History(rc.ws), Limits: map[string]int{"max_ports": iperf.MaxPorts, "min_duration": iperf.MinDuration,
			"max_duration": iperf.MaxDuration, "min_parallel": iperf.MinParallel, "max_parallel": iperf.MaxParallel,
			"max_seconds": int(run.Total.Seconds())}}
	busy, own := run.Busy(rc.ws)
	st.Busy, st.BusyElsewhere = busy, busy && !own
	if t, ok := run.Status(rc.ws, ""); ok {
		st.Current = &t
	}
	writeJSON(w, http.StatusOK, envelope{Data: st})
	return nil
}

func (s *Server) iperfStart(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	run, set, err := s.iperfReady(r.Context(), rc)
	if err != nil {
		return err
	}
	var req iperf.Request
	if err := decodeJSONLimit(r, w, &req, 4<<10); err != nil {
		return err
	}
	t, err := run.Start(r.Context(), rc.ws, rc.principal.ID, set, req)
	if err != nil {
		s.auditDiag(r.Context(), rc, "diagnostics.iperf.start", "failure", map[string]any{"code": iperf.CodeOf(err)})
		return iperfError(err)
	}
	writeJSON(w, http.StatusAccepted, envelope{Data: t})
	return nil
}

func (s *Server) iperfTask(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	run, _, err := s.iperfReady(r.Context(), rc)
	if err != nil {
		return err
	}
	t, ok := run.Status(rc.ws, r.PathValue("id"))
	if !ok {
		return iperfError(&iperf.Error{Code: iperf.ErrNotFound})
	}
	writeJSON(w, http.StatusOK, envelope{Data: t})
	return nil
}

func (s *Server) iperfStop(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	run, _, err := s.iperfReady(r.Context(), rc)
	if err != nil {
		return err
	}
	t, err := run.Stop(r.Context(), rc.ws, rc.principal.ID, r.PathValue("id"))
	if err != nil {
		return iperfError(err)
	}
	writeJSON(w, http.StatusOK, envelope{Data: t})
	return nil
}

func (s *Server) routeService() (*routetrace.Service, error) {
	if s.deps.Routes == nil {
		return nil, apperr.Reasoned(apperr.CodeUnavailable, routetrace.ErrProbe, "no probe on this instance", nil)
	}
	return s.deps.Routes, nil
}

func routeError(err error) error {
	var e *routetrace.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case routetrace.ErrBusy:
		return apperr.Reasoned(apperr.CodeConflict, e.Code, "another trace is running", nil)
	case routetrace.ErrTooSoon:
		return apperr.Reasoned(apperr.CodeRateLimited, e.Code, "traced a moment ago", map[string]any{"retry_after_seconds": e.Seconds})
	case routetrace.ErrTargetUnknown, routetrace.ErrRunUnknown:
		return apperr.Reasoned(apperr.CodeNotFound, e.Code, "no such target or run", nil)
	}
	out := apperr.Reasoned(apperr.CodeUnavailable, e.Code, "somnus-probe does not answer", nil)
	out.Cause = e.Cause
	return out
}

// routeStatus is the page view: what can be traced, and with ?target=<key>
// what is known of that one.
type routeStatus struct {
	Targets []routetrace.Target `json:"targets"`
	// Lines is how many Internet lines there are: with several the players
	// may leave by another than this server.
	Lines  int              `json:"lines"`
	Busy   bool             `json:"busy"`
	Target *routetrace.View `json:"target"`
}

func (s *Server) routeView(svc *routetrace.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	lines, err := svc.Lines(r.Context(), rc.ws)
	if err != nil {
		return err
	}
	st := routeStatus{Targets: svc.Targets(rc.ws), Lines: len(lines), Busy: svc.Busy()}
	key := r.URL.Query().Get("target")
	if t, ok := svc.Find(rc.ws, key); ok {
		v := svc.View(r.Context(), rc.ws, t)
		st.Target = &v
	}
	writeJSON(w, http.StatusOK, envelope{Data: st})
	return nil
}

func (s *Server) routeTrace(svc *routetrace.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Target string `json:"target"`
	}
	if err := decodeJSONLimit(r, w, &req, 4<<10); err != nil {
		return err
	}
	run, err := svc.Trace(r.Context(), rc.ws, req.Target)
	if err != nil {
		err = routeError(err)
		s.auditDiag(r.Context(), rc, "diagnostics.route.trace", "failure", map[string]any{"target": req.Target, "code": apperr.As(err).Reason})
		return err
	}
	s.auditDiag(r.Context(), rc, "diagnostics.route.trace", "success", map[string]any{"target": req.Target, "address": run.Address, "hops": len(run.Hops)})
	writeJSON(w, http.StatusOK, envelope{Data: run})
	return nil
}

// routeNormal marks a run as the normal way to a target; "" leaves that to
// the server again.
func (s *Server) routeNormal(svc *routetrace.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Target string `json:"target"`
		Run    string `json:"run"`
	}
	if err := decodeJSONLimit(r, w, &req, 4<<10); err != nil {
		return err
	}
	if err := svc.SetNormal(rc.ws, req.Target, req.Run); err != nil {
		return routeError(err)
	}
	s.auditDiag(r.Context(), rc, "diagnostics.route.normal", "success", map[string]any{"target": req.Target, "run": req.Run})
	t, _ := svc.Find(rc.ws, req.Target)
	writeJSON(w, http.StatusOK, envelope{Data: svc.View(r.Context(), rc.ws, t)})
	return nil
}

// wanHistory serves the RX/TX history of up to four WAN lines (line=<id>
// repeated; range=5m..24h or start/end RFC 3339, at most 7 d). Line keys
// and the body are redacted for readers without identity values.
func (s *Server) wanHistory(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if s.deps.WANHistory == nil {
		return apperr.New(apperr.CodeUnavailable, "wan history is not enabled")
	}
	q := r.URL.Query()
	req, err := infra.ParseWANHistory(q["line"], q.Get("range"), q.Get("start"), q.Get("end"), s.now())
	if err != nil {
		return err
	}
	return reply(s.deps.WANHistory(r.Context(), rc.ws, req, rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws))).send(w, http.StatusOK)
}
