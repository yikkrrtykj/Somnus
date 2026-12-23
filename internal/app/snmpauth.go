package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// A community typed on the configuration page serves both SNMP readers:
// the collector opens it from the sealed configuration, and the Standalone
// SNMP Exporter, a process of its own, gets it here. Each such credential
// becomes one named auth in DATA/snmp/auth.yml (0600), the exporter is told
// to read its files again, and the published targets carry the name. A
// credential kept in the environment or a file has no name: its devices stay
// on the exporter's own auth.yml in /etc, as before.

type exporterAuth struct {
	Community string `json:"community"`
	Version   int    `json:"version"`
}

// snmpAuths is one Workspace's part: which auth an address is read with.
type snmpAuths struct {
	byAddress map[string]string
	firewall  string
	rest      string
}

// forAddress names the auth of a device; "" is the exporter's own.
func (s snmpAuths) forAddress(address string, firewall bool) string {
	if name, ok := s.byAddress[address]; ok {
		return name
	}
	if firewall {
		return s.firewall
	}
	return s.rest
}

// openSecret opens the sealed secrets of a managed configuration.
func (a *App) openSecret(ws, path string, raw json.RawMessage) (string, bool, error) {
	return wsconfig.OpenField(a.sealer(), ws, path, raw)
}

func (a *App) collectEnv() collect.Env {
	env := collect.OSEnv()
	env.OpenSecret = a.openSecret
	return env
}

// firewallCredential is the credential the firewall page writes when the
// firewall has a community of its own (web/src/pages/devices.ts).
const firewallCredential = "v1-snmp-firewall"

// exporterAuths reads the typed communities of the managed configurations.
func (a *App) exporterAuths(managed map[string]wsconfig.Managed) (map[string]exporterAuth, map[string]snmpAuths) {
	auths, byWS := map[string]exporterAuth{}, map[string]snmpAuths{}
	for ws, m := range managed {
		if m.Undecodable || m.Collection == nil {
			continue
		}
		var wf collect.WorkspaceFile
		if err := wsconfig.StrictInto(m.Collection, &wf); err != nil {
			continue
		}
		wf.ID = ws
		wsconfig.DeriveCollection(&wf)
		names := map[string]string{}
		for cred, ref := range wf.Credentials {
			v, set, err := a.openSecret(ws, collect.CommunityPath(cred), ref.Community)
			if err != nil {
				a.Logger.Warn("snmp community cannot be opened; enter it again", "workspace", ws, "credential", cred)
				continue
			}
			if set {
				names[cred] = ws + "/" + cred
				auths[names[cred]] = exporterAuth{Community: v, Version: 2}
			}
		}
		if len(names) == 0 {
			continue
		}
		s := snmpAuths{byAddress: map[string]string{}}
		// A device that is only in the infra section is read like the
		// other devices of its kind.
		if wf.Discovery != nil {
			s.rest = names[wf.Discovery.Credential]
		}
		var haveFirewall, haveRest = false, wf.Discovery != nil
		for _, t := range wf.Targets {
			s.byAddress[t.Address] = names[t.Credential]
			if t.Kind == "firewall" && !haveFirewall {
				s.firewall, haveFirewall = names[t.Credential], true
			}
			if t.Kind != "firewall" && !haveRest {
				s.rest, haveRest = names[t.Credential], true
			}
		}
		if !haveFirewall {
			s.firewall = s.rest
			// Members without a shared address are not polled for their
			// inventory, so no target names what the firewall page set.
			if own := names[firewallCredential]; own != "" {
				s.firewall = own
			}
		}
		if !haveRest {
			s.rest = s.firewall
		}
		byWS[ws] = s
	}
	return auths, byWS
}

// exporterAuthFile keeps DATA/snmp/auth.yml and the running exporter in step.
type exporterAuthFile struct {
	path     string
	exporter string // host:port
	client   *http.Client
	loaded   []byte // what the exporter last confirmed
	// known are the auths a target may name: those the exporter confirmed,
	// or, after a restart of this service, those of the file it started with
	// unless that file was never confirmed.
	known map[string]bool
	// started is the file as this service found it.
	started []byte
}

// holds reports whether the exporter has these auths: it confirmed them, or
// started with the same file. A change it has not confirmed keeps an apply
// waiting; an exporter that is merely down does not block other changes.
func (f *exporterAuthFile) holds(auths map[string]exporterAuth) bool {
	body, err := renderAuths(auths)
	return err == nil && (len(auths) == 0 || bytes.Equal(body, f.loaded) || bytes.Equal(body, f.started))
}

func renderAuths(auths map[string]exporterAuth) ([]byte, error) {
	body, err := json.Marshal(map[string]any{"auths": auths})
	return append(body, '\n'), err
}

func newExporterAuthFile(dataDir, exporter string) *exporterAuthFile {
	return &exporterAuthFile{path: filepath.Join(dataDir, "snmp", "auth.yml"), exporter: exporter,
		client: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}}
}

// apply writes the auths when they changed and has the exporter load them.
// A reload that failed is tried again on the next call; until one takes, the
// new auths are not known. JSON is YAML.
func (f *exporterAuthFile) apply(ctx context.Context, auths map[string]exporterAuth) error {
	body, err := renderAuths(auths)
	if err != nil {
		return err
	}
	if bytes.Equal(body, f.loaded) {
		return nil
	}
	names := map[string]bool{}
	for name := range auths {
		names[name] = true
	}
	have, err := os.ReadFile(f.path)
	switch {
	case errors.Is(err, os.ErrNotExist) && len(auths) == 0:
		return nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	if err != nil || !bytes.Equal(have, body) {
		// From here the file and the exporter differ until it confirms.
		// The mark says so to a service that is started in between.
		f.loaded, f.started = nil, nil
		if err := writePrivate(f.unconfirmed(), nil); err != nil {
			return err
		}
		if err := writePrivate(f.path, body); err != nil {
			return err
		}
	} else if _, err := os.Lstat(f.unconfirmed()); f.known == nil && errors.Is(err, os.ErrNotExist) {
		f.known, f.started = names, body
	}
	if f.known == nil {
		f.known = map[string]bool{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+f.exporter+"/-/reload", nil)
	if err != nil {
		return err
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return errors.New("snmp exporter did not answer the reload")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("snmp exporter refused the reload (status %d)", resp.StatusCode)
	}
	if err := os.Remove(f.unconfirmed()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f.loaded, f.known = body, names
	return nil
}

func (f *exporterAuthFile) unconfirmed() string { return f.path + ".unconfirmed" }

// writePrivate replaces path with a file only the service user reads.
func writePrivate(path string, body []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".auth-*") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(body)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
