package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// The access points come from the UniFi controller of the wireless page:
// its account is all that is typed. Every AP the controller has adopted is
// pinged, shown and alerted on like a switch.

// unifiSettings opens the account of u; ok is false while it is off or not
// complete.
func (a *App) unifiSettings(ws string, u wsconfig.UniFi) (unifi.Settings, bool) {
	if !u.Enabled || !unifi.ValidURL(u.URL) || u.Username == "" {
		return unifi.Settings{}, false
	}
	pw, set, err := a.openSecret(ws, wsconfig.PathUniFiPassword, u.Password)
	if err != nil {
		a.Logger.Warn("unifi password cannot be opened; enter it again", "workspace", ws)
	}
	if err != nil || !set {
		return unifi.Settings{}, false
	}
	return unifi.Settings{URL: u.URL, Username: u.Username, Password: pw, Sites: u.Sites, VerifyTLS: u.VerifyTLS}, true
}

func (a *App) applyUniFi(managed map[string]wsconfig.Managed) {
	if a.UniFi == nil {
		return
	}
	sets := map[string]unifi.Settings{}
	for ws, m := range managed {
		if m.Undecodable {
			continue // keeps nothing: its account cannot be read
		}
		if s, ok := a.unifiSettings(ws, m.UniFi); ok {
			sets[ws] = s
		}
	}
	a.UniFi.Apply(sets)
}

// controllerSeries is the last controller read of ws for the infra runtime.
func (a *App) controllerSeries(ws string) []infra.Series {
	if a.UniFi == nil {
		return nil
	}
	r, ok := a.UniFi.Get(ws)
	if !ok || r.At.IsZero() && r.Err == "" {
		return nil // not read yet
	}
	if r.Err != "" {
		return infra.ControllerSeries(r.Controller, nil, r.Err, r.ErrAt)
	}
	aps := make([]infra.ControllerAP, 0, len(r.APs))
	for _, p := range r.APs {
		aps = append(aps, infra.ControllerAP{MAC: p.MAC, IP: p.IP, Name: p.Name, Model: p.Model, Site: p.Site, Online: p.Online, Clients: p.Clients, LastSeen: p.LastSeen})
	}
	return infra.ControllerSeries(r.Controller, aps, "", r.At)
}

// withFoundAPs returns c with the APs in it. Nobody typed them, so one that
// never answers Ping is not reported as down.
func (a *App) withFoundAPs(c ping.Config) ping.Config {
	if a.Infra == nil || a.UniFi == nil {
		return c
	}
	v, ok := a.Infra.Get(c.WorkspaceID, true)
	if !ok {
		return c
	}
	targets := append([]ping.TargetFile(nil), c.Targets...)
	for _, p := range v.Snapshot.PublishedAPs() {
		if len(targets) >= ping.MaxConfiguredTargets {
			break
		}
		name := p.Name
		if !ping.ValidName(name) {
			name = p.IP
		}
		targets = append(targets, ping.TargetFile{ID: infra.APPingJob + ":" + p.IP, Job: infra.APPingJob, Address: p.IP, Name: name, Auto: true})
	}
	c.Targets = targets
	return c
}

// apLists tells one state of all published AP lists from another.
func (a *App) apLists() string {
	if a.Infra == nil {
		return ""
	}
	var b strings.Builder
	for _, ws := range a.Infra.Workspaces() {
		if v, ok := a.Infra.Get(ws, true); ok {
			for _, p := range v.Snapshot.PublishedAPs() {
				fmt.Fprintf(&b, "%s|%s|%s\n", ws, p.IP, p.Name)
			}
		}
	}
	return b.String()
}

// apHeartbeat is how fresh the controller's last word from an AP has to be
// to stand against a failed Ping (V1
// UNIFI_AP_CONTROLLER_LAST_SEEN_MAX_AGE_SECONDS).
const apHeartbeat = 30 * time.Second

// apClockSlack is how far the controller's clock may be ahead.
const apClockSlack = 2 * time.Second

// apAlive reports whether the controller heard from the AP at address just
// now, and after its pings began to fail (lost): the last word of an AP that
// lost power proves nothing. An AP whose address changed by DHCP stops answering at the old one
// while its controller session goes on: V1 did not call that an outage.
func (a *App) apAlive(ws, address string, lost, now time.Time) bool {
	if a.UniFi == nil || a.Infra == nil {
		return false
	}
	r, ok := a.UniFi.Get(ws)
	if !ok || r.Err != "" || now.Sub(r.At) > apHeartbeat {
		return false
	}
	// Another AP may be listed with the same address: one that is off, or
	// that just came up and has no new one yet.
	mac := ""
	if v, ok := a.Infra.Get(ws, true); ok {
		for _, p := range v.Snapshot.PublishedAPs() {
			if p.IP == address {
				mac = p.MAC
			}
		}
	}
	for _, p := range r.APs {
		age := now.Sub(p.LastSeen)
		if p.IP == address && (mac == "" || p.MAC == mac) && p.Online && age >= -5*time.Second && age <= apHeartbeat && p.LastSeen.After(lost.Add(apClockSlack)) {
			return true
		}
	}
	return false
}

// apHappened is what lately happened to the APs of ws, by MAC.
func (a *App) apHappened(ws string, now time.Time) map[string][]notify.Happening {
	if a.UniFi == nil {
		return nil
	}
	out := map[string][]notify.Happening{}
	for _, h := range a.UniFi.Journal.Since(ws, now.Add(-24*time.Hour)) {
		x := notify.Happening{At: h.At, Kind: h.Kind}
		switch h.Kind {
		case unifi.APChannel:
			x.Text = fmt.Sprintf("%sG %s → %s", h.Band, h.From, h.To)
		case unifi.APUpgraded:
			x.Text = h.From + " → " + h.To
		}
		out[h.MAC] = append(out[h.MAC], x)
	}
	return out
}

// testUniFi logs in once with what is typed on the page. password "" means
// the applied one, which only goes to the applied address and account.
func (a *App) testUniFi(ctx context.Context, ws string, u wsconfig.UniFi, password string) (httpapi.UniFiTest, error) {
	s := unifi.Settings{URL: u.URL, Username: u.Username, Password: password, Sites: u.Sites, VerifyTLS: u.VerifyTLS}
	if password == "" {
		agg, _, err := a.ConfigSvc.ActiveSealed(ctx, ws)
		if err != nil {
			return httpapi.UniFiTest{}, err
		}
		cur := agg.Integrations.UniFi
		cur.Enabled = true
		have, ok := a.unifiSettings(ws, cur)
		if !ok || have.URL != u.URL || have.Username != u.Username {
			return httpapi.UniFiTest{Error: "password_needed"}, nil
		}
		s.Password = have.Password
	}
	if !unifi.ValidURL(s.URL) || s.Username == "" {
		return httpapi.UniFiTest{Error: "url_invalid"}, nil
	}
	// As long as the monitoring itself waits: what it can read passes here.
	ctx, cancel := context.WithTimeout(ctx, unifi.ReadTimeout)
	defer cancel()
	c := unifi.New(s)
	defer c.Close()
	aps, sites, err := c.Read(ctx)
	return httpapi.UniFiTest{Error: unifi.CodeOf(err), APs: len(aps), Sites: sites}, nil
}
