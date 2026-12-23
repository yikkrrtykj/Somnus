package auth_test

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
)

func TestChangePassword(t *testing.T) {
	svc, _, _ := newService(t)
	user(t, svc, "alice", auth.RoleViewer, "ws-a")
	const old, next, reset = "correct horse battery", "a new long password", "set on the server"
	login := func(pw string) (auth.Session, error) { return svc.Login(ctx, "alice", pw, "127.0.0.1") }
	here, err := login(old)
	if err != nil {
		t.Fatal(err)
	}
	other, err := login(old)
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.Authenticate(ctx, here.Token)
	if err != nil {
		t.Fatal(err)
	}
	reason := func(err error) string {
		if err == nil {
			return ""
		}
		return apperr.As(err).Reason
	}
	if err := svc.ChangePassword(ctx, p, "not my password", next, "127.0.0.1"); reason(err) != "password_wrong" {
		t.Fatalf("wrong current password: %v", err)
	}
	if err := svc.ChangePassword(ctx, p, old, "short", "127.0.0.1"); reason(err) != "password_too_short" {
		t.Fatalf("short: %v", err)
	}
	if err := svc.ChangePassword(ctx, p, old, next, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, here.Token); err != nil {
		t.Fatalf("the session that changed it ended: %v", err)
	}
	if _, err := svc.Authenticate(ctx, other.Token); err == nil {
		t.Fatal("another session goes on with the old password")
	}
	if _, err := login(old); err != auth.ErrInvalidCredentials {
		t.Fatalf("the old password still works: %v", err)
	}
	if _, err := login(next); err != nil {
		t.Fatal(err)
	}

	// Set on the server: nobody stays signed in.
	if err := svc.ResetPassword(ctx, "cli", "alice", reset); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, here.Token); err == nil {
		t.Fatal("a session outlived the reset")
	}
	if _, err := login(reset); err != nil {
		t.Fatal(err)
	}
	if err := svc.ResetPassword(ctx, "cli", "nobody", reset); err == nil {
		t.Fatal("unknown user")
	}
}

// Guessing the current password from an open session is limited like
// signing in.
func TestChangePasswordIsNoWayToGuess(t *testing.T) {
	svc, _, _ := newService(t)
	user(t, svc, "alice", auth.RoleViewer, "ws-a")
	s, err := svc.Login(ctx, "alice", "correct horse battery", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := svc.Authenticate(ctx, s.Token)
	for range 50 {
		if err = svc.ChangePassword(ctx, p, "a guess", "a new long password", "127.0.0.1"); err == auth.ErrLoginRateLimited {
			return
		}
	}
	t.Fatalf("50 guesses: %v", err)
}

// A sign-in that checked the old password just before it was changed opens
// no session after the change.
func TestSignInDuringAPasswordChange(t *testing.T) {
	svc, _, _ := newService(t)
	user(t, svc, "alice", auth.RoleViewer, "ws-a")
	auth.SetLoginHook(svc, func(stage string) {
		if stage != "checked" {
			return
		}
		auth.SetLoginHook(svc, nil)
		if err := svc.ResetPassword(ctx, "cli", "alice", "set on the server"); err != nil {
			t.Error(err)
		}
	})
	if _, err := svc.Login(ctx, "alice", "correct horse battery", "127.0.0.1"); err != auth.ErrInvalidCredentials {
		t.Fatalf("the old password still signs in: %v", err)
	}
	if _, err := svc.Login(ctx, "alice", "set on the server", "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
}
