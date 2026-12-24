package httpapi

import (
	"net/http"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/players"
)

// WirelessView is the devices in the wireless ranges of a Workspace.
type WirelessView struct {
	// Configured is false without a wireless range.
	Configured bool               `json:"configured"`
	Controller WirelessController `json:"controller"`
	Devices    []WirelessDevice   `json:"devices"`
}

// WirelessController is where the names and APs come from: none, reading,
// ok or error with its reason.
type WirelessController struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// WirelessDevice adds what the controller says about a device. Connected is
// null while the controller does not say.
type WirelessDevice struct {
	players.WirelessDevice
	Connected *bool  `json:"connected"`
	Name      string `json:"name"`
	AP        string `json:"ap"`
	SSID      string `json:"ssid"`
	Signal    *int   `json:"signal_dbm"`
	Band      string `json:"band"` // 2.4, 5 or 6 (GHz)
}

// SetStation fills in what the controller reported.
func (d *WirelessDevice) SetStation(name, ap, ssid, band string, signal int) {
	d.Name, d.AP, d.SSID, d.Band = name, ap, ssid, band
	if signal != 0 {
		d.Signal = &signal
	}
}

func (s *Server) wirelessRoutes() []Route {
	return []Route{{Method: "GET", Path: "/api/v2/workspaces/{ws}/wireless-devices", Scope: ScopeWorkspace, Action: auth.ActionSnapshotRead, Open: true, Handler: s.wirelessDevices}}
}

func (s *Server) wirelessDevices(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if s.deps.Wireless == nil {
		return apperr.New(apperr.CodeUnavailable, "player monitoring is not enabled")
	}
	v := s.deps.Wireless(rc.ws)
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		// Phones are often named after their owner.
		for i := range v.Devices {
			v.Devices[i].Name = ""
		}
		var err error
		if v, err = redactJSON(v, s.alertRedactKey(rc.ws)); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, envelope{Data: v, Meta: &listMeta{Count: len(v.Devices), Source: "arp", AsOf: s.now().UTC().Format(time.RFC3339)}})
	return nil
}
