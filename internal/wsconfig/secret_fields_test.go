package wsconfig_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// VB-11: a credential written as a bare value in the JSON editor is refused
// before it is stored, so it never reaches a draft, the Diff, the audit log
// or the runtime; the same field as secret input is accepted and sealed.
func TestPlaintextCredentialIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	dhcp := func(pw any) []byte {
		return body(t, func(m map[string]any) {
			m["diagnostics"] = map[string]any{"dhcp": map[string]any{"kind": "cisco_telnet", "address": "192.0.2.10", "port": 23,
				"username": "monitor", "password": pw}}
		})
	}
	for _, pw := range []any{"PLAIN-DHCP-PASSWORD", 12345, map[string]any{"value": "PLAIN-DHCP-PASSWORD"}} {
		_, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: dhcp(pw)})
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Reason != wsconfig.ReasonSecretPlaintext {
			t.Fatalf("bare credential %v: %v", pw, err)
		}
		if strings.Contains(err.Error(), "PLAIN-DHCP-PASSWORD") || strings.Contains(string(mustJSON(t, ae.Params)), "PLAIN-DHCP-PASSWORD") {
			t.Fatal("refusal echoes the value")
		}
		if !strings.Contains(string(mustJSON(t, ae.Params)), "/diagnostics/dhcp/password") {
			t.Fatalf("refusal does not name the field: %+v", ae.Params)
		}
	}
	// Positive control: the same value as secret input is sealed and the
	// draft and Diff show only that it is set.
	d, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: dhcp(map[string]any{"$secret": map[string]any{"value": "PLAIN-DHCP-PASSWORD"}})})
	if err != nil {
		t.Fatal(err)
	}
	if raw := mustJSON(t, d); strings.Contains(string(raw), "PLAIN-DHCP-PASSWORD") {
		t.Fatal("draft leaks the sealed value")
	}
	// A null field is "not set", not plaintext.
	if _, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: dhcp(nil)}); err != nil {
		t.Fatalf("null credential: %v", err)
	}
}

// A candidate holding a bare credential (a draft stored before the check)
// fails pre-flight, so it can never be applied.
func TestPreflightFailsOnPlaintextCredential(t *testing.T) {
	cand := wsconfig.Default()
	cand.Notifications.Feishu.SignSecret = json.RawMessage(`"PLAIN-SIGN"`)
	r := wsconfig.Preflight("ev", wsconfig.Default(), 0, 0, cand, wsconfig.Evidence{}, time.Now())
	found := false
	for _, c := range r.Checks {
		if c.Reason == wsconfig.ReasonSecretPlaintext && c.Status == wsconfig.CheckFail {
			found = true
			if strings.Contains(string(mustJSON(t, c)), "PLAIN-SIGN") {
				t.Fatal("pre-flight echoes the value")
			}
		}
	}
	if !found || r.OK {
		t.Fatalf("plaintext credential passed pre-flight: %+v", r.Checks)
	}
	ok := wsconfig.Default()
	ok.Notifications.Feishu.SignSecret = json.RawMessage(`{"$secret":{"set":true}}`)
	if p := wsconfig.PlaintextSecretPaths(ok); len(p) != 0 {
		t.Fatalf("secret object reported as plaintext: %v", p)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
