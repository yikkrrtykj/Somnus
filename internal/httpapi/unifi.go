package httpapi

import (
	"net/http"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

func (s *Server) unifiRoutes() []Route {
	return []Route{{Method: "POST", Path: "/api/v2/workspaces/{ws}/unifi/test", Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Timeout: unifi.ReadTimeout + 5*time.Second, Handler: s.unifiTest}}
}

// UniFiTest is the answer of one test login; Error is "" when it worked.
type UniFiTest struct {
	Error string   `json:"error"`
	APs   int      `json:"aps"`
	Sites []string `json:"sites"`
}

type unifiTestRequest struct {
	URL       string   `json:"url"`
	Username  string   `json:"username"`
	Password  string   `json:"password,omitempty"`
	Sites     []string `json:"sites,omitempty"`
	VerifyTLS bool     `json:"verify_tls,omitempty"`
}

// unifiTest logs in to the controller once with what is typed, before it is
// saved. The password is used and forgotten: it is neither stored, logged
// nor answered.
func (s *Server) unifiTest(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if s.deps.TestUniFi == nil {
		return apperr.New(apperr.CodeUnavailable, "infrastructure monitoring is not enabled")
	}
	var req unifiTestRequest
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	res, err := s.deps.TestUniFi(r.Context(), rc.ws, wsconfig.UniFi{URL: req.URL, Username: req.Username, Sites: req.Sites, VerifyTLS: req.VerifyTLS}, req.Password)
	if err != nil {
		return err
	}
	if res.Sites == nil {
		res.Sites = []string{}
	}
	writeJSON(w, http.StatusOK, envelope{Data: res})
	return nil
}
