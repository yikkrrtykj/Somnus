package storage

import (
	"context"
	"fmt"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// Helpers only the tests use.

// Checkpoint runs a WAL checkpoint in mode PASSIVE, FULL, RESTART or TRUNCATE.
func (s *Store) Checkpoint(ctx context.Context, mode string) (CheckpointResult, error) {
	switch mode {
	case "PASSIVE", "FULL", "RESTART", "TRUNCATE":
	default:
		return CheckpointResult{}, fmt.Errorf("invalid checkpoint mode %q", mode)
	}
	if s.writer == nil {
		return CheckpointResult{}, apperr.New(apperr.CodeSchemaTooNew, "checkpoint disabled on a read-only database")
	}
	var busy, log, done int
	err := s.writer.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &log, &done)
	if err != nil {
		return CheckpointResult{}, classify("checkpoint", err)
	}
	return CheckpointResult{Busy: busy != 0, LogFrames: log, Checkpointed: done}, nil
}

// CheckpointResult reports PRAGMA wal_checkpoint output.
type CheckpointResult struct {
	Busy         bool
	LogFrames    int
	Checkpointed int
}
