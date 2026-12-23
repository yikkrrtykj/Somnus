package httpapi

import (
	"net/http"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// lifecycleRoutes are the V2.0-C C1 Workspace lifecycle and C11 preference
// endpoints.
func lifecycleRoutes(s *Server) []Route {
	return []Route{
		{Method: "POST", Path: "/api/v2/workspaces", Scope: ScopeInstance, Action: auth.ActionWorkspaceCreate, Handler: s.createWorkspace},
		{Method: "PATCH", Path: "/api/v2/workspaces/{ws}", Scope: ScopeWorkspace, Action: auth.ActionWorkspaceManage, Handler: s.patchWorkspace},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/lifecycle", Scope: ScopeWorkspace, Action: auth.ActionWorkspaceRead, Handler: s.getLifecycle},
		{Method: "POST", Path: "/api/v2/workspaces/{ws}/lifecycle/transitions", Scope: ScopeWorkspace, Action: auth.ActionWorkspaceManage, Handler: s.transitionWorkspace},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/lifecycle/eligibility", Scope: ScopeWorkspace, Action: auth.ActionWorkspaceManage, Handler: s.workspaceEligibility},
		{Method: "GET", Path: "/api/v2/me/preferences", Scope: ScopeSession, Handler: s.getPreferences},
		{Method: "PUT", Path: "/api/v2/me/preferences", Scope: ScopeSession, Handler: s.putPreferences},
		{Method: "PUT", Path: "/api/v2/me/password", Scope: ScopeSession, Handler: s.putPassword},
	}
}

type createWorkspaceRequest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Metadata    map[string]string `json:"metadata"`
}

// createWorkspace creates a disabled Workspace with the V2 defaults (Remote
// OB off). It runs only after a configuration has been applied and an
// Admin enables it.
func (s *Server) createWorkspace(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req createWorkspaceRequest
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	g := s.deps.Auth.Guard(rc.principal, auth.ActionWorkspaceCreate)
	ws, err := s.deps.Workspaces.CreateDisabled(r.Context(), g, workspace.CreateRequest{
		ID: req.ID, Name: req.Name, Description: req.Description, Metadata: req.Metadata,
	}, s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, envelope{Data: ws})
	return nil
}

func (s *Server) patchWorkspace(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req workspace.MetaUpdate
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	lc, err := s.deps.Workspaces.UpdateMeta(r.Context(), s.deps.Auth.Guard(rc.principal, auth.ActionWorkspaceManage), rc.ws, req, s.now())
	if err != nil {
		return err
	}
	// RC.4 G1: the Workspace name is the event name; the published
	// snapshot (event screen, Kiosk, stage domain) follows at once instead
	// of at the next periodic refresh.
	if req.Name != nil && s.deps.Snapshots != nil {
		s.deps.Snapshots.Notify(rc.ws)
	}
	ws, err := s.deps.Workspaces.Get(r.Context(), rc.ws)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"workspace": ws, "lifecycle": lc}})
	return nil
}

func (s *Server) getLifecycle(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	lc, err := s.deps.Workspaces.GetLifecycle(r.Context(), rc.ws)
	if err != nil {
		return err
	}
	events, err := s.deps.Workspaces.Events(r.Context(), rc.ws, 50)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"lifecycle": lc, "events": events}})
	return nil
}

func (s *Server) transitionWorkspace(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req workspace.TransitionRequest
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	return reply(s.deps.Workspaces.Transition(r.Context(), s.deps.Auth.Guard(rc.principal, auth.ActionWorkspaceManage), rc.ws, req, s.now())).send(w, http.StatusOK)
}

func (s *Server) workspaceEligibility(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(s.deps.Workspaces.Eligibility(r.Context(), rc.ws)).send(w, http.StatusOK)
}

func (s *Server) getPreferences(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(s.deps.Auth.Preferences(r.Context(), rc.principal)).send(w, http.StatusOK)
}

func (s *Server) putPassword(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	if err := s.deps.Auth.ChangePassword(r.Context(), rc.principal, req.Current, req.New, s.clientAddress(r)); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) putPreferences(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req auth.PreferencesUpdate
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	return reply(s.deps.Auth.SetPreferences(r.Context(), rc.principal, req)).send(w, http.StatusOK)
}
