package inventory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// Paging bounds (F-07): every list is keyset-paginated on a unique, stable
// key; no list endpoint can return an unbounded result.
const (
	DefaultPageSize = 100
	MaxPageSize     = 500
)

// Page requests items strictly after After (the key of the last item of the
// previous page, "" for the first page).
type Page struct {
	After string
	Limit int
}

func (p Page) limit() (int, error) {
	switch {
	case p.Limit == 0:
		return DefaultPageSize, nil
	case p.Limit < 1 || p.Limit > MaxPageSize:
		return 0, apperr.New(apperr.CodeBadRequest, "limit must be between 1 and 500")
	}
	return p.Limit, nil
}

// Window is a validity interval; To is nil while still valid.
type Window struct {
	From string  `json:"valid_from"`
	To   *string `json:"valid_to"`
}

// EvidenceView is one identity evidence row. Value is the raw evidence; the
// API projection removes it for callers without inventory.identity_values.
type EvidenceView struct {
	Kind       string  `json:"kind"`
	Scope      string  `json:"scope,omitempty"`
	Value      *string `json:"value,omitempty"`
	Confidence string  `json:"confidence"`
	Source     string  `json:"source"`
	Window
}

// AddressView is one management address window.
type AddressView struct {
	Address string `json:"address"`
	Source  string `json:"source"`
	Window
}

// DeviceView is a device with its history.
type DeviceView struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Role          string         `json:"role"`
	IdentityState string         `json:"identity_state"`
	Lifecycle     string         `json:"lifecycle"`
	DisplayName   string         `json:"display_name"`
	CreatedAt     string         `json:"created_at"`
	UpdatedAt     string         `json:"updated_at"`
	LastSeenAt    *string        `json:"last_seen_at"`
	Addresses     []AddressView  `json:"management_addresses"`
	Evidence      []EvidenceView `json:"evidence"`
	// Live is the latest accepted observation (device detail only). It is
	// the current observed state, separate from stable identity and stable
	// ports; for a provisional device under weak continuity it is not proof
	// of physical continuity.
	Live *LiveView `json:"live_observation,omitempty"`
}

// LiveView is the latest accepted observation of a device.
type LiveView struct {
	ObservationSeq     int64             `json:"observation_seq"`
	ObservedAt         string            `json:"observed_at"`
	ReceivedAt         string            `json:"received_at"`
	Source             string            `json:"source"`
	BootEpoch          string            `json:"boot_epoch"`
	Continuity         string            `json:"continuity"`
	CompleteInterfaces bool              `json:"complete_interfaces"`
	Interfaces         []json.RawMessage `json:"interfaces"`
	// B1-R03: ObservedAt is the latest fully persisted observation;
	// LastSuccessAt the latest successful collection (full or low-write
	// refresh); ContentChangedAt when the content last changed;
	// IdentityConfirmedAt the latest observation confirming stable identity
	// (empty for a device never confirmed); RefreshCount the refreshes since
	// ObservedAt. Quality is the base observation's intake quality.
	LastSuccessAt       string `json:"last_success_at"`
	ContentChangedAt    string `json:"content_changed_at"`
	IdentityConfirmedAt string `json:"identity_confirmed_at,omitempty"`
	RefreshCount        int64  `json:"refresh_count"`
	Quality             string `json:"quality"`
}

// ReviewView is a pending-confirmation record. The stored observation (with
// raw evidence) is not part of the view.
type ReviewView struct {
	ID           string   `json:"id"`
	Subject      string   `json:"subject"`
	ConflictType string   `json:"conflict_type"`
	Reason       string   `json:"reason"`
	Candidates   []string `json:"candidates"`
	State        string   `json:"state"`
	// Decidable is false for a record a person cannot answer (evidence the
	// device itself has to report again); it is kept, not asked about.
	Decidable   bool    `json:"decidable"`
	Resolution  *string `json:"resolution"`
	Occurrences int     `json:"occurrences"`
	Revision    int64   `json:"revision"`
	FirstSeen   string  `json:"first_seen"`
	LastSeen    string  `json:"last_seen"`
	CreatedAt   string  `json:"created_at"`
}

func (r *Repository) read(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return r.store.Read(ctx, fn)
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func idArgs(ws string, ids []string) []any {
	args := make([]any, 0, len(ids)+1)
	args = append(args, ws)
	for _, id := range ids {
		args = append(args, id)
	}
	return args
}

// next returns the continuation key: present only when the page was full.
func next(n, limit int, last string) string {
	if n == limit {
		return last
	}
	return ""
}

const deviceColumns = `id, kind, role, identity_state, lifecycle, display_name, created_at, updated_at, last_seen_at`

func scanDevice(scan func(...any) error) (DeviceView, error) {
	var d DeviceView
	err := scan(&d.ID, &d.Kind, &d.Role, &d.IdentityState, &d.Lifecycle, &d.DisplayName, &d.CreatedAt, &d.UpdatedAt, &d.LastSeenAt)
	return d, err
}

// readPage reads one page with fn and returns it with its continuation
// key: the last item's key, present only when the page was full.
func readPage[T any](ctx context.Context, r *Repository, page Page, key func(T) string, fn func(tx *sql.Tx, limit int) ([]T, error)) ([]T, string, error) {
	limit, err := page.limit()
	if err != nil {
		return nil, "", err
	}
	var out []T
	if err := r.read(ctx, func(tx *sql.Tx) (err error) { out, err = fn(tx, limit); return err }); err != nil {
		return nil, "", err
	}
	if out == nil {
		out = []T{}
	}
	last := ""
	if len(out) > 0 {
		last = key(out[len(out)-1])
	}
	return out, next(len(out), limit, last), nil
}

// eachRow runs query and calls fn with the Scan of every row; the rows are
// closed before it returns, so the transaction can run the next query.
func eachRow(ctx context.Context, tx *sql.Tx, query string, args []any, fn func(scan func(...any) error) error) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

// DevicesPage lists devices of ws ordered by id, with history fetched in two
// batched queries for the whole page.
func (r *Repository) DevicesPage(ctx context.Context, ws string, page Page) ([]DeviceView, string, error) {
	return readPage(ctx, r, page, func(d DeviceView) string { return d.ID }, func(tx *sql.Tx, limit int) ([]DeviceView, error) {
		var out []DeviceView
		err := eachRow(ctx, tx, `SELECT `+deviceColumns+` FROM devices WHERE workspace_id=? AND id > ? ORDER BY id LIMIT ?`, []any{ws, page.After, limit}, func(scan func(...any) error) error {
			d, err := scanDevice(scan)
			out = append(out, d)
			return err
		})
		if err != nil {
			return nil, err
		}
		return out, fillDevices(ctx, tx, ws, out)
	})
}

// Device returns one device or NotFound (also for other workspaces' ids).
func (r *Repository) Device(ctx context.Context, ws, id string) (DeviceView, error) {
	var d DeviceView
	err := r.read(ctx, func(tx *sql.Tx) error {
		var err error
		d, err = scanDevice(tx.QueryRowContext(ctx, `SELECT `+deviceColumns+` FROM devices WHERE workspace_id=? AND id=?`, ws, id).Scan)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.CodeNotFound, "device not found")
		}
		if err != nil {
			return err
		}
		list := []DeviceView{d}
		if err := fillDevices(ctx, tx, ws, list); err != nil {
			return err
		}
		d = list[0]
		var live LiveView
		var complete int
		var itfs string
		var confirmed sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT lv.observation_seq, lv.observed_at, lv.received_at, lv.source, lv.boot_epoch, lv.continuity,
			lv.complete_interfaces, lv.interfaces, ifnull(lv.last_success_at, lv.observed_at), ifnull(lv.content_changed_at, lv.observed_at),
			lv.identity_confirmed_at, lv.refresh_count, ifnull(o.quality, 'unspecified')
			FROM device_live_view lv LEFT JOIN device_observations o ON o.workspace_id=lv.workspace_id AND o.seq=lv.observation_seq
			WHERE lv.workspace_id=? AND lv.device_id=?`, ws, id).Scan(&live.ObservationSeq, &live.ObservedAt,
			&live.ReceivedAt, &live.Source, &live.BootEpoch, &live.Continuity, &complete, &itfs, &live.LastSuccessAt, &live.ContentChangedAt,
			&confirmed, &live.RefreshCount, &live.Quality)
		live.IdentityConfirmedAt = confirmed.String
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		live.CompleteInterfaces = complete == 1
		if err := json.Unmarshal([]byte(itfs), &live.Interfaces); err != nil {
			return err
		}
		if live.Interfaces == nil {
			live.Interfaces = []json.RawMessage{}
		}
		d.Live = &live
		return nil
	})
	return d, err
}

func fillDevices(ctx context.Context, tx *sql.Tx, ws string, devices []DeviceView) error {
	if len(devices) == 0 {
		return nil
	}
	index := map[string]int{}
	ids := make([]string, len(devices))
	for i := range devices {
		devices[i].Addresses, devices[i].Evidence = []AddressView{}, []EvidenceView{}
		index[devices[i].ID] = i
		ids[i] = devices[i].ID
	}
	err := eachRow(ctx, tx, `SELECT device_id, address, source, valid_from, valid_to FROM management_addresses
		WHERE workspace_id=? AND device_id IN (`+placeholders(len(ids))+`) ORDER BY device_id, valid_from, address`, idArgs(ws, ids), func(scan func(...any) error) error {
		var device string
		var a AddressView
		if err := scan(&device, &a.Address, &a.Source, &a.From, &a.To); err != nil {
			return err
		}
		devices[index[device]].Addresses = append(devices[index[device]].Addresses, a)
		return nil
	})
	if err != nil {
		return err
	}
	return eachRow(ctx, tx, `SELECT device_id, kind, scope, value, confidence, source, valid_from, valid_to FROM device_evidence
		WHERE workspace_id=? AND device_id IN (`+placeholders(len(ids))+`) ORDER BY device_id, valid_from, kind, scope`, idArgs(ws, ids), func(scan func(...any) error) error {
		var device, value string
		var e EvidenceView
		if err := scan(&device, &e.Kind, &e.Scope, &value, &e.Confidence, &e.Source, &e.From, &e.To); err != nil {
			return err
		}
		e.Value = &value
		devices[index[device]].Evidence = append(devices[index[device]].Evidence, e)
		return nil
	})
}

// ReviewsPage lists reviews ordered by id, optionally only one state (see
// ValidReviewState). Earlier
// versions also recorded neighbours of switches that are not collected
// (subject link); those are nothing to review and are not listed.
func (r *Repository) ReviewsPage(ctx context.Context, ws, state string, page Page) ([]ReviewView, string, error) {
	return readPage(ctx, r, page, func(v ReviewView) string { return v.ID }, func(tx *sql.Tx, limit int) ([]ReviewView, error) {
		if !ValidReviewState(state) {
			return nil, apperr.New(apperr.CodeBadRequest, "state must be pending, decidable or resolved")
		}
		query := `SELECT id, subject, conflict_type, reason, candidates, state, resolution, occurrences, revision, ifnull(first_seen, created_at),
			ifnull(last_seen, created_at), created_at FROM identity_reviews WHERE workspace_id=? AND id > ? AND subject<>'link'`
		args := []any{ws, page.After}
		switch state {
		case "":
		case "decidable":
			// Filtered here and not by the reader: the records nobody can
			// answer stay pending for good and would fill the first pages.
			kinds, err := decidableKinds(ctx, tx, ws)
			if err != nil || len(kinds) == 0 {
				return nil, err
			}
			query += ` AND state='pending' AND (subject, conflict_type) IN (VALUES (?, ?)` + strings.Repeat(`, (?, ?)`, len(kinds)/2-1) + `)`
			args = append(args, kinds...)
		default:
			query += ` AND state=?`
			args = append(args, state)
		}
		var out []ReviewView
		err := eachRow(ctx, tx, query+` ORDER BY id LIMIT ?`, append(args, limit), func(scan func(...any) error) error {
			var v ReviewView
			var candidates string
			if err := scan(&v.ID, &v.Subject, &v.ConflictType, &v.Reason, &candidates, &v.State, &v.Resolution, &v.Occurrences, &v.Revision,
				&v.FirstSeen, &v.LastSeen, &v.CreatedAt); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(candidates), &v.Candidates); err != nil {
				return err
			}
			v.Decidable = v.State == "pending" && decidable(v.Subject, v.ConflictType)
			out = append(out, v)
			return nil
		})
		return out, err
	})
}
