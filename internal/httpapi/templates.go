package httpapi

import (
	"net/http"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// templateRoutes copy and compare Workspace configurations (Admin only).
func templateRoutes(s *Server) []Route {
	return []Route{
		{Method: "POST", Path: "/api/v2/templates", Scope: ScopeInstance, Action: auth.ActionWorkspaceCreate, Handler: s.saveTemplate},
		{Method: "POST", Path: "/api/v2/workspaces/from-template", Scope: ScopeInstance, Action: auth.ActionWorkspaceCreate, Handler: s.fromTemplate},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/config/compare", Scope: ScopeWorkspace, Action: auth.ActionWorkspaceManage, Handler: withService(s.configSvc, s.configCompare)},
	}
}

func (s *Server) configCompare(svc *wsconfig.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	with := r.URL.Query().Get("with")
	if with == "" || with == rc.ws {
		return apperr.New(apperr.CodeBadRequest, "with must name another Workspace")
	}
	return reply(svc.Compare(r.Context(), rc.ws, with)).send(w, http.StatusOK)
}

func (s *Server) saveTemplate(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return s.copyWorkspace(w, r, rc, true)
}

func (s *Server) fromTemplate(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return s.copyWorkspace(w, r, rc, false)
}

// copyWorkspace saves a Workspace's configuration as a template or creates
// a disabled Workspace from a template (V2.0-C C8; Admin only).
func (s *Server) copyWorkspace(w http.ResponseWriter, r *http.Request, rc *requestContext, asTemplate bool) error {
	svc, err := s.configSvc()
	if err != nil {
		return err
	}
	var req wsconfig.CopyRequest
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	g := s.deps.Auth.Guard(rc.principal, auth.ActionWorkspaceCreate)
	var ws workspace.Workspace
	if asTemplate {
		ws, err = svc.SaveAsTemplate(r.Context(), s.deps.Workspaces, g, req)
	} else {
		ws, err = svc.FromTemplate(r.Context(), s.deps.Workspaces, g, req)
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, envelope{Data: ws})
	return nil
}
