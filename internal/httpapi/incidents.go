package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
)

// The timeline of a period, and the fault and day reports. Reading is open
// like the alert page; addresses, and who wrote what, are for who is signed
// in. Writing down what was done, saving and sending are configuration writes
// (Admin / Operator) and audited. A report is sent only when somebody sends it.

// IncidentsView makes timelines and reports.
type IncidentsView interface {
	Timeline(ctx context.Context, ws string, from, to time.Time) (incident.Timeline, error)
	Package(ctx context.Context, ws string, from, to time.Time) ([]byte, error)
	Fault(ctx context.Context, ws, id string) (incident.Saved, incident.Body, []incident.Note, error)
	WriteNote(ctx context.Context, ws, id string, by auth.Principal, w incident.Written) (incident.Note, error)
	Day(ctx context.Context, ws, day string) (incident.Saved, incident.Body, error)
	Save(ctx context.Context, ws string, by auth.Principal, kind, ref string) (incident.Saved, error)
	Saved(ctx context.Context, ws string) ([]incident.Saved, error)
	Report(ctx context.Context, ws, id string) (incident.Saved, incident.Body, error)
	Send(ctx context.Context, ws, by, id string) (notify.Delivery, error)
}

// ReportView is a report as a page shows it.
type ReportView struct {
	incident.Saved
	incident.Body
	// Notes are the revisions of what was written about a fault, the newest
	// first; nil for a saved report, which has its own.
	Notes []incident.Note `json:"notes,omitempty"`
}

func incidentRoutes(s *Server) []Route {
	const ws = "/api/v2/workspaces/{ws}"
	read := func(path string, h func(IncidentsView, http.ResponseWriter, *http.Request, *requestContext) error) Route {
		return Route{Method: "GET", Path: ws + path, Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: withService(s.incidentsView, h)}
	}
	write := func(method, path string, h func(IncidentsView, http.ResponseWriter, *http.Request, *requestContext) error) Route {
		return Route{Method: method, Path: ws + path, Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: withService(s.incidentsView, h)}
	}
	return []Route{
		read("/timeline", s.timeline),
		{Method: "GET", Path: ws + "/timeline/package", Scope: ScopeWorkspace, Action: auth.ActionIdentityValuesRead, Handler: withService(s.incidentsView, s.timelinePackage)},
		read("/faults/{id}/report", s.faultReport),
		write("PUT", "/faults/{id}/note", s.writeFaultNote),
		read("/day-reports/{day}", s.dayReport),
		read("/reports", s.savedReports),
		read("/reports/{id}", s.savedReport),
		write("POST", "/reports", s.saveReport),
		write("POST", "/reports/{id}/send", s.sendReport),
	}
}

func (s *Server) incidentsView() (IncidentsView, error) {
	if s.deps.Incidents == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "switch monitoring is not enabled")
	}
	return s.deps.Incidents, nil
}

func (s *Server) timeline(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	from, to, err := s.period(r)
	if err != nil {
		return err
	}
	t, err := v.Timeline(r.Context(), rc.ws, from, to)
	if err == nil && !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		for i := range t.Entries {
			if t.Entries[i].Kind == "config_changed" { // who logged in from where
				t.Entries[i].Text = ""
			}
		}
	}
	return sendIdentity(s, w, rc, t, err)
}

// maxPackage bounds the period of an evidence package.
const maxPackage = 48 * time.Hour

func (s *Server) timelinePackage(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	from, to, err := s.period(r)
	if err != nil {
		return err
	}
	if to.Sub(from) > maxPackage {
		return apperr.New(apperr.CodeBadRequest, "a package covers at most 48 hours")
	}
	raw, err := v.Package(r.Context(), rc.ws, from, to)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("Content-Disposition", `attachment; filename="evidence-`+from.UTC().Format("20060102T150405Z")+"-"+to.UTC().Format("20060102T150405Z")+`.zip"`)
	_, _ = w.Write(raw)
	return nil
}

// sendReportView writes a report; who wrote it is no business of a visitor.
func (s *Server) sendReportView(w http.ResponseWriter, rc *requestContext, v ReportView, err error) error {
	if err == nil && !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		if v.CreatedBy != "system" {
			v.CreatedBy = ""
		}
		for i := range v.Notes {
			v.Notes[i].By = ""
		}
		if v.Body, err = v.Body.Anonymous(); err != nil {
			return err
		}
	}
	return sendIdentity(s, w, rc, v, err)
}

func (s *Server) faultReport(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	head, b, notes, err := v.Fault(r.Context(), rc.ws, r.PathValue("id"))
	return s.sendReportView(w, rc, ReportView{Saved: head, Body: b, Notes: notes}, err)
}

func (s *Server) dayReport(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	head, b, err := v.Day(r.Context(), rc.ws, r.PathValue("day"))
	return s.sendReportView(w, rc, ReportView{Saved: head, Body: b}, err)
}

func (s *Server) savedReport(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	head, b, err := v.Report(r.Context(), rc.ws, r.PathValue("id"))
	return s.sendReportView(w, rc, ReportView{Saved: head, Body: b}, err)
}

func (s *Server) savedReports(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	list, err := v.Saved(r.Context(), rc.ws)
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		for i := range list {
			if list[i].CreatedBy != "system" {
				list[i].CreatedBy = ""
			}
		}
	}
	return sendIdentity(s, w, rc, map[string][]incident.Saved{"reports": list}, err)
}

func (s *Server) writeFaultNote(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req incident.Written
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	return reply(v.WriteNote(r.Context(), rc.ws, r.PathValue("id"), rc.principal, req)).send(w, http.StatusOK)
}

func (s *Server) saveReport(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Kind string `json:"kind"`
		Ref  string `json:"ref"`
	}
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	return reply(v.Save(r.Context(), rc.ws, rc.principal, req.Kind, req.Ref)).send(w, http.StatusOK)
}

func (s *Server) sendReport(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	return reply(v.Send(r.Context(), rc.ws, rc.principal.ID, r.PathValue("id"))).send(w, http.StatusOK)
}
