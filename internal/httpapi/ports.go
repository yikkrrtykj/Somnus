package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/auth"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/notify"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porterrors"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/porthistory"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/syslog"
)

// Ports, the devices on them, their traffic limits, and what happened on
// the site. Reading is open like the pages; MACs are identity values and
// are tokens for a visitor. Setting a limit, muting and acknowledging are
// configuration writes (Admin / Operator) and audited.

// PortsView is what the application knows of ports.
type PortsView interface {
	Find(ctx context.Context, ws, query string) (porthistory.Lookup, error)
	PortDetail(ctx context.Context, ws, port string, from, to time.Time) (PortDetail, error)
	DevicePorts(ctx context.Context, ws, device string, from, to time.Time) (DevicePorts, error)
	PortLoads(ctx context.Context, ws string) (PortLoads, error)
	PortLimits(ctx context.Context, ws string) ([]PortLimit, error)
	SetPortLimit(ctx context.Context, ws, actor, port string, in, out *float64) error
	SiteRecords(ctx context.Context, ws string, from, to time.Time) ([]SiteRecord, error)
	APs(ctx context.Context, ws string) (APList, error)
}

// PortState is the current state of a port. A nil value is not known.
type PortState struct {
	porthistory.Port
	// Status: up, down, shut (on purpose) or unknown.
	Status      string   `json:"status"`
	SpeedMbps   *float64 `json:"speed_mbps"`
	InBPS       *float64 `json:"in_bps"`
	OutBPS      *float64 `json:"out_bps"`
	Utilization *float64 `json:"utilization"` // fraction of the speed, the busier direction
	// Peer is the known device at the other end of the cable, and Uplink
	// that it leads to the core.
	PeerID   string `json:"peer_id,omitempty"`
	Peer     string `json:"peer,omitempty"`
	PeerPort string `json:"peer_port,omitempty"`
	Uplink   bool   `json:"uplink,omitempty"`
	// PoE is set for a port that can power a device, where one port is
	// shown or a switch is.
	PoE *PortPoE `json:"poe,omitempty"`
}

// PortPoE is the power over Ethernet of a port: State is on, off, idle (no
// device that wants power) or fault. Watts is what the device draws, nil
// when the switch does not say.
type PortPoE struct {
	State string   `json:"state"`
	Watts *float64 `json:"watts"`
}

// Hardware are the parts of a switch, read every ten minutes.
type Hardware struct {
	At           string      `json:"at"`
	Temperatures []Part      `json:"temperatures"`
	Fans         []Part      `json:"fans"`
	Supplies     []Part      `json:"supplies"`
	PoE          []PoESupply `json:"poe"`
}

// Part is a temperature, a fan or a power supply. State is ok, warning or
// failed; Celsius and Limit are set for a temperature.
type Part struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Celsius *int   `json:"celsius,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}

// PoESupply is what one stack member can give its ports and gives, in watts.
type PoESupply struct {
	Member int  `json:"member"`
	Watts  int  `json:"watts"`
	Used   int  `json:"used"`
	OK     bool `json:"ok"`
}

// PortLimit is a traffic limit with its port as it is now.
type PortLimit struct {
	PortState
	InMbps    *float64 `json:"in_mbps"`
	OutMbps   *float64 `json:"out_mbps"`
	UpdatedAt string   `json:"updated_at"`
}

// PortDetail is one port and what was on it in the asked period.
type PortDetail struct {
	Port   PortState          `json:"port"`
	Stays  []porthistory.Stay `json:"stays"`
	More   bool               `json:"more"`
	Events []syslog.PortEvent `json:"events"`
	Limit  *porthistory.Limit `json:"limit"`
	// Errors tells what kind of errors were counted: of the port itself, or
	// of the members of an aggregate that had some.
	Errors []PortErrors `json:"error_sources"`
}

// PortErrors are the reads of the error counters of one port.
type PortErrors struct {
	PortID string `json:"port_id"`
	Port   string `json:"port"`
	// Member: the port belongs to the aggregate that was asked for. Total
	// is what it counted in the period then.
	Member bool              `json:"member"`
	Total  *float64          `json:"total,omitempty"`
	Reads  []porterrors.Read `json:"reads"`
}

// DevicePort is one row of a device's port table.
type DevicePort struct {
	PortState
	Kind string `json:"kind"`
	LAG  string `json:"lag_port_id,omitempty"`
	// Errors and Discards are the packets counted in the asked period.
	Errors   *float64 `json:"errors"`
	Discards *float64 `json:"discards"`
	// ErrorsLasting: they go on, or there are many (infra.LastingErrors).
	ErrorsLasting bool               `json:"errors_lasting"`
	Here          []porthistory.Stay `json:"here"`
	HereMore      int                `json:"here_more"`
	Limited       bool               `json:"limited"`
}

// Optic is the received power of a fibre port.
type Optic struct {
	Port string  `json:"port"`
	DBm  float64 `json:"dbm"`
	OK   bool    `json:"ok"`
}

// DevicePorts is the port table of one switch.
type DevicePorts struct {
	Ports  []DevicePort       `json:"ports"`
	Events []syslog.PortEvent `json:"events"`
	Optics []Optic            `json:"optics"`
	// Hardware is nil until it was read, or when the switch does not tell.
	Hardware *Hardware `json:"hardware"`
	// Addresses are what its logs come from.
	Addresses []string `json:"addresses"`
}

// PortLoads is the way to the core of each switch.
type PortLoads struct {
	Uplinks map[string]PortState `json:"uplinks"` // by device
}

// SiteRecord is something that happened and is no alert: new_device,
// moved, config_changed, restarted, or of an AP ap_channel (Text is the band
// in GHz), ap_restarted or ap_upgraded.
type SiteRecord struct {
	At       string `json:"at"`
	Kind     string `json:"kind"`
	Subject  string `json:"subject"`
	DeviceID string `json:"device_id,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	PortID   string `json:"port_id,omitempty"`
	Text     string `json:"text,omitempty"`
}

// APList are the access points of the controller.
type APList struct {
	Controller WirelessController `json:"controller"`
	APs        []AP               `json:"aps"`
	Trend      []APTrendPoint     `json:"trend"`
}

// AP is one access point.
type AP struct {
	Name     string    `json:"name"`
	Model    string    `json:"model"`
	Address  string    `json:"address"`
	State    string    `json:"state"` // Ping: up, degraded, down, unknown
	Online   bool      `json:"online"`
	RTTMs    *float64  `json:"rtt_ms"`
	Clients  int       `json:"clients"`
	Uptime   *int64    `json:"uptime_seconds"`
	Radios   []APRadio `json:"radios"`
	DeviceID string    `json:"device_id"`
	Device   string    `json:"device"`
	PortID   string    `json:"port_id"`
	Port     string    `json:"port"`
}

// APRadio is one radio: Band is 2.4, 5 or 6. Busy is the share of time the
// channel is in use (0..1), nil when the controller does not say.
type APRadio struct {
	Band    string   `json:"band"`
	Channel int      `json:"channel"`
	Busy    *float64 `json:"busy"`
	Clients int      `json:"clients"`
}

// APTrendPoint is the number of devices on the WiFi at a time.
type APTrendPoint struct {
	At      string `json:"at"`
	Clients int    `json:"clients"`
}

func portRoutes(s *Server) []Route {
	const ws = "/api/v2/workspaces/{ws}"
	return []Route{
		{Method: "GET", Path: ws + "/port-lookup", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: s.portLookup},
		{Method: "GET", Path: ws + "/ports/{port}/history", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: s.portHistory},
		{Method: "GET", Path: ws + "/switches/{device}/ports", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: s.devicePorts},
		{Method: "GET", Path: ws + "/port-loads", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Handler: s.portLoads},
		{Method: "GET", Path: ws + "/port-limits", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Handler: s.portLimits},
		{Method: "PUT", Path: ws + "/ports/{port}/limit", Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: s.setPortLimit},
		{Method: "GET", Path: ws + "/access-points", Scope: ScopeWorkspace, Action: auth.ActionSnapshotRead, Open: true, Handler: s.accessPoints},
		{Method: "GET", Path: ws + "/alert-history", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Costly: true, Handler: s.alertHistory},
		{Method: "GET", Path: ws + "/alert-mutes", Scope: ScopeWorkspace, Action: auth.ActionMetricsRead, Open: true, Handler: withService(s.notifyService, s.alertMutes)},
		{Method: "POST", Path: ws + "/alert-mutes", Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: withService(s.notifyService, s.addAlertMute)},
		{Method: "DELETE", Path: ws + "/alert-mutes/{id}", Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: withService(s.notifyService, s.endAlertMute)},
		{Method: "PUT", Path: ws + "/alerts/{id}/ack", Scope: ScopeWorkspace, Action: auth.ActionConfigWrite, Handler: withService(s.notifyService, s.ackAlert)},
	}
}

func (s *Server) portsView() (PortsView, error) {
	if s.deps.Ports == nil {
		return nil, apperr.New(apperr.CodeUnavailable, "switch monitoring is not enabled")
	}
	return s.deps.Ports, nil
}

// maxPeriod bounds the period of a history read.
const maxPeriod = 7 * 24 * time.Hour

func (s *Server) period(r *http.Request) (from, to time.Time, err error) {
	q := r.URL.Query()
	if from, err = time.Parse(time.RFC3339, q.Get("start")); err == nil {
		to, err = time.Parse(time.RFC3339, q.Get("end"))
	}
	if err != nil || !from.Before(to) || to.Sub(from) > maxPeriod || to.After(s.now().Add(time.Minute)) {
		return from, to, apperr.New(apperr.CodeBadRequest, "start and end must be RFC 3339, increasing, not in the future and at most 7 days apart")
	}
	return from, to, nil
}

// sendIdentity writes v, with MACs and the like as tokens for a caller
// without identity-value rights.
func sendIdentity[T any](s *Server, w http.ResponseWriter, rc *requestContext, v T, err error) error {
	if err != nil {
		return err
	}
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		if v, err = redactJSON(v, s.alertRedactKey(rc.ws)); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, envelope{Data: v})
	return nil
}

func (s *Server) portLookup(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	q := r.URL.Query().Get("q")
	if q == "" || len(q) > 128 {
		return apperr.New(apperr.CodeBadRequest, "q must be 1 to 128 bytes")
	}
	v, err := p.Find(r.Context(), rc.ws, q)
	return sendIdentity(s, w, rc, v, err)
}

func (s *Server) portHistory(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	from, to, err := s.period(r)
	if err != nil {
		return err
	}
	v, err := p.PortDetail(r.Context(), rc.ws, r.PathValue("port"), from, to)
	return sendIdentity(s, w, rc, v, err)
}

func (s *Server) devicePorts(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	from, to, err := s.period(r)
	if err != nil {
		return err
	}
	v, err := p.DevicePorts(r.Context(), rc.ws, r.PathValue("device"), from, to)
	return sendIdentity(s, w, rc, v, err)
}

func (s *Server) portLoads(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	v, err := p.PortLoads(r.Context(), rc.ws)
	return sendIdentity(s, w, rc, v, err)
}

func (s *Server) portLimits(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	list, err := p.PortLimits(r.Context(), rc.ws)
	return sendIdentity(s, w, rc, map[string][]PortLimit{"limits": list}, err)
}

func (s *Server) setPortLimit(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	var req struct {
		InMbps  *float64 `json:"in_mbps"`
		OutMbps *float64 `json:"out_mbps"`
	}
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	if err := p.SetPortLimit(r.Context(), rc.ws, rc.principal.ID, r.PathValue("port"), req.InMbps, req.OutMbps); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"port_id": r.PathValue("port"), "in_mbps": req.InMbps, "out_mbps": req.OutMbps}})
	return nil
}

func (s *Server) accessPoints(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	p, err := s.portsView()
	if err != nil {
		return err
	}
	v, err := p.APs(r.Context(), rc.ws)
	return sendIdentity(s, w, rc, v, err)
}

// AlertHistory is what happened in a period.
type AlertHistory struct {
	Events  []notify.Event `json:"events"`
	Records []SiteRecord   `json:"records"`
}

func (s *Server) alertHistory(w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	svc, err := s.notifyService()
	if err != nil {
		return err
	}
	from, to, err := s.period(r)
	if err != nil {
		return err
	}
	v := AlertHistory{Records: []SiteRecord{}}
	if v.Events, err = svc.Between(r.Context(), rc.ws, from, to); err != nil {
		return err
	}
	if s.deps.Ports != nil {
		if v.Records, err = s.deps.Ports.SiteRecords(r.Context(), rc.ws, from, to); err != nil {
			return err
		}
	}
	if !rc.principal.Can(auth.ActionIdentityValuesRead, rc.ws) {
		// Who logged in to a switch from where.
		for i := range v.Records {
			if v.Records[i].Kind != "ap_channel" { // the band
				v.Records[i].Text = ""
			}
		}
	}
	return sendIdentity(s, w, rc, v, nil)
}

func (s *Server) alertMutes(svc *notify.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	list, err := svc.Mutes(r.Context(), rc.ws, s.now())
	return sendIdentity(s, w, rc, map[string][]notify.Mute{"mutes": list}, err)
}

func (s *Server) addAlertMute(svc *notify.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req notify.MuteRequest
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	return reply(svc.AddMute(r.Context(), rc.ws, rc.principal.ID, req, s.now())).send(w, http.StatusOK)
}

func (s *Server) endAlertMute(svc *notify.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	if err := svc.EndMute(r.Context(), rc.ws, rc.principal.ID, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) ackAlert(svc *notify.Service, w http.ResponseWriter, r *http.Request, rc *requestContext) error {
	var req struct {
		Acked bool `json:"acked"`
	}
	if err := decodeJSON(r, w, &req); err != nil {
		return err
	}
	if err := svc.Ack(r.Context(), rc.ws, rc.principal.ID, r.PathValue("id"), req.Acked, s.now()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"id": r.PathValue("id"), "acked": req.Acked}})
	return nil
}
