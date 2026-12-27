package incident

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Store keeps what people wrote about faults and the reports that were saved.
type Store struct{ DB *storage.Store }

const (
	maxNote     = 2000 // characters of one field
	maxNoteRevs = 50   // of one fault
	keepReports = 400  // of one Workspace, the newest
)

// Written is what a person fills in.
type Written struct {
	Cause  string `json:"cause"`
	Action string `json:"action"`
	Remark string `json:"remark"`
}

func (w *Written) clean() error {
	for _, f := range []*string{&w.Cause, &w.Action, &w.Remark} {
		*f = strings.TrimSpace(*f)
		if utf8.RuneCountInString(*f) > maxNote {
			return apperr.Reasoned(apperr.CodeBadRequest, "note_too_long", "at most 2000 characters", nil)
		}
	}
	return nil
}

// Write adds a revision of the note of fault id; the earlier ones stay.
func (s Store) Write(ctx context.Context, ws, id, by string, w Written, now time.Time) (Note, error) {
	if err := w.clean(); err != nil {
		return Note{}, err
	}
	n := Note{Cause: w.Cause, Action: w.Action, Remark: w.Remark, By: by, At: timefmt.Format(now)}
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(rev), 0) + 1 FROM incident_notes WHERE workspace_id=? AND event_id=?`, ws, id).Scan(&n.Rev); err != nil {
			return err
		}
		if n.Rev > maxNoteRevs {
			return apperr.Reasoned(apperr.CodeConflict, "note_revisions", "the note was changed too many times", nil)
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO incident_notes (workspace_id, event_id, rev, cause, action, remark, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			ws, id, n.Rev, n.Cause, n.Action, n.Remark, by, n.At)
		return err
	})
	return n, err
}

// Notes are the revisions of the notes of a fault, by any of its alerts, the
// newest first.
func (s Store) Notes(ctx context.Context, ws string, alerts []string) ([]Note, error) {
	ids, err := json.Marshal(alerts)
	if err != nil {
		return nil, err
	}
	out := []Note{}
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT cause, action, remark, created_by, created_at, rev FROM incident_notes
			WHERE workspace_id=? AND event_id IN (SELECT value FROM json_each(?)) ORDER BY created_at DESC, rev DESC`, ws, string(ids))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n Note
			if err := rows.Scan(&n.Cause, &n.Action, &n.Remark, &n.By, &n.At, &n.Rev); err != nil {
				return err
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	return out, err
}

// WithAction are the alerts whose newest note says what was done.
func (s Store) WithAction(ctx context.Context, ws string) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT event_id FROM incident_notes n WHERE workspace_id=? AND action <> ''
			AND rev=(SELECT max(rev) FROM incident_notes m WHERE m.workspace_id=n.workspace_id AND m.event_id=n.event_id)`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out[id] = true
		}
		return rows.Err()
	})
	return out, err
}

// Kinds of saved reports.
const (
	KindFault = "fault"
	KindDaily = "daily"
)

// Saved is a report as it was when it was saved. Ref is the fault or the day.
type Saved struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	Rev       int    `json:"rev"`
	Subject   string `json:"subject"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
}

// Body is a report with its charts and its words in every language.
type Body struct {
	Report json.RawMessage `json:"report"`
	Charts []Chart         `json:"charts,omitempty"`
	Text   map[string]Text `json:"text"`
}

// written is a report that puts itself into words and charts.
type written interface {
	Text(lang string, loc *time.Location) Text
	Charts(loc *time.Location) []Chart
}

// NewBody is report with its charts and its words, by the clock of loc.
func NewBody(report written, loc *time.Location) (Body, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return Body{}, err
	}
	b := Body{Report: raw, Charts: report.Charts(loc), Text: map[string]Text{}}
	for _, l := range Languages {
		b.Text[l] = report.Text(l, loc)
	}
	return b, nil
}

// Save keeps a report. With once, one that is there already stays the only one.
func (s Store) Save(ctx context.Context, ws, by string, r Saved, b Body, once bool, now time.Time) (Saved, error) {
	raw, err := json.Marshal(b)
	if err != nil {
		return Saved{}, err
	}
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return Saved{}, err
	}
	r.ID, r.CreatedBy, r.CreatedAt = "rp-"+hex.EncodeToString(id), by, timefmt.Format(now)
	if c := []rune(r.Subject); len(c) > 512 {
		r.Subject = string(c[:512])
	}
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(rev), 0) + 1 FROM reports WHERE workspace_id=? AND kind=? AND ref=?`, ws, r.Kind, r.Ref).Scan(&r.Rev); err != nil {
			return err
		}
		if once && r.Rev > 1 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO reports (workspace_id, id, kind, ref, rev, subject, body, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ws, r.ID, r.Kind, r.Ref, r.Rev, r.Subject, string(raw), by, r.CreatedAt); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM reports WHERE workspace_id=? AND rowid NOT IN (SELECT rowid FROM reports WHERE workspace_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?)`, ws, ws, keepReports)
		return err
	})
	return r, err
}

// Has reports whether a report of ref was saved.
func (s Store) Has(ctx context.Context, ws, kind, ref string) (bool, error) {
	var n int
	err := s.DB.Reader().QueryRowContext(ctx, `SELECT count(*) FROM reports WHERE workspace_id=? AND kind=? AND ref=?`, ws, kind, ref).Scan(&n)
	return n > 0, err
}

// List are the saved reports, the newest first.
func (s Store) List(ctx context.Context, ws string) ([]Saved, error) {
	out := []Saved{}
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, kind, ref, rev, subject, created_by, created_at FROM reports WHERE workspace_id=? ORDER BY created_at DESC, rowid DESC`, ws)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Saved
			if err := rows.Scan(&r.ID, &r.Kind, &r.Ref, &r.Rev, &r.Subject, &r.CreatedBy, &r.CreatedAt); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// Get is one saved report.
func (s Store) Get(ctx context.Context, ws, id string) (Saved, Body, error) {
	var r Saved
	var raw string
	var b Body
	err := s.DB.Reader().QueryRowContext(ctx, `SELECT id, kind, ref, rev, subject, created_by, created_at, body FROM reports WHERE workspace_id=? AND id=?`, ws, id).
		Scan(&r.ID, &r.Kind, &r.Ref, &r.Rev, &r.Subject, &r.CreatedBy, &r.CreatedAt, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return r, b, apperr.New(apperr.CodeNotFound, "report not found")
	}
	if err != nil {
		return r, b, err
	}
	return r, b, json.Unmarshal([]byte(raw), &b)
}

// Anonymous is the report without the name of who wrote about the fault.
func (b Body) Anonymous() (Body, error) {
	var r struct {
		Note *Note `json:"note"`
	}
	if err := json.Unmarshal(b.Report, &r); err != nil || r.Note == nil || r.Note.By == "" {
		return b, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b.Report, &all); err != nil {
		return b, err
	}
	who := r.Note.By
	r.Note.By = ""
	raw, err := json.Marshal(r.Note)
	if err != nil {
		return b, err
	}
	all["note"] = raw
	if b.Report, err = json.Marshal(all); err != nil {
		return b, err
	}
	without := strings.NewReplacer("（"+who+" ", "（", "("+who+" ", "(").Replace
	text := map[string]Text{}
	for lang, t := range b.Text {
		t = t.mapped(without) // as 2.2.8 wrote it
		if t.Info != nil {
			for _, row := range t.Info.Rows {
				for i, cell := range row {
					if i%2 == 1 && cell == who && slices.Contains(writtenBy, row[i-1]) {
						row[i] = ""
					}
				}
			}
		}
		text[lang] = t
	}
	b.Text = text
	return b, nil
}
