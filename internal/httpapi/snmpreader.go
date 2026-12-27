package httpapi

import (
	"context"
	"net/http"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
)

// SNMPReaderView is the choice between the two programs that read the
// devices for Prometheus.
type SNMPReaderView interface {
	Status(ctx context.Context) any
	Compare(ctx context.Context, on bool) error
	Use(ctx context.Context, reader string, force bool) error
}

func snmpReaderRoutes(s *Server) []Route {
	const path = "/api/v2/system/snmp-reader"
	return []Route{
		{Method: "GET", Path: path, Scope: ScopeInstance, Action: auth.ActionSNMPReaderManage, Handler: s.snmpReader(nil)},
		{Method: "POST", Path: path + "/comparison", Scope: ScopeInstance, Action: auth.ActionSNMPReaderManage, Handler: s.snmpReader(s.compareSNMPReaders)},
		{Method: "PUT", Path: path, Scope: ScopeInstance, Action: auth.ActionSNMPReaderManage, Handler: s.snmpReader(s.useSNMPReader)},
	}
}

// snmpReader answers with the state after change (nil: just reads).
func (s *Server) snmpReader(change func(http.ResponseWriter, *http.Request, *requestContext) error) func(http.ResponseWriter, *http.Request, *requestContext) error {
	return func(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
		if s.deps.SNMPReader == nil {
			return apperr.Reasoned(apperr.CodeNotFound, "snmp_reader_disabled", "this instance has one SNMP reader", nil)
		}
		if change != nil {
			if err := change(w, r, rc); err != nil {
				return err
			}
		}
		writeJSON(w, http.StatusOK, envelope{Data: s.deps.SNMPReader.Status(r.Context())})
		return nil
	}
}

func (s *Server) compareSNMPReaders(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Running bool `json:"running"`
	}
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	err := s.deps.SNMPReader.Compare(r.Context(), req.Running)
	s.auditReader(r.Context(), rc, "instance.snmp_reader.compare", err, map[string]any{"running": req.Running})
	return err
}

func (s *Server) useSNMPReader(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Reader string `json:"reader"`
		// Force changes over although the two have not agreed.
		Force bool `json:"force"`
	}
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	// Half a change is none: a browser that goes away does not stop it.
	err := s.deps.SNMPReader.Use(context.WithoutCancel(r.Context()), req.Reader, req.Force)
	s.auditReader(r.Context(), rc, "instance.snmp_reader.use", err, map[string]any{"reader": req.Reader, "force": req.Force})
	return err
}

func (s *Server) auditReader(ctx context.Context, rc *requestContext, action string, err error, detail map[string]any) {
	result := "success"
	if err != nil {
		result = "failure"
	}
	if aerr := s.deps.Auth.Audit(context.WithoutCancel(ctx), rc.principal.ID, "", action, "instance:snmp-reader", result, detail); aerr != nil {
		s.deps.Logger.Warn("audit failed", "request_id", rc.id, "error", aerr.Error())
	}
}
