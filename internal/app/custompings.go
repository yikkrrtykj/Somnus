package app

import (
	"net/netip"
	"os"
	"strings"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/infra"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// resolvConf names the resolvers of this host.
var resolvConf = "/etc/resolv.conf"

// hostNameservers are the IPv4 resolvers this host uses (V1 custom Ping
// used the host resolver).
func hostNameservers() []netip.AddrPort {
	raw, err := os.ReadFile(resolvConf)
	if err != nil {
		return nil
	}
	var out []netip.AddrPort
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		if a, err := netip.ParseAddr(f[1]); err == nil && a.Is4() && len(out) < ping.MaxNameservers {
			out = append(out, netip.AddrPortFrom(a, 53))
		}
	}
	return out
}

// withCustomPings opens the targets added on the Ping page: they need no
// switch in the configuration, only a place this service publishes them to.
// A domain name is resolved as the host resolves it unless the
// configuration names its own resolvers.
func (a *App) withCustomPings(c ping.Config) ping.Config {
	if a.Config.MonitorCustomTargetDir != "" {
		c.Custom.Enabled, c.Custom.Publish = true, true
	}
	if c.Custom.Enabled && len(c.Custom.Nameservers) == 0 {
		c.Custom.Nameservers = hostNameservers()
	}
	return c
}

// autoPings are the targets of cfgs that are pinged only because the
// firewall or a line names them.
func autoPings(cfgs []ping.Config) map[string][]infra.GatewayTarget {
	out := map[string][]infra.GatewayTarget{}
	for _, c := range cfgs {
		for _, t := range c.Targets {
			if t.Auto {
				out[c.WorkspaceID] = append(out[c.WorkspaceID], infra.GatewayTarget{Job: t.Job, Address: t.Address})
			}
		}
	}
	return out
}
