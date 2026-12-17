package httpapi

import (
	"net/http/httptest"
	"testing"
)

// Behind a reverse proxy on this host every login comes from loopback and
// shared one rate-limit bucket. With trusted_proxy_header set, a loopback
// connection is counted by the browser address in that header; any other
// connection, or no setting, keeps the connection address (the header is
// forgeable from outside).
func TestClientAddressTrustsProxyHeaderOnlyFromLoopback(t *testing.T) {
	cases := []struct {
		header, remote string
		set            map[string][]string
		want           string
	}{
		{"", "127.0.0.1:5000", map[string][]string{"X-Forwarded-For": {"198.51.100.7"}}, "127.0.0.1"},
		{"X-Forwarded-For", "127.0.0.1:5000", map[string][]string{"X-Forwarded-For": {"203.0.113.9, 198.51.100.7"}}, "198.51.100.7"},
		{"X-Forwarded-For", "127.0.0.1:5000", map[string][]string{"X-Forwarded-For": {"203.0.113.9", "198.51.100.8"}}, "198.51.100.8"},
		{"X-Forwarded-For", "[::1]:5000", map[string][]string{"X-Forwarded-For": {"::ffff:198.51.100.7"}}, "198.51.100.7"},
		{"X-Real-IP", "127.0.0.1:5000", map[string][]string{"X-Real-IP": {"198.51.100.7"}}, "198.51.100.7"},
		{"X-Forwarded-For", "192.0.2.50:5000", map[string][]string{"X-Forwarded-For": {"198.51.100.7"}}, "192.0.2.50"},
		{"X-Forwarded-For", "127.0.0.1:5000", map[string][]string{"X-Forwarded-For": {"not-an-ip"}}, "127.0.0.1"},
		{"X-Forwarded-For", "127.0.0.1:5000", nil, "127.0.0.1"},
		{"X-Real-IP", "127.0.0.1:5000", map[string][]string{"X-Forwarded-For": {"198.51.100.7"}}, "127.0.0.1"},
	}
	for i, c := range cases {
		s := &Server{deps: Deps{TrustedProxyHeader: c.header}}
		r := httptest.NewRequest("POST", "/api/v2/session", nil)
		r.RemoteAddr = c.remote
		for k, vs := range c.set {
			for _, v := range vs {
				r.Header.Add(k, v)
			}
		}
		if got := s.clientAddress(r); got != c.want {
			t.Errorf("case %d (%s from %s): %q, want %q", i, c.header, c.remote, got, c.want)
		}
	}
}
