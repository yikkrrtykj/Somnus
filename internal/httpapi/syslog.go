package httpapi

import (
	"context"
	"net/http"
	"net/netip"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
)

// SyslogView serves the switch logs a Workspace received (V2.1, Refs #231).
type SyslogView interface {
	List(ctx context.Context, ws string, q syslog.Query) ([]syslog.Row, error)
	Status() syslog.Status
}

// Rights: a metrics read. Source addresses, and addresses or MACs inside a
// message, are identity values: without identity-value rights they are
// tokenised with the Workspace's alert key, and filtering by source or
// searching the text is refused so an address cannot be probed.
func syslogRoutes(s *Server) []Route {
	return []Route{
		{Method: "GET", Path: "/api/v2/workspaces/{ws}/syslog", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Handler: s.syslogMessages},
	}
}

func (s *Server) syslogMessages(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if s.deps.Syslog == nil {
		return apperr.New(apperr.CodeUnavailable, "switch logs are not enabled")
	}
	identity := rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws)
	q, err := syslogQuery(r, identity)
	if err != nil {
		return err
	}
	rows, err := s.deps.Syslog.List(r.Context(), rc.ws, q)
	if err != nil {
		return err
	}
	status := s.deps.Syslog.Status()
	if !identity {
		key := s.alertRedactKey(rc.ws)
		if rows, err = redactJSON(rows, key); err != nil {
			return err
		}
		if status, err = redactJSON(status, key); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"messages": rows, "status": status}})
	return nil
}

func syslogQuery(r *http.Request, identity bool) (syslog.Query, error) {
	v := r.URL.Query()
	q := syslog.Query{MaxSeverity: -1}
	if src := v.Get("source"); src != "" {
		if !identity {
			return q, apperr.New(apperr.CodeForbidden, "filtering by source needs identity-value rights")
		}
		a, err := netip.ParseAddr(src)
		if err != nil {
			return q, apperr.New(apperr.CodeBadRequest, "source must be an IP address")
		}
		q.Source = a.Unmap().String()
	}
	if text := v.Get("q"); text != "" {
		// The search runs on the stored text, before tokenising: without
		// identity rights its hits would confirm a hidden address or MAC.
		if !identity {
			return q, apperr.New(apperr.CodeForbidden, "searching the text needs identity-value rights")
		}
		if utf8.RuneCountInString(text) > 128 {
			return q, apperr.New(apperr.CodeBadRequest, "q is limited to 128 characters")
		}
		q.Text = text
	}
	if sev := v.Get("severity"); sev != "" {
		n, err := strconv.Atoi(sev)
		if err != nil || n < 0 || n > 7 {
			return q, apperr.New(apperr.CodeBadRequest, "severity must be 0..7")
		}
		q.MaxSeverity = n
	}
	// A time shows which messages came when, not what is in them.
	for name, to := range map[string]*time.Time{"start": &q.From, "end": &q.To} {
		if t := v.Get(name); t != "" {
			at, err := time.Parse(time.RFC3339, t)
			if err != nil {
				return q, apperr.New(apperr.CodeBadRequest, name+" must be an RFC 3339 time")
			}
			*to = at
		}
	}
	if before := v.Get("before"); before != "" {
		n, err := strconv.ParseInt(before, 10, 64)
		if err != nil || n <= 0 {
			return q, apperr.New(apperr.CodeBadRequest, "before must be a positive message id")
		}
		q.Before = n
	}
	if limit := v.Get("limit"); limit != "" {
		n, err := strconv.Atoi(limit)
		if err != nil || n < 1 || n > 500 {
			return q, apperr.New(apperr.CodeBadRequest, "limit must be 1..500")
		}
		q.Limit = n
	}
	return q, nil
}
