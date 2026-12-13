package players

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

// A failed "is the Workspace active" read is unknown, not inactive: the
// published player targets stay and the failure is observable. Only a
// successful read that says inactive revokes them.
func TestActiveWorkspaceErrorKeepsTargets(t *testing.T) {
	td, err := OpenTargetDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var mode atomic.Int32 // 0 active, 1 read error, 2 inactive
	active := func(context.Context, string) (bool, error) {
		switch mode.Load() {
		case 1:
			return false, errors.New("database is locked")
		case 2:
			return false, nil
		}
		return true, nil
	}
	pl := &Runtime{Ping: noPing{}, TargetDir: &td, ActiveWorkspace: active}
	_, c := parsePlayers(t, "ws-p", `{"enabled":true,"layout":"match-5v5","static":["1-1=10.10.1.11"]}`)
	ctx := context.Background()
	pl.Apply(map[string]Config{"ws-p": c})
	pl.Refresh(ctx)
	if !strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("target not published")
	}

	mode.Store(1)
	pl.Refresh(ctx)
	if !strings.Contains(readTargets(t, td, "ws-p"), "10.10.1.11") {
		t.Fatal("a failed active check revoked the player targets")
	}
	if ps := pl.PublicationStatuses()["ws-p"]; !strings.Contains(ps.LastError, "active_workspace_check_failed") {
		t.Fatalf("failed active check not observable: %+v", ps)
	}

	mode.Store(2)
	pl.Refresh(ctx)
	if text := readTargets(t, td, "ws-p"); text != "" {
		t.Fatalf("inactive Workspace kept its targets:\n%s", text)
	}
}
