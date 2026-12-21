// Package snapshot builds versioned, read-only Workspace snapshots: the
// Workspace's published settings (name, stage layout and team order,
// modules, big screen language, team names) as one consistent document per
// state revision. Live health is served by the runtimes (ping, infra,
// players, topology), never from the snapshot.
package snapshot

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// Schema is the snapshot document version (2: the never-populated health,
// coverage, infrastructure, AP and player counts were removed).
const Schema = 2

// Modules reports configured feature state.
type Modules struct {
	RemoteOB     string `json:"remote_ob"`
	BusinessVLAN string `json:"business_vlan"`
}

// Body is the content-addressed part of a snapshot.
type Body struct {
	Schema        int     `json:"schema"`
	WorkspaceID   string  `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	Modules       Modules `json:"modules"`
	StageLayout   string  `json:"stage_layout"`
	StageGroups   [][]int `json:"stage_groups"`
	// StageTeamSize is the players per team (0: the layout's default).
	StageTeamSize int `json:"stage_team_size,omitempty"`
	// BigscreenLanguage is the big screen's own language (C11).
	BigscreenLanguage string `json:"bigscreen_language,omitempty"`
	// TeamNames are the teams' display names (RC.4 F; public on the
	// Kiosk like the event name).
	TeamNames map[string]string `json:"team_names,omitempty"`
}

// Snapshot is an immutable, versioned body. Version increases only when the
// content changes. GeneratedAt is when this content version was produced,
// CheckedAt when it was last re-verified against current state (freshness
// re-evaluated), ExpiresAt when a client must treat it as stale if no newer
// check arrived. StateRevision is the Workspace state revision it reflects.
type Snapshot struct {
	Version       int    `json:"version"`
	GeneratedAt   string `json:"generated_at"`
	CheckedAt     string `json:"checked_at"`
	ExpiresAt     string `json:"expires_at"`
	StateRevision int64  `json:"state_revision"`
	Restored      bool   `json:"restored,omitempty"`
	// Freshness of the publication itself (R-05): "fresh" until ExpiresAt,
	// then "stale".
	Freshness string `json:"freshness"`
	// RefreshFailed is set while the latest refresh attempt failed (the
	// published content is the last successful one).
	RefreshFailed       bool   `json:"refresh_failed,omitempty"`
	RefreshFailingSince string `json:"refresh_failing_since,omitempty"`
	Body
	contentHash string
}

// Builder computes snapshot bodies from stored state (read-only).
type Builder struct {
	store *storage.Store
	now   func() time.Time
}

// NewBuilder returns a builder.
func NewBuilder(store *storage.Store, now func() time.Time) *Builder {
	if now == nil {
		now = time.Now
	}
	return &Builder{store: store, now: now}
}

func stamp(t time.Time) string { return timefmt.Format(t) }

// Compute builds the body from the current state without storing it.
func (b *Builder) Compute(ctx context.Context, wsID string) (Body, error) {
	body, _, err := b.compute(ctx, wsID)
	return body, err
}

// compute reads the Workspace state revision and the active configuration
// in one read transaction so the body is a consistent view of exactly that
// revision.
func (b *Builder) compute(ctx context.Context, wsID string) (Body, int64, error) {
	b.store.Note("snapshot.compute_read")
	var body Body
	var revision int64
	err := b.store.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT ifnull((SELECT revision FROM workspace_state WHERE workspace_id=?), 0)`, wsID).Scan(&revision)
		if err != nil {
			return err
		}
		var raw, name string
		var schema int
		err = tx.QueryRowContext(ctx, `SELECT c.body, c.schema_version, w.name FROM workspace_config c JOIN workspaces w
			ON w.id=c.workspace_id AND w.config_revision=c.revision WHERE w.id=?`, wsID).Scan(&raw, &schema, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return apperr.New(apperr.CodeNotFound, "workspace not found")
		}
		if err != nil {
			return err
		}
		settings, err := workspace.DecodeSettings(schema, []byte(raw))
		if err != nil {
			return apperr.Wrap(apperr.CodeIntegrity, "stored workspace configuration is invalid", err)
		}
		body = Body{Schema: Schema, WorkspaceID: wsID, WorkspaceName: name, StageLayout: settings.StageLayout, StageGroups: settings.StageGroups, StageTeamSize: settings.StageTeamSize, BigscreenLanguage: settings.BigscreenLanguage, TeamNames: settings.TeamNames,
			Modules: Modules{RemoteOB: settings.RemoteOB.Status(), BusinessVLAN: settings.BusinessVLAN.Status()}}
		if body.StageGroups == nil {
			body.StageGroups = [][]int{}
		}
		return nil
	})
	return body, revision, err
}
