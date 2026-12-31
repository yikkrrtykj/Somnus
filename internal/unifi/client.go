// Package unifi reads the access points from a UniFi controller, logged in
// as the account of the configuration page (V1 did this with UnPoller and
// its Feishu bridge). It reads sites and devices and never changes anything.
package unifi

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Settings are one controller account.
type Settings struct {
	URL      string // http(s)://host[:port], no user info
	Username string
	Password string
	// Sites by the name the controller shows, or its short id; empty: all.
	Sites     []string
	VerifyTLS bool
}

// AP is one adopted access point.
type AP struct {
	MAC, IP, Name, Model, Site string
	// Online is the controller's own state; LastSeen its last heartbeat.
	Online   bool
	LastSeen time.Time
	Clients  int
	// Uptime is 0 when not reported.
	Uptime time.Duration
	// Version is its firmware, "" when not reported.
	Version string
	Radios  []Radio
}

// Radio is one radio of an AP. Band is 2.4, 5 or 6 (GHz); Busy is the
// percentage of time the channel is in use, by anybody, -1 when the
// controller does not say.
type Radio struct {
	Band    string
	Channel int
	Busy    int
	Clients int
}

// Station is a device on the WiFi now.
type Station struct {
	MAC, IP string
	// Name is what an operator called it, or the name it gave itself.
	Name     string
	AP, SSID string
	// Signal in dBm; 0 when not reported.
	Signal int
	Band   string // as Radio.Band, "" when not reported
}

// Error is a controller read that failed. It names no credential.
type Error struct{ Code string }

func (e *Error) Error() string { return "unifi: " + e.Code }

// Error codes of a read. An HTTP status without its own code is http_NNN.
const (
	ErrLogin       = "login_failed"
	ErrTwoFactor   = "two_factor_required"
	ErrRateLimited = "rate_limited"
	ErrTLS         = "tls_untrusted"
	ErrConnect     = "connect_failed"
	ErrTimeout     = "timeout"
	ErrRedirect    = "redirected"
	ErrNotUniFi    = "not_unifi"
	ErrSite        = "site_not_found"
)

// CodeOf is the code of err ("" for nil).
func CodeOf(err error) string {
	var e *Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &e):
		return e.Code
	}
	return ErrConnect
}

const (
	maxBody  = 32 << 20
	maxSites = 64
	maxAPs   = 4096
	// maxStations bounds the devices kept of one controller.
	maxStations = 4096
)

// ValidURL reports whether raw is a usable controller address.
func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil &&
		(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

// Host is the controller of a valid address (host[:port]).
func Host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// Client keeps one logged-in session: controllers limit how often an
// account may log in. It is used by one goroutine at a time.
type Client struct {
	set  Settings
	base string
	http *http.Client
	// api is the prefix of the session's controller kind: UniFi OS serves
	// the Network application under /proxy/network, a controller installed
	// on a server directly. "" is not logged in.
	api string
	// stations are the devices of the last Read, nil when only that part
	// was not answered.
	stations   []Station
	stationsAt time.Time
}

// stationsEvery: the WiFi devices are a much longer list than the APs, and
// are read at the pace they always were.
const stationsEvery = 9 * time.Second

// ReadTimeout bounds one login and Read together: several requests, of which a
// large controller may take seconds each.
const ReadTimeout = 40 * time.Second

// New returns a client; nothing is sent before Read.
func New(s Settings) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{set: s, base: strings.TrimRight(s.URL, "/"), http: &http.Client{
		Jar: jar, Timeout: 12 * time.Second,
		// The login is never repeated to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil, TLSHandshakeTimeout: 8 * time.Second, MaxIdleConns: 2, IdleConnTimeout: time.Minute,
			DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			// Controllers ship with a self-signed certificate; checking it
			// is a choice on the page, as in V1.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: !s.VerifyTLS, MinVersion: tls.VersionTLS12},
		}}}
}

// Close ends the connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Read returns the adopted APs of the chosen sites, by MAC, and the names
// of all sites. A session the controller ended is opened again once.
func (c *Client) Read(ctx context.Context) ([]AP, []string, error) {
	fresh := c.api == ""
	if fresh {
		if err := c.login(ctx); err != nil {
			return nil, nil, err
		}
	}
	aps, sites, err := c.read(ctx)
	if !fresh && CodeOf(err) == ErrLogin {
		if err := c.login(ctx); err != nil {
			return nil, nil, err
		}
		aps, sites, err = c.read(ctx)
	}
	if CodeOf(err) == ErrLogin {
		c.api = ""
	}
	return aps, sites, err
}

// Stations are the devices on the WiFi at the last Read, by MAC. ok is
// false when the controller did not list them.
func (c *Client) Stations() (list []Station, ok bool) { return c.stations, c.stations != nil }

// login tries both kinds of controller, as V1 did.
func (c *Client) login(ctx context.Context) error {
	c.api = ""
	var first error
	for _, k := range []struct{ login, api string }{{"/api/auth/login", "/proxy/network/api"}, {"/api/login", "/api"}} {
		err := c.do(ctx, http.MethodPost, k.login, map[string]any{"username": c.set.Username, "password": c.set.Password, "remember": true}, nil)
		if err == nil {
			c.api = k.api
			return nil
		}
		switch CodeOf(err) {
		case ErrTLS, ErrConnect, ErrTimeout, ErrRateLimited, ErrTwoFactor:
			return err
		}
		// "Not here" says nothing about the account; a refusal does.
		if first == nil || CodeOf(err) == ErrLogin {
			first = err
		}
	}
	switch CodeOf(first) {
	case ErrLogin, ErrRedirect:
		return first
	}
	return &Error{ErrNotUniFi}
}

type site struct {
	Name string `json:"name"` // short id
	Desc string `json:"desc"` // the name people see
}

func (s site) label() string {
	if s.Desc != "" {
		return s.Desc
	}
	return s.Name
}

func (c *Client) read(ctx context.Context) ([]AP, []string, error) {
	var all []site
	if err := c.get(ctx, "/self/sites", &all); err != nil {
		return nil, nil, err
	}
	if len(all) > maxSites {
		all = all[:maxSites]
	}
	names := make([]string, 0, len(all))
	for _, s := range all {
		names = append(names, s.label())
	}
	sort.Strings(names)
	wanted := all
	if len(c.set.Sites) > 0 {
		wanted = nil
		for _, want := range c.set.Sites {
			found := false
			for _, s := range all {
				if strings.EqualFold(s.Name, want) || strings.EqualFold(s.Desc, want) {
					wanted, found = append(wanted, s), true
				}
			}
			if !found {
				return nil, names, &Error{ErrSite}
			}
		}
	}
	byMAC := map[string]AP{}
	keep := c.stations != nil && time.Since(c.stationsAt) < stationsEvery
	if !keep {
		c.stations = nil
	}
	stations, listed := map[string]Station{}, true
	for _, s := range wanted {
		if s.Name == "" {
			continue
		}
		var devices []device
		if err := c.get(ctx, "/s/"+url.PathEscape(s.Name)+"/stat/device", &devices); err != nil {
			return nil, names, err
		}
		for _, d := range devices {
			// An AP that moved to another site may be left in the old one.
			if ap, ok := d.ap(s.label()); ok && len(byMAC) < maxAPs && !(byMAC[ap.MAC].Online && !ap.Online) {
				byMAC[ap.MAC] = ap
			}
		}
		if keep {
			continue
		}
		var sta []station
		if err := c.get(ctx, "/s/"+url.PathEscape(s.Name)+"/stat/sta", &sta); err != nil {
			// The APs count without them, and an account may be allowed
			// one and not the other.
			listed = false
		}
		for _, x := range sta {
			if st, ok := x.station(byMAC); ok && len(stations) < maxStations {
				stations[st.MAC] = st
			}
		}
	}
	if listed && !keep {
		c.stationsAt = time.Now()
		c.stations = make([]Station, 0, len(stations))
		for _, st := range stations {
			c.stations = append(c.stations, st)
		}
		sort.Slice(c.stations, func(i, j int) bool { return c.stations[i].MAC < c.stations[j].MAC })
	}
	out := make([]AP, 0, len(byMAC))
	for _, ap := range byMAC {
		out = append(out, ap)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAC < out[j].MAC })
	return out, names, nil
}

type device struct {
	Type     string  `json:"type"`
	MAC      string  `json:"mac"`
	IP       string  `json:"ip"`
	Name     string  `json:"name"`
	Model    string  `json:"model"`
	Adopted  *bool   `json:"adopted"`
	State    int     `json:"state"`
	LastSeen float64 `json:"last_seen"`
	NumSta   int     `json:"num_sta"`
	Uptime   float64 `json:"uptime"`
	Version  string  `json:"version"`
	// The versions differ in what they fill in, and a number may come as
	// text: a part that cannot be read only leaves its value out.
	Radios json.RawMessage `json:"radio_table_stats"`
}

// bandOf names the band of a radio as the controller codes it.
func bandOf(code string) string {
	switch code {
	case "ng", "b", "g":
		return "2.4"
	case "na", "ac", "a":
		return "5"
	case "6e", "ax6", "6g":
		return "6"
	}
	return ""
}

func (d device) radios() []Radio {
	var list []map[string]any
	if json.Unmarshal(d.Radios, &list) != nil {
		return nil
	}
	num := func(v any) (int, bool) {
		switch x := v.(type) {
		case float64:
			return int(x), true
		case string:
			n, err := strconv.Atoi(strings.TrimSpace(x))
			return n, err == nil
		}
		return 0, false
	}
	var out []Radio
	for _, m := range list[:min(len(list), 8)] {
		code, _ := m["radio"].(string)
		r := Radio{Band: bandOf(code), Busy: -1}
		if r.Band == "" {
			continue
		}
		r.Channel, _ = num(m["channel"])
		r.Clients, _ = num(m["num_sta"])
		if n, ok := num(m["cu_total"]); ok && n >= 0 && n <= 100 {
			r.Busy = n
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Band < out[j].Band })
	return out
}

func (d device) ap(site string) (AP, bool) {
	mac, err := net.ParseMAC(d.MAC)
	if !strings.HasPrefix(d.Type, "uap") || err != nil || d.Adopted != nil && !*d.Adopted {
		return AP{}, false // a switch, a gateway, or somebody else's AP
	}
	a := AP{MAC: mac.String(), IP: strings.TrimSpace(d.IP), Name: strings.TrimSpace(d.Name), Model: d.Model, Site: site,
		Online: d.State == 1, Clients: max(d.NumSta, 0), Radios: d.radios(), Version: strings.TrimSpace(d.Version)}
	if d.Uptime > 0 && d.Uptime < 1e9 {
		a.Uptime = time.Duration(d.Uptime) * time.Second
	}
	if a.Name == "" {
		a.Name = a.MAC
	}
	if s := d.LastSeen; s > 0 {
		if s > 1e10 { // some versions write milliseconds
			s /= 1000
		}
		a.LastSeen = time.Unix(int64(s), 0)
	}
	return a, true
}

type station struct {
	MAC      string  `json:"mac"`
	IP       string  `json:"ip"`
	Name     string  `json:"name"`
	Hostname string  `json:"hostname"`
	APMAC    string  `json:"ap_mac"`
	ESSID    string  `json:"essid"`
	Signal   float64 `json:"signal"`
	Wired    bool    `json:"is_wired"`
	Radio    string  `json:"radio"`
}

func (x station) station(aps map[string]AP) (Station, bool) {
	mac, err := net.ParseMAC(x.MAC)
	if err != nil || x.Wired {
		return Station{}, false
	}
	s := Station{MAC: mac.String(), IP: strings.TrimSpace(x.IP), Name: strings.TrimSpace(x.Name), SSID: x.ESSID, Signal: int(x.Signal), Band: bandOf(x.Radio)}
	if s.Name == "" {
		s.Name = strings.TrimSpace(x.Hostname)
	}
	if m, err := net.ParseMAC(x.APMAC); err == nil {
		s.AP = aps[m.String()].Name
	}
	return s, true
}

// get reads the data list of a controller answer.
func (c *Client) get(ctx context.Context, path string, into any) error {
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, c.api+path, nil, &body); err != nil {
		return err
	}
	if json.Unmarshal(body.Data, into) != nil {
		return &Error{ErrNotUniFi}
	}
	return nil
}

func (c *Client) do(ctx context.Context, method, path string, send any, into any) error {
	var body io.Reader
	if send != nil {
		b, err := json.Marshal(send)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return &Error{ErrConnect}
	}
	req.Header.Set("Accept", "application/json")
	if send != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	switch s := resp.StatusCode; {
	case s == 499 || s == http.StatusUnauthorized && bytes.Contains(raw, []byte("2fa")):
		return &Error{ErrTwoFactor}
	case s == http.StatusUnauthorized || s == http.StatusForbidden || s == http.StatusBadRequest && send != nil:
		return &Error{ErrLogin}
	case s == http.StatusTooManyRequests:
		return &Error{ErrRateLimited}
	case s >= 300 && s < 400:
		return &Error{ErrRedirect}
	case s != http.StatusOK:
		return &Error{fmt.Sprintf("http_%d", s)}
	case err != nil:
		return transportError(err)
	case into == nil:
		return nil
	case len(raw) > maxBody || json.Unmarshal(raw, into) != nil:
		return &Error{ErrNotUniFi}
	}
	return nil
}

func transportError(err error) error {
	var ce *tls.CertificateVerificationError
	var ne net.Error
	switch {
	case errors.As(err, &ce):
		return &Error{ErrTLS}
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
		return &Error{ErrTimeout}
	}
	return &Error{ErrConnect}
}
