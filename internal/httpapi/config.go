package httpapi

import (
	"net/http"
	"strconv"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// configRoutes are the V2.0-C C2-C4 configuration transaction endpoints.
// Every route needs workspace.config.write (Operator / Admin): the
// configuration names addresses and integration endpoints, and secrets are
// always redacted. Writes are accepted while the Workspace is active or
// disabled (a disabled Workspace is configured before it is enabled);
// archived, template and deleted Workspaces are read-only.
func configRoutes(s *Server) []Route {
	w := auth.ActionConfigWrite
	p := "/api/v2/workspaces/{ws}/config"
	return []Route{
		{Method: "GET", Path: p, Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configActive)},
		{Method: "GET", Path: p + "/revisions", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configRevisions)},
		{Method: "GET", Path: p + "/revisions/{rev}", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configRevision)},
		{Method: "POST", Path: p + "/revisions/{rev}/restore", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configRestore)},
		{Method: "GET", Path: p + "/drafts", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configDrafts)},
		{Method: "POST", Path: p + "/drafts", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configSaveDraft)},
		{Method: "GET", Path: p + "/drafts/{id}", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configDraft)},
		{Method: "PUT", Path: p + "/drafts/{id}", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configSaveDraft)},
		{Method: "DELETE", Path: p + "/drafts/{id}", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configDeleteDraft)},
		{Method: "GET", Path: p + "/drafts/{id}/diff", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configDiff)},
		{Method: "POST", Path: p + "/drafts/{id}/preflight", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configPreflight)},
		{Method: "POST", Path: p + "/apply", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configApply)},
		{Method: "POST", Path: p + "/display", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configDisplay)},
		{Method: "GET", Path: p + "/operations", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configOperations)},
		{Method: "GET", Path: p + "/operations/{id}", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configOperation)},
		{Method: "POST", Path: p + "/operations/{id}/recheck", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configRecheck)},
		{Method: "GET", Path: p + "/runtime", Scope: ScopeWorkspace, Action: w, Handler: withService(s.configSvc, s.configRuntime)},
	}
}

func (s *Server) configSvc() (*wsconfig.Service, error) {
	if s.deps.Config == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "configuration service not configured")
	}
	return s.deps.Config, nil
}

func (s *Server) configGuard(rc *requestContext) auth.TxGuard {
	return s.deps.Auth.Guard(rc.principal, auth.ActionConfigWrite).WithStates(workspace.StateActive, workspace.StateDisabled)
}

func (s *Server) configActive(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	a, rev, err := svc.Active(r.Context(), rc.ws)
	if err != nil {
		return err
	}
	runtime, err := svc.RuntimeRevisions(r.Context(), rc.ws)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"revision": rev, "config": a, "runtime": runtime,
		"modules": map[string]any{"remote_ob": a.RemoteOB.Status(), "business_vlan": a.BusinessVLAN.Status()}}})
	return nil
}

func (s *Server) configRevisions(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	limit, err := intQuery(r, "limit", 50, 1, 200)
	if err != nil {
		return err
	}
	return reply(svc.Revisions(r.Context(), rc.ws, limit)).send(w, http.StatusOK)
}

func revParam(r *http.Request) (int, error) {
	n, err := strconv.Atoi(r.PathValue("rev"))
	if err != nil || n < 1 {
		return 0, apperr.New(apperr.CodeBadRequest, "revision must be a positive integer")
	}
	return n, nil
}

func (s *Server) configRevision(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	n, err := revParam(r)
	if err != nil {
		return err
	}
	a, rev, err := svc.RevisionBody(r.Context(), rc.ws, n)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"revision": rev, "config": a}})
	return nil
}

func (s *Server) configRestore(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	n, err := revParam(r)
	if err != nil {
		return err
	}
	return reply(svc.RestoreDraft(r.Context(), s.configGuard(rc), rc.ws, n)).send(w, http.StatusCreated)
}

func (s *Server) configDrafts(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(svc.Drafts(r.Context(), rc.ws, s.configGuard(rc).Actor())).send(w, http.StatusOK)
}

func (s *Server) configDraft(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(svc.GetDraft(r.Context(), rc.ws, r.PathValue("id"), s.configGuard(rc).Actor())).send(w, http.StatusOK)
}

func (s *Server) configSaveDraft(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req wsconfig.SaveDraftRequest
	if err := decodeJSONLimit(r, w, &req, wsconfig.MaxBytes+(64<<10)); err != nil {
		return err
	}
	status := http.StatusCreated
	if id := r.PathValue("id"); id != "" {
		req.ID, status = id, http.StatusOK
	} else if req.ID != "" {
		return apperr.New(apperr.CodeBadRequest, "a new draft has no id")
	}
	d, err := svc.SaveDraft(r.Context(), s.configGuard(rc), rc.ws, req)
	if err != nil {
		return err
	}
	writeJSON(w, status, envelope{Data: d})
	return nil
}

func (s *Server) configDeleteDraft(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if err := svc.DeleteDraft(r.Context(), s.configGuard(rc), rc.ws, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) configDiff(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(svc.DraftDiff(r.Context(), rc.ws, r.PathValue("id"), s.configGuard(rc).Actor())).send(w, http.StatusOK)
}

func (s *Server) configPreflight(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(svc.RunPreflight(r.Context(), s.configGuard(rc), rc.ws, r.PathValue("id"))).send(w, http.StatusOK)
}

func (s *Server) configApply(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req wsconfig.ApplyRequest
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	op, repeated, err := svc.Apply(r.Context(), s.configGuard(rc), rc.ws, req)
	if err != nil {
		return err
	}
	// 202: the commit is durable; runtime load and verification follow.
	// A repeated request returns the recorded operation.
	writeJSON(w, http.StatusAccepted, envelope{Data: map[string]any{"operation": op, "repeated": repeated}})
	return nil
}

func (s *Server) configOperations(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	limit, err := intQuery(r, "limit", 20, 1, 100)
	if err != nil {
		return err
	}
	return reply(svc.Operations(r.Context(), rc.ws, limit)).send(w, http.StatusOK)
}

func (s *Server) configOperation(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(svc.GetOperation(r.Context(), rc.ws, r.PathValue("id"))).send(w, http.StatusOK)
}

func (s *Server) configRecheck(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(svc.Recheck(r.Context(), s.configGuard(rc), rc.ws, r.PathValue("id"))).send(w, http.StatusAccepted)
}

func (s *Server) configRuntime(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	rr, err := svc.RuntimeRevisions(r.Context(), rc.ws)
	if err != nil {
		return err
	}
	ops, err := svc.Operations(r.Context(), rc.ws, 1)
	if err != nil {
		return err
	}
	var last any
	if len(ops) > 0 {
		last = ops[0]
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"modules": rr, "last_operation": last}})
	return nil
}

// configDisplay applies a display-only change (RC.4 H: team names, the
// screens' team order, the screen language) through the full transaction,
// composed on the server; anything else is refused.
func (s *Server) configDisplay(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req wsconfig.DisplayChange
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	res, err := svc.ApplyDisplay(r.Context(), s.configGuard(rc), rc.ws, req)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if res.Operation != nil && !res.Repeated {
		status = http.StatusAccepted
	}
	writeJSON(w, status, envelope{Data: res})
	return nil
}
