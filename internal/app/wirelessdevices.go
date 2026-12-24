package app

import (
	"net/netip"
	"sort"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/unifi"
)

// stationsMaxAge is how old the controller's list may be to still say who
// is on the WiFi now.
const stationsMaxAge = time.Minute

// wirelessDevices lists the devices in the wireless ranges of ws: from the
// gateways' ARP and the probe, and what the UniFi controller knows of the
// same MAC. Without a range nothing is listed.
func (a *App) wirelessDevices(ws string) httpapi.WirelessView {
	out := httpapi.WirelessView{Controller: httpapi.WirelessController{State: "none"}, Devices: []httpapi.WirelessDevice{}}
	if a.Players == nil {
		return out
	}
	devices, ranges, ok := a.Players.WirelessDevices(ws)
	if !ok {
		return out
	}
	out.Configured = true
	stations := map[string]unifi.Station{}
	known := false
	if a.UniFi != nil {
		if r, ok := a.UniFi.Get(ws); ok {
			switch {
			case r.Err != "":
				out.Controller = httpapi.WirelessController{State: "error", Reason: r.Err}
			case r.At.IsZero() || time.Since(r.At) > stationsMaxAge:
				out.Controller.State = "reading"
			case !r.StationsOK:
				out.Controller = httpapi.WirelessController{State: "error", Reason: "stations_not_listed"}
			default:
				out.Controller.State, known = "ok", true
				for _, s := range r.Stations {
					stations[s.MAC] = s
				}
			}
		}
	}
	// An address that went to another device stays with the old one in the
	// ARP table of the gateway for a while; the controller knows better.
	holder := map[string]string{}
	for _, s := range stations {
		if s.IP != "" {
			holder[s.IP] = s.MAC
		}
	}
	listed := map[string]bool{}
	for _, d := range devices {
		if mac := holder[d.Address]; mac != "" && mac != d.MAC {
			if _, here := stations[d.MAC]; !here {
				continue
			}
		}
		x := httpapi.WirelessDevice{WirelessDevice: d}
		if known {
			s, on := stations[d.MAC]
			// The controller names one address per MAC: an older one of the
			// same phone is not connected.
			on = on && (s.IP == "" || s.IP == d.Address)
			x.Connected = &on
			if on {
				x.SetStation(s.Name, s.AP, s.SSID, s.Band, s.Signal)
			}
		}
		listed[d.Address+" "+d.MAC] = true
		out.Devices = append(out.Devices, x)
	}
	for _, s := range stations {
		ip, err := netip.ParseAddr(s.IP)
		if err != nil || listed[s.IP+" "+s.MAC] || !inRanges(ranges, ip) {
			continue
		}
		on := true
		x := httpapi.WirelessDevice{Connected: &on}
		x.Address, x.MAC, x.State = ip.String(), s.MAC, "unknown"
		x.SetStation(s.Name, s.AP, s.SSID, s.Band, s.Signal)
		out.Devices = append(out.Devices, x)
	}
	sort.Slice(out.Devices, func(i, j int) bool {
		x, _ := netip.ParseAddr(out.Devices[i].Address)
		y, _ := netip.ParseAddr(out.Devices[j].Address)
		if x != y {
			return x.Less(y)
		}
		return out.Devices[i].MAC < out.Devices[j].MAC
	})
	return out
}

func inRanges(ranges []netip.Prefix, a netip.Addr) bool {
	for _, p := range ranges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
