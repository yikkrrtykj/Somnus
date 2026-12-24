// Package testutil provides isolated stores for tests.
package testutil

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// Store opens a fresh database in a temporary directory.
func Store(t testing.TB) *storage.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "monitor.db")
	Database(t, path)
	s, err := storage.Open(context.Background(), path, storage.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Workspace creates a Workspace with default settings.
func Workspace(t testing.TB, s *storage.Store, id string) {
	t.Helper()
	if _, err := workspace.New(s).Create(context.Background(), id, "Workspace "+id, workspace.DefaultSettings(), "test", "test", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

// Clock returns a deterministic time base plus minutes.
func Clock(minutes int) time.Time {
	return time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC).Add(time.Duration(minutes) * time.Minute)
}

var (
	templateOnce sync.Once
	templateDB   []byte
	templateErr  error
)

// template is an empty database with every migration applied; applying them
// takes seconds under the race detector, and every test starts from it.
func template(t testing.TB) []byte {
	t.Helper()
	templateOnce.Do(func() {
		dir, err := os.MkdirTemp("", "store-template-")
		if err != nil {
			templateErr = err
			return
		}
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "monitor.db")
		s, err := storage.Open(context.Background(), path, storage.Options{})
		if err != nil {
			templateErr = err
			return
		}
		if templateErr = s.Close(); templateErr == nil {
			templateDB, templateErr = os.ReadFile(path)
		}
	})
	if templateErr != nil {
		t.Fatal(templateErr)
	}
	return templateDB
}

// Database writes an empty database of the current version to path, for a
// test that opens it itself. A database that is there already stays.
func Database(t testing.TB, path string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, template(t), 0o600); err != nil {
		t.Fatal(err)
	}
}
