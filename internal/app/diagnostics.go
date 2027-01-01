package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/yikkrrtykj/somnus/internal/dhcp"
	"github.com/yikkrrtykj/somnus/internal/iperf"
	"github.com/yikkrrtykj/somnus/internal/ping"
	"github.com/yikkrrtykj/somnus/internal/routetrace"
	"github.com/yikkrrtykj/somnus/internal/workspace"
	"github.com/yikkrrtykj/somnus/internal/wsconfig"
)

// 2.0-D F01/R08: operator diagnostics read the active configuration at
// request time (no runtime reload); secrets are opened server-side only.

// dhcpProvider returns ws's DHCP source with its secrets opened only when ws
// is active, binding the fingerprint to both lifecycle generation and config revision.
func (a *App) dhcpProvider(ctx context.Context, ws string) (dhcp.Config, string, error) {
	wsRow, err := a.Workspaces.Get(ctx, ws)
	if err != nil {
		return dhcp.Config{}, "", err
	}
	if wsRow.Lifecycle != workspace.StateActive {
		return dhcp.Config{}, "", &dhcp.Error{Code: dhcp.ErrWorkspaceInactive, Detail: wsRow.Lifecycle}
	}
	agg, rev, err := a.ConfigSvc.ActiveSealed(ctx, ws)
	if err != nil {
		return dhcp.Config{}, "", err
	}
	src := agg.Diagnostics.DHCP
	cfg := src.Config()
	fp := fmt.Sprintf("g%d:r%d", wsRow.Generation, rev.Revision)
	if cfg.Kind == "" {
		return cfg, fp, nil
	}
	sealer := a.sealer()
	if cfg.Credentials.Password, _, err = wsconfig.OpenField(sealer, ws, "/diagnostics/dhcp/password", src.Password); err != nil {
		return dhcp.Config{}, "", err
	}
	if cfg.Credentials.EnablePassword, _, err = wsconfig.OpenField(sealer, ws, "/diagnostics/dhcp/enable_password", src.EnablePassword); err != nil {
		return dhcp.Config{}, "", err
	}
	// Lifecycle generation + revision identify the active scope: Apply or
	// lifecycle changes never serve cached data from a previous source/epoch.
	return cfg, fp, nil
}

// iperfSettings returns ws's iPerf settings.
func (a *App) iperfSettings(ctx context.Context, ws string) (iperf.Settings, error) {
	agg, _, err := a.ConfigSvc.ActiveSealed(ctx, ws)
	if err != nil {
		return iperf.Settings{}, err
	}
	return agg.Diagnostics.IPerf, nil
}

// routeGroups are the Ping targets that can be traced, in the order they are
// offered: what is behind a line, and the far side of each line. The way to a
// switch is its cable.
var routeGroups = []string{ping.GroupServer, ping.GroupCustom, ping.GroupISP}

// routeTargets are the targets of ws whose way can be traced: those that are
// pinged.
func (a *App) routeTargets(ws string) []routetrace.Target {
	if a.Ping != nil {
		if v, ok := a.Ping.Get(ws); ok {
			return traceable(v.Targets)
		}
	}
	return []routetrace.Target{}
}

// traceable picks them, each address once.
func traceable(pinged []ping.Result) []routetrace.Target {
	out := []routetrace.Target{}
	seen := map[string]bool{}
	for _, g := range routeGroups {
		for _, t := range pinged {
			if t.Group != g || t.Address == "" || seen[t.Address] {
				continue
			}
			seen[t.Address] = true
			key := t.Key
			if t.CustomID != "" {
				// Its key changes with its address.
				key = "custom:" + t.CustomID
			}
			out = append(out, routetrace.Target{Key: key, Name: t.Name, Group: t.Group, Address: t.Address})
		}
	}
	return out
}

// routeLines are the Internet lines of ws.
func (a *App) routeLines(ctx context.Context, ws string) ([]routetrace.Line, error) {
	if a.Infra == nil {
		return nil, nil
	}
	found, err := a.Infra.Exits(ctx, ws)
	out := make([]routetrace.Line, 0, len(found))
	for _, x := range found {
		out = append(out, routetrace.Line{Name: x.Name, Gateway: x.Gateway, Address: x.Address})
	}
	return out, err
}

func (a *App) newDiagnostics() {
	if a.Config.Probe != "" {
		a.Routes = routetrace.New(a.Config.Probe, routetrace.NewBook(filepath.Join(a.Config.DataDir, "route_traces.json")))
		a.Routes.Targets, a.Routes.Lines = a.routeTargets, a.routeLines
	}
	var stopping context.Context
	stopping, a.stopDHCP = context.WithCancel(context.Background())
	a.DHCP = &dhcp.Service{Provider: a.dhcpProvider, Stopping: stopping, Step: a.Config.DHCPStepTimeout.D(), Total: a.Config.DHCPTotalTimeout.D()}
	if a.Config.IPerfPath != "" {
		a.IPerf = &iperf.Runner{Path: a.Config.IPerfPath, Total: a.Config.IPerfTimeout.D(),
			Audit: func(ctx context.Context, actor, ws, action, object, result string, detail map[string]any) {
				if err := a.Auth.Audit(ctx, actor, ws, action, object, result, detail); err != nil {
					a.Logger.Warn("iperf audit failed", "error", err.Error())
				}
			}}
	}
}
