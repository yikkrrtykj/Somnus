package app

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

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

// runRoutes has the normal routes kept while the network is fine.
func (a *App) runRoutes(ctx context.Context) {
	a.Routes.Auto(ctx, func(ctx context.Context) map[string][]routetrace.Reading {
		list, err := a.activeWorkspaces(ctx)
		if err != nil {
			return nil
		}
		out := map[string][]routetrace.Reading{}
		for _, ws := range list {
			if v, ok := a.Ping.Get(ws); ok {
				out[ws] = routeReadings(v.Targets)
			}
		}
		return out
	}, func(ws string, err error) {
		a.Logger.Warn("normal route not kept", "workspace", ws, "error", err.Error())
	})
}

// routeReadings are how the targets that can be traced answer.
func routeReadings(pinged []ping.Result) []routetrace.Reading {
	var out []routetrace.Reading
	for _, t := range pinged {
		if slices.Contains(routeGroups, t.Group) && t.Address != "" {
			out = append(out, routetrace.Reading{Key: routeKey(t), Address: t.Address, Up: t.Reachability == "up", RTTms: t.RTTms, Loss: t.Loss})
		}
	}
	return out
}

// routeKey is the key of a target as it is traced: that of a custom one
// changes with its address.
func routeKey(t ping.Result) string {
	if t.CustomID != "" {
		return "custom:" + t.CustomID
	}
	return t.Key
}

// traceable picks them. An address in two groups stays in both: the Ping page
// links to either.
func traceable(pinged []ping.Result) []routetrace.Target {
	out := []routetrace.Target{}
	for _, g := range routeGroups {
		for _, t := range pinged {
			if t.Group != g || t.Address == "" {
				continue
			}
			out = append(out, routetrace.Target{Key: routeKey(t), Name: t.Name, Group: t.Group, Address: t.Address})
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
