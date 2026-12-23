package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// The screens a kiosk credential can open without a login.
const (
	ScreenTournament = "tournament"
	ScreenInfra      = "infra"
	ScreenPing       = "ping"
)

// KioskScreens is every such screen, in display order.
var KioskScreens = []string{ScreenTournament, ScreenInfra, ScreenPing}

const (
	kioskNameMax = 64
	kioskListMax = 200
)

// kioskScreens is the requested set in display order without repeats; none
// means the tournament screen, the only one before there was a choice.
func kioskScreens(asked []string) ([]string, error) {
	if len(asked) == 0 {
		return []string{ScreenTournament}, nil
	}
	want := map[string]bool{}
	for _, s := range asked {
		want[s] = true
	}
	out := make([]string, 0, len(KioskScreens))
	for _, s := range KioskScreens {
		if want[s] {
			out = append(out, s)
			delete(want, s)
		}
	}
	if len(want) > 0 {
		return nil, apperr.New(apperr.CodeBadRequest, "screens may only name tournament, infra or ping")
	}
	return out, nil
}

// KioskRequest is what a new kiosk credential is for.
type KioskRequest struct {
	Name    string
	Screens []string
	TTL     time.Duration
}

func (r KioskRequest) check(longest time.Duration) (string, []string, error) {
	if r.TTL <= 0 || r.TTL > longest {
		return "", nil, apperr.New(apperr.CodeBadRequest, "kiosk ttl must be positive and within the configured maximum")
	}
	name := strings.TrimSpace(r.Name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > kioskNameMax || strings.ContainsFunc(name, unicode.IsControl) {
		return "", nil, apperr.New(apperr.CodeBadRequest, "name must be at most 64 characters without control characters")
	}
	screens, err := kioskScreens(r.Screens)
	return name, screens, err
}

// KioskEntry is an issued credential as listed: never its token.
type KioskEntry struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Screens   []string `json:"screens"`
	IssuedAt  string   `json:"issued_at"`
	ExpiresAt string   `json:"expires_at"`
	// LastSeenAt is the newest activity of a session made from it, null
	// while nobody opened the link.
	LastSeenAt *string `json:"last_seen_at"`
}

// ListKiosks lists the credentials of ws that still open a screen, newest
// first: revoked and expired ones are gone from the list.
func (s *Service) ListKiosks(ctx context.Context, actor Principal, ws string) ([]KioskEntry, error) {
	if !actor.Can(ActionKioskManage, ws) {
		return nil, apperr.New(apperr.CodeForbidden, "not allowed to manage kiosk credentials")
	}
	rows, err := s.store.Reader().QueryContext(ctx, `SELECT k.id, k.name, k.screens, k.issued_at, k.expires_at,
		(SELECT max(s.last_seen_at) FROM sessions s WHERE s.principal_id=k.principal_id)
		FROM kiosk_tokens k WHERE k.workspace_id=? AND k.revoked_at IS NULL AND k.expires_at>? ORDER BY k.issued_at DESC, k.rowid DESC LIMIT ?`,
		ws, stamp(s.now()), kioskListMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KioskEntry{}
	for rows.Next() {
		var e KioskEntry
		var screens string
		if err := rows.Scan(&e.ID, &e.Name, &screens, &e.IssuedAt, &e.ExpiresAt, &e.LastSeenAt); err != nil {
			return nil, err
		}
		e.Screens = strings.Split(screens, ",")
		out = append(out, e)
	}
	return out, rows.Err()
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// loadScreens reads the screens of a kiosk principal; users have none.
func loadScreens(ctx context.Context, q rowQuerier, kind, id string) ([]string, error) {
	if kind != "kiosk" {
		return nil, nil
	}
	var screens string
	err := q.QueryRowContext(ctx, `SELECT screens FROM kiosk_tokens WHERE principal_id=?`, id).Scan(&screens)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(screens, ","), nil
}

// CanScreen reports whether p is a kiosk of ws whose credential names one of
// screens. A user's rights never come from here.
func (p Principal) CanScreen(ws string, screens ...string) bool {
	if p.Kind != "kiosk" || !p.Can(ActionProjectionRead, ws) {
		return false
	}
	for _, have := range p.Screens {
		for _, s := range screens {
			if have == s {
				return true
			}
		}
	}
	return false
}
