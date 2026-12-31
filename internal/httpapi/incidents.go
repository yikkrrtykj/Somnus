package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/incident"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/seatreplay"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// The timeline of a period, and the fault and day reports. The timeline is open
// like the alert page. A report says why something failed and what was done, so
// it takes a session, whatever its role. Writing down what was done and saving are configuration writes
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
	SeatReplay(ctx context.Context, ws string, by auth.Principal, team, seat int, at time.Time) (seatreplay.Replay, error)
}

// ReportView is a report as a page shows it.
type ReportView struct {
	incident.Saved
	incident.Body
	// Notes are the revisions of what was written about a fault, the newest
	// first; nil for a saved report, which has its own.
	Notes []incident.Note `json:"notes,omitempty"`
}

// reportTime bounds a report and an evidence package: dozens of reads of the
// history, one after the other so that the screens go on meanwhile. A day of
// 64 players takes about a second, on a busy server many times that.
const reportTime = time.Minute

func incidentRoutes(s *Server) []Route {
	const ws = "/api/v2/workspaces/{ws}"
	long := func(r Route) Route {
		r.Timeout = reportTime
		return r
	}
	read := func(path string, h func(IncidentsView, http.ResponseWriter, *http.Request, *requestContext) error) Route {
		return Route{Method: "GET", Path: ws + path, Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: withService(s.incidentsView, h)}
	}
	member := func(path string, h func(IncidentsView, http.ResponseWriter, *http.Request, *requestContext) error) Route {
		return Route{Method: "GET", Path: ws + path, Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Handler: withService(s.incidentsView, h)}
	}
	write := func(method, path string, h func(IncidentsView, http.ResponseWriter, *http.Request, *requestContext) error) Route {
		return Route{Method: method, Path: ws + path, Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: withService(s.incidentsView, h)}
	}
	return []Route{
		read("/timeline", s.timeline),
		read("/seat-replay", s.seatReplay),
		{Method: "GET", Path: ws + "/timeline/package", Scope: ScopeWorkspace, Action: auth.ActionIdentityValuesRead, Timeout: reportTime, Handler: withService(s.incidentsView, s.timelinePackage)},
		long(member("/faults/{id}/report", s.faultReport)),
		long(write("PUT", "/faults/{id}/note", s.writeFaultNote)),
		long(member("/day-reports/{day}", s.dayReport)),
		member("/reports", s.savedReports),
		member("/reports/{id}", s.savedReport),
		member("/reports/{id}/word", s.wordReport),
		long(write("POST", "/reports", s.saveReport)),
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
	if err == nil {
		withoutLogins(rc, t.Entries)
	}
	return sendIdentity(s, w, rc, t, err)
}

// withoutLogins hides from a visitor who changed a configuration from where.
func withoutLogins(rc *requestContext, list []incident.Entry) {
	if rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		return
	}
	for i := range list {
		if list[i].Kind == "config_changed" {
			list[i].Text = ""
		}
	}
}

// seatReplay is what was recorded of a seat at a moment, open to everybody
// like the rest of the page; the logs are for who is signed in.
func (s *Server) seatReplay(v IncidentsView, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	q := r.URL.Query()
	team, err1 := strconv.Atoi(q.Get("team"))
	seat, err2 := strconv.Atoi(q.Get("seat"))
	at, err3 := time.Parse(time.RFC3339, q.Get("at"))
	now := s.now()
	if errors.Join(err1, err2, err3) != nil || team < 1 || seat < 1 || at.After(now.Add(time.Minute)) {
		return apperr.New(apperr.CodeBadRequest, "team and seat must be numbers and at an RFC 3339 time that has passed")
	}
	if now.Sub(at) > seatreplay.Kept {
		return apperr.Reasoned(apperr.CodeBadRequest, "seat_replay_range", "at must be within the last 7 days", nil)
	}
	out, err := v.SeatReplay(r.Context(), rc.ws, rc.principal, team, seat, at)
	if err == nil {
		withoutLogins(rc, out.Events)
	}
	return sendIdentity(s, w, rc, out, err)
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

// visible is the report as the caller may read it: who wrote it, and from
// where, is not for an account that only reads.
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
