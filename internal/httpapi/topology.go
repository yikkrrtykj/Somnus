package httpapi

import (
	"net/http"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/topology"
)

// TopologyView is what the API reads from the topology runtime.
type TopologyView interface {
	Get(ws string) (*topology.Published, bool)
	Enabled(ws string) bool
}

func topologyRoutes(s *Server) []Route {
	return []Route{
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/topology/nodes/{id}", Scope: ScopeWorkspace, Action: auth.ActionSnapshotRead, Open: true, Handler: s.topologyInspect},
	}
}

func (s *Server) topologyPublished(rc *requestContext) (*topology.Published, error) {
	if s.deps.Topology == nil || !s.deps.Topology.Enabled(rc.ws) {
		return nil, apperr.New(apperr.CodeUnavailable, "topology is not enabled")
	}
	p, ok := s.deps.Topology.Get(rc.ws)
	if !ok {
		return nil, apperr.New(apperr.CodeUnavailable, "topology view not yet available")
	}
	return p, nil
}

func (s *Server) topologyInspect(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.topologyPublished(rc)
	if err != nil {
		return err
	}
	body, ok := p.Inspect(r.PathValue("id"), rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws))
	if !ok {
		return apperr.New(apperr.CodeNotFound, "topology node not found")
	}
	writeView(w, body, p.Expired(s.now()))
	return nil
}
