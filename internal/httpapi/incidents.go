package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// The timeline of a period, and the fault and day reports. Reading is open
// like the alert page; addresses, and who wrote what, are for who is signed
// in. Writing down what was done and saving are configuration writes
// (Admin / Operator) and audited.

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
		read("/reports/{id}/word", s.wordReport),
		write("POST", "/reports", s.saveReport),
	}
}

func (s *Server) incidentsView() (IncidentsView, error) {
	if s.deps.Incidents == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "topology is not enabled")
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

// sendReportView writes a report.
func (s *Server) sendReportView(w http.ResponseWriter, rc *requestContext, v ReportView, err error) error {
	if err == nil {
		v, err = visible(rc, v)
	}
	return sendIdentity(s, w, rc, v, err)
}

// visible is the report as the caller may read it: who wrote it is no business
// of a visitor.
func visible(rc *requestContext, v ReportView) (ReportView, error) {
	var err error
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		if v.CreatedBy != "system" {
			v.CreatedBy = ""
		}
		for i := range v.Notes {
			v.Notes[i].By = ""
		}
		v.Body, err = v.Body.Anonymous()
	}
	return v, err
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

// wordReport is a saved report as a Word file, with what the caller would read
// on the page.
func (s *Server) wordReport(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	head, b, err := v.Report(r.Context(), rc.ws, r.PathValue("id"))
	if err != nil {
		return err
	}
	view, err := visible(rc, ReportView{Saved: head, Body: b})
	if err == nil && !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		view, err = redactJSON(view, s.alertRedactKey(rc.ws))
	}
	if err != nil {
		return err
	}
	lang := r.URL.Query().Get("lang")
	text, ok := view.Text[lang]
	if !ok {
		text = view.Text[incident.Languages[0]]
	}
	saved, _ := timefmt.Parse(view.CreatedAt)
	raw, err := incident.Word(text, view.Charts, saved)
	if err != nil {
		return err
	}
	name := text.Title
	if !strings.Contains(name, view.Subject) { // it does in one 2.2.8 saved
		name += " " + view.Subject
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.wordprocessingml.document")
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.Header().Set("Content-Disposition", `attachment; filename="report.docx"; filename*=UTF-8''`+url.PathEscape(fileName(name))+".docx")
	_, _ = w.Write(raw)
	return nil
}

// fileName leaves out what a file name may not hold.
func fileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`\/:*?"<>|`, r) {
			return '-'
		}
		return r
	}, s)
	if c := []rune(s); len(c) > 80 {
		s = string(c[:80])
	}
	return strings.TrimSpace(s)
}
