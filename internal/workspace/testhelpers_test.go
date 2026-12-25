package workspace

import (
	"context"
	"database/sql"
	"errors"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// Helpers only the tests use.

// Settings returns the active configuration and its revision.
func (s *Service) Settings(ctx context.Context, id string) (Settings, int, error) {
	var body string
	var revision, schema int
	err := s.store.Reader().QueryRowContext(ctx, `SELECT c.body, c.revision, c.schema_version FROM workspace_config c JOIN workspaces w
		ON w.id=c.workspace_id AND w.config_revision=c.revision WHERE w.id=?`, id).Scan(&body, &revision, &schema)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{}, 0, apperr.New(apperr.CodeNotFound, "workspace not found")
	}
	if err != nil {
		return Settings{}, 0, err
	}
	settings, err := DecodeSettings(schema, []byte(body))
	if err != nil {
		return Settings{}, 0, apperr.Wrap(apperr.CodeIntegrity, "stored workspace configuration is invalid", err)
	}
	return settings, revision, nil
}

// purgeKeeps are the tables a deleted Workspace stays in, and why. Its ID is
// never used again, so none of it reaches another event.
var purgeKeeps = map[string]string{
	"workspace_lifecycle":        "the ID stays taken",
	"workspace_lifecycle_events": "who deleted it, and when",
	"workspace_state":            "revision counter",
	"audit_log":                  "append-only",
	"identity_decisions":         "append-only, with the reviews they decided",
	"workspace_archives":         "archives are files an Admin made by hand",
}
