package ping

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// A database read that hangs inside the final commit section must not hold
// the section (and with it Apply and custom target changes) indefinitely.
func TestRefreshCommitSectionIsBounded(t *testing.T) {
	old := commitTimeout
	commitTimeout = 100 * time.Millisecond
	t.Cleanup(func() { commitTimeout = old })
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cfg, err := Validate("ws-a", WorkspaceFile{Targets: []TargetFile{{Job: "infra-srv-ping", Address: "192.0.2.41", Name: "srv"}}})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	rt := NewRuntime(Options{Reader: &promqlFake{}, Now: func() time.Time { return now },
		ActiveWorkspace: func(ctx context.Context, ws string) (bool, error) {
			if calls.Add(1) < 2 {
				return true, nil
			}
			// The check inside the final section hangs until its context ends.
			<-ctx.Done()
			return false, ctx.Err()
		}})
	rt.Apply([]Config{cfg})
	done := make(chan struct{})
	go func() { rt.Refresh(context.Background(), "ws-a"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("commit section held past its timeout")
	}
	applied := make(chan struct{})
	go func() { rt.Apply([]Config{cfg}); close(applied) }()
	select {
	case <-applied:
	case <-time.After(time.Second):
		t.Fatal("Apply still blocked after the refresh")
	}
}
