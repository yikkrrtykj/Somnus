package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/v1import"
)

// V2.0-E E3: alert events, deliveries and the channel test.
//
// Rights: events and deliveries are a metrics read (target addresses in
// event detail only with identity-value rights); a test notification is a
// configuration write (Admin / Operator, CSRF + Origin) and is audited. In
// shadow mode the test is recorded as suppressed and nothing is sent.
func alertRoutes(s *Server) []Route {
	return []Route{
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/alerts", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Handler: s.alertEvents},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/notifications/deliveries", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Handler: s.notifyDeliveries},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/external-links", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Handler: s.workspaceLinks},
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/v1-incidents", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Handler: s.v1Incidents},
		{Method: "POST", Path: "/api/v2/workspaces/{ws}/notifications/test", Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: s.notifyTest},
	}
}

// AlertStatus is the instance-level notification facts shown with events.
type AlertStatus struct {
	ShadowMode bool         `json:"shadow_mode"`
	Stats      notify.Stats `json:"stats"`
}

func (s *Server) notifyService() (*notify.Service, error) {
	if s.deps.Notify == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "notifications are not enabled")
	}
	return s.deps.Notify, nil
}

func limitParam(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	return n
}

func (s *Server) alertEvents(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	svc, err := s.notifyService()
	if err != nil {
		return err
	}
	events, err := svc.Events(r.Context(), rc.ws, limitParam(r))
	if err != nil {
		return err
	}
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		for i := range events {
			if _, ok := events[i].Detail["address"]; ok {
				events[i].Detail["address"] = "redacted"
			}
		}
		// The key, subject and reason carry the target address too:
		// tokenise every address with the workspace's ping redaction key.
		if events, err = redactJSON(events, s.alertRedactKey(rc.ws)); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{
		"events": events, "status": AlertStatus{ShadowMode: svc.Shadow, Stats: svc.Stats()}}})
	return nil
}

// alertRedactKey is the key that tokenises addresses in alert events: the
// workspace's ping redaction key, so a token matches the one the ping view
// shows, or a fresh random key when ping has none.
func (s *Server) alertRedactKey(ws string) []byte {
	var key []byte
	if s.deps.Ping != nil {
		key = s.deps.Ping.RedactKey(ws)
	}
	if len(key) == 0 {
		key = make([]byte, 32)
		_, _ = rand.Read(key)
	}
	return key
}

// redactJSON tokenises every address in v's JSON form.
func redactJSON[T any](v T, key []byte) (T, error) {
	var out T
	raw, err := json.Marshal(v)
	if err != nil {
		return out, err
	}
	if raw, err = infra.Redact(raw, key); err != nil {
		return out, err
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

func (s *Server) notifyDeliveries(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	svc, err := s.notifyService()
	if err != nil {
		return err
	}
	list, err := svc.Deliveries(r.Context(), rc.ws, limitParam(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"deliveries": list, "shadow_mode": svc.Shadow}})
	return nil
}

func (s *Server) notifyTest(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	svc, err := s.notifyService()
	if err != nil {
		return err
	}
	d, err := svc.Test(r.Context(), rc.ws, rc.principal.ID, s.now())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: d})
	return nil
}

// v1Incidents lists the V1 incident history imported read-only (E6).
func (s *Server) v1Incidents(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	list, err := v1import.Incidents(r.Context(), s.deps.Store, rc.ws, limitParam(r))
	if err != nil {
		return err
	}
	// V1 free text (scope, root cause, event messages) may name addresses.
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		if list, err = redactJSON(list, s.alertRedactKey(rc.ws)); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"incidents": list}})
	return nil
}

// workspaceLinks returns the read-only external links of the applied
// configuration (E5): an enabled integration's http(s) URL without user
// info, or null. Credentials are never part of the response.
func (s *Server) workspaceLinks(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	out := map[string]*string{"grafana": nil, "unifi": nil}
	if s.deps.Config != nil {
		if agg, _, err := s.deps.Config.Active(r.Context(), rc.ws); err == nil {
			if g := agg.Integrations.Grafana; g != nil && g.Enabled {
				out["grafana"] = safeLink(g.URL)
			}
			if u := agg.Integrations.Unpoller; u.Enabled {
				out["unifi"] = safeLink(u.URL)
			}
		}
	}
	writeJSON(w, http.StatusOK, envelope{Data: out})
	return nil
}

func safeLink(raw string) *string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || len(raw) > 2048 {
		return nil
	}
	s := u.String()
	return &s
}
