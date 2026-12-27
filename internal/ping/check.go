package ping

import (
	"net"
	"strconv"
	"strings"
)

// How a custom target is probed.
const (
	ProbeICMP  = "icmp"
	ProbeTCP   = "tcp"
	ProbeHTTP  = "http"
	ProbeHTTPS = "https"
)

// maxPath bounds the path of an HTTP check.
const maxPath = 256

// Check is what a custom target is asked besides its address: nothing for
// ICMP, a port for TCP, a port and a path for HTTP.
type Check struct {
	Probe string `json:"probe"`
	Port  int    `json:"port"`
	Path  string `json:"path"`
}

// Service reports a check of a service, not of the device.
func (c Check) Service() bool { return c.Probe != "" && c.Probe != ProbeICMP }

// valid checks c and fills what may be left out. The path is shown to
// everybody who opens the page, so it carries no query (where tokens are).
func (c Check) valid() (Check, bool) {
	if !c.Service() {
		return Check{Probe: ProbeICMP}, c.Port == 0 && c.Path == ""
	}
	switch c.Probe {
	case ProbeTCP:
		return c, c.Port >= 1 && c.Port <= 65535 && c.Path == ""
	case ProbeHTTP, ProbeHTTPS:
	default:
		return c, false
	}
	if c.Port == 0 {
		c.Port = map[string]int{ProbeHTTP: 80, ProbeHTTPS: 443}[c.Probe]
	}
	if c.Path == "" {
		c.Path = "/"
	}
	for _, r := range c.Path {
		if r <= ' ' || r > '~' || strings.ContainsRune(`?#\"<>`, r) {
			return c, false
		}
	}
	return c, c.Port >= 1 && c.Port <= 65535 && c.Path[0] == '/' && len(c.Path) <= maxPath
}

// target is the somnus-probe module and target of a check of ip.
func (c Check) target(ip string) (module, target string) {
	at := net.JoinHostPort(ip, strconv.Itoa(c.Port))
	if c.Probe == ProbeTCP {
		return "tcp_connect", at
	}
	return "http_answer", c.Probe + "://" + at + c.Path
}

// allowed is the policy verdict for this check: a service may be checked on
// an address that is pinged already (that is the usual case), but never on
// a player's or on one of another Workspace.
func (c Check) allowed(code, src string) string {
	if c.Service() && code == PolicyDuplicate && src != "player-network" && src != heldByOther {
		return PolicyOK
	}
	return code
}

const heldByOther = "held_by_other_workspace"
