package wsconfig_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// A kept secret is bound to where it is sent, not only to its JSON path: a
// user who may edit the configuration but never sees secrets must not be
// able to point the DHCP device (or an integration URL) at a host of their
// choice and keep the stored password.
func TestKeptSecretRefusedWhenDestinationChanges(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	dhcp := func(addr string, port int, pw map[string]any) json.RawMessage {
		return body(t, func(m map[string]any) {
			m["diagnostics"].(map[string]any)["dhcp"] = map[string]any{"kind": "cisco_telnet", "address": addr, "port": port, "username": "u",
				"password": map[string]any{"$secret": pw}}
		})
	}
	d, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: dhcp("10.0.0.5", 23, map[string]any{"value": "device-PW-1"})})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		addr string
		port int
	}{{"10.66.66.66", 23}, {"10.0.0.5", 2323}} {
		_, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{ID: d.ID, ExpectedVersion: 1, Body: dhcp(c.addr, c.port, map[string]any{"keep": true})})
		if apperr.ReasonOf(err) != wsconfig.ReasonSecretKeepRebound {
			t.Fatalf("%s:%d with keep: err=%v, want %s", c.addr, c.port, err, wsconfig.ReasonSecretKeepRebound)
		}
	}
	// Same destination: keep still works; a new destination with the
	// secret entered again is accepted.
	d2, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{ID: d.ID, ExpectedVersion: 1, Body: dhcp("10.0.0.5", 23, map[string]any{"keep": true})})
	if err != nil {
		t.Fatalf("unchanged destination with keep: %v", err)
	}
	if _, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{ID: d2.ID, ExpectedVersion: 2, Body: dhcp("10.0.0.9", 23, map[string]any{"value": "device-PW-2"})}); err != nil {
		t.Fatalf("new destination with a new value: %v", err)
	}
}

// Filling in the login of a switch from nothing: the account first, then the
// key the switch shows. The password stays; it is asked for again only when
// it would go somewhere else, and the answer says which field that was.
func TestFirstHostKeyKeepsThePassword(t *testing.T) {
	ctx := context.Background()
	f := newFx(t)
	const key, other = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFirst", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOther"
	dhcp := func(pw map[string]any, edit map[string]any) json.RawMessage {
		return body(t, func(m map[string]any) {
			d := map[string]any{"kind": "cisco_ssh", "address": "10.0.0.5", "username": "u", "password": map[string]any{"$secret": pw}, "enable_password": map[string]any{"$secret": pw}}
			for k, v := range edit {
				d[k] = v
			}
			m["diagnostics"].(map[string]any)["dhcp"] = d
		})
	}
	keep := map[string]any{"keep": true}
	d, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{Body: dhcp(map[string]any{"value": "device-PW-1"}, nil)})
	if err != nil {
		t.Fatal(err)
	}
	version := 1
	save := func(edit map[string]any) error {
		_, err := f.svc.SaveDraft(ctx, f.g(), "ev", wsconfig.SaveDraftRequest{ID: d.ID, ExpectedVersion: version, Body: dhcp(keep, edit)})
		if err == nil {
			version++
		}
		return err
	}
	if err := save(map[string]any{"port": 22}); err != nil {
		t.Fatalf("the usual port written out: %v", err)
	}
	if err := save(map[string]any{"ssh_host_key": key}); err != nil {
		t.Fatalf("first host key: %v", err)
	}
	for field, edit := range map[string]map[string]any{
		"ssh_host_key": {"ssh_host_key": other},
		"address":      {"ssh_host_key": key, "address": "10.66.66.66"},
		"port":         {"ssh_host_key": key, "port": 2222},
	} {
		err := save(edit)
		var ae *apperr.Error
		if !errors.As(err, &ae) || ae.Reason != wsconfig.ReasonSecretKeepRebound || ae.Params["field"] != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	if err := save(nil); apperr.ReasonOf(err) != wsconfig.ReasonSecretKeepRebound {
		t.Errorf("the key taken away: %v", err)
	}
}
