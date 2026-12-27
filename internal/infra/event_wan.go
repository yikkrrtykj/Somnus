package infra

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"time"
)

// Event screen WAN projection (V2.0-D F01; V1 bigscreen WAN panel). It is the
// only WAN data an unauthenticated event screen receives: line name, role,
// RX/TX rate, state and the 15-minute trend. It carries no line key (the
// key holds the firewall address), no address, MAC, device or port, no
// capacity source, no diagnostics. The body is passed through the address
// redaction as well, so an address typed into a line name never reaches
// the screen.

// EventWANLine is one line on the event screen.
type EventWANLine struct {
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
	// State: ok, stale (last value, ageing), unknown (no trusted rate).
	State string `json:"state"`
	// Probe: the line's gateway probe state (up, degraded, down, stale,
	// unknown, none); a down probe is a failed line (VB-03).
	Probe string   `json:"probe"`
	RXBPS *float64 `json:"rx_bps"`
	TXBPS *float64 `json:"tx_bps"`
	// SampleAt is when the counters behind both rates were read.
	SampleAt *string `json:"sample_at"`
	RXTrend  []Point `json:"rx_trend"`
	TXTrend  []Point `json:"tx_trend"`
	// RC.4 E1: the line's gateway Ping (the isp_gateway probe on its
	// gateway address; null without a probe or a trusted sample) and the
	// utilization of the trusted capacity (null when the capacity is
	// unknown: never guessed).
	ProbeRTTms     *float64 `json:"probe_rtt_ms"`
	ProbeRTTMeanMs *float64 `json:"probe_rtt_mean_ms"`
	ProbeLoss      *float64 `json:"probe_loss"`
	RXUtilization  *float64 `json:"rx_utilization"`
	TXUtilization  *float64 `json:"tx_utilization"`
	// HasProbe reports a configured gateway probe (its history is served
	// by the event trend under the line's slot).
	HasProbe bool `json:"has_probe"`
	// ProbeNewest: the probes ProbeRTTms ends with, for the curve beside it.
	ProbeNewest []ProbePoint `json:"probe_newest,omitempty"`
}

// ProbePoint is one probe as a trend point: [unix seconds, rtt ms | null,
// loss 0 or 1].
type ProbePoint [3]*float64

// EventProbePoints are probes as the event screen draws them.
func EventProbePoints(ps []Probe) []ProbePoint {
	var out []ProbePoint
	for _, p := range ps {
		at, lost := float64(p.At.UnixMilli())/1000, 1.0
		var rtt *float64
		if p.RTTms != nil {
			v := math.Round(*p.RTTms*100) / 100
			rtt, lost = &v, 0
		}
		out = append(out, ProbePoint{&at, rtt, &lost})
	}
	return out
}

// EventServer is one game server on the event screen (RC.4 E3/E4: the
// V1 SERVER_PING / infra-srv-ping targets, in configuration order). It
// carries the configured name only: never the address. The Ping target chosen
// for the screens follows them, with no name when it has only an address. State is the
// gateway verdict (up, degraded, down, stale, unknown); a server that
// stays down stays down (no player grace).
type EventServer struct {
	Name      string   `json:"name"`
	State     string   `json:"state"`
	RTTms     *float64 `json:"rtt_ms"`
	RTTMeanMs *float64 `json:"rtt_mean_ms"`
	Loss      *float64 `json:"loss"`
	// Newest: the probes RTTms ends with, for the curve beside it.
	Newest []ProbePoint `json:"newest,omitempty"`
}

// EventPing is the target chosen on the Ping page for the big screens, as the
// Ping view has it (a DNS server mostly). Key holds its address and never
// leaves the server.
type EventPing struct {
	Key    string
	Server EventServer
}

// chosenAfter reports whether chosen is a row of its own after the servers:
// a game server that was chosen is there already.
func chosenAfter(chosen *EventPing, servers []string) bool {
	return chosen != nil && !slices.Contains(servers, chosen.Key)
}

// EventWAN is the event screen's WAN panel.
type EventWAN struct {
	Lines []EventWANLine `json:"lines"`
	// Total is stated only when every counted line has a rate.
	TotalRXBPS *float64 `json:"total_rx_bps"`
	TotalTXBPS *float64 `json:"total_tx_bps"`
	Complete   bool     `json:"complete"`
	BuiltAt    string   `json:"built_at"`
	ValidUntil string   `json:"valid_until,omitempty"`
	// Infra is the infrastructure health of the same snapshot the
	// infrastructure view reads (key targets only, never APs or players),
	// so the event screen header and that view agree (UX-02). Counts
	// only: no target names or addresses.
	Infra EventInfra `json:"infra_health"`
	// Servers are the game servers (RC.4 E4).
	Servers []EventServer `json:"servers"`
	// ProbeSlotsID identifies the probe behind each line and server slot
	// (keyed digest: no address can be read from it). The event trend
	// carries the same ID; a trend of other slots is never drawn (R03).
	ProbeSlotsID string `json:"probe_slots_id"`
	// Source is the Prometheus source state of the snapshot: ok, partial
	// (some requests failed), error (a domain could not be read) or
	// unconfigured (nothing asked). The screen shows it instead of a
	// constant "live" badge (UX-03).
	Source string `json:"source"`
}

// EventInfra is the infrastructure health counts of the event screen.
type EventInfra struct {
	Total   int `json:"total"`
	Normal  int `json:"normal"`
	Down    int `json:"down"`
	Unknown int `json:"unknown"`
	// ValidUntil is the gateway verdict's expiry (the WAN panel has its
	// own): after it the screen counts nothing as healthy.
	ValidUntil string `json:"valid_until,omitempty"`
}

// sourceOf folds the per-domain source states of s: any error wins, then
// partial; ok when at least one domain was read; unconfigured otherwise.
func sourceOf(s *Snapshot) string {
	out := "unconfigured"
	for _, st := range s.Sources {
		switch st.State {
		case "error":
			return "error"
		case "partial":
			out = "partial"
		case "ok":
			if out == "unconfigured" {
				out = "ok"
			}
		}
	}
	return out
}

func eventLineState(q string) string {
	switch q {
	case "ok", "ok_inventory_stale":
		return "ok"
	case "stale":
		return "stale"
	}
	return "unknown"
}

// eventLineShown reports whether a line is on the event screen: the current
// logical lines (V1 shows every configured line). HA member views,
// historical, duplicate and ambiguous lines never are; an unbound line is
// shown by name with state unknown and no rate or trend.
func eventLineShown(l Line) bool {
	return l.State != LineHistorical && l.Observation == ObservationLogical && l.DuplicateOf == "" && !l.Ambiguous
}

// EventWANOf projects the event-screen WAN lines of s, and chosen after the
// game servers (nil: none).
func EventWANOf(s *Snapshot, chosen *EventPing) EventWAN {
	out := EventWAN{Lines: []EventWANLine{}, BuiltAt: s.BuiltAt, Source: sourceOf(s),
		Infra: EventInfra{Total: s.Summary.InfraTotal, Normal: s.Summary.InfraUp, Down: s.Summary.InfraDown, Unknown: s.Summary.InfraUnknown}}
	for _, d := range s.Summary.Domains {
		switch d.Domain {
		case "wan":
			out.ValidUntil = d.ValidUntil
		case "gateway":
			out.Infra.ValidUntil = d.ValidUntil
		}
	}
	out.ProbeSlotsID = EventProbeSlotsID(s, chosen)
	probes := map[string]GatewayResult{}
	out.Servers = []EventServer{}
	for _, g := range s.Gateways {
		switch g.Kind {
		case "isp_gateway":
			probes[g.Address] = g
		case "server":
			out.Servers = append(out.Servers, EventServer{Name: g.Name, State: g.State, RTTms: g.RTTms, RTTMeanMs: g.RTTMeanMs, Loss: g.Loss, Newest: EventProbePoints(g.Newest)})
		}
	}
	if _, servers := EventProbeKeys(s, nil); chosenAfter(chosen, servers) {
		out.Servers = append(out.Servers, chosen.Server)
	}
	for _, l := range s.WAN.Lines {
		if !eventLineShown(l.Line) {
			continue
		}
		kl := EventWANLine{Name: l.Name, Role: l.Role, State: eventLineState(l.Quality), Probe: l.Probe, RXTrend: []Point{}, TXTrend: []Point{}}
		if g, ok := probes[l.Gateway]; ok && l.Gateway != "" {
			kl.HasProbe, kl.ProbeRTTms, kl.ProbeRTTMeanMs, kl.ProbeLoss = true, g.RTTms, g.RTTMeanMs, g.Loss
			kl.ProbeNewest = EventProbePoints(g.Newest)
		}
		if !l.Counted() {
			kl.State = "unknown"
		}
		if kl.State != "unknown" {
			kl.RXBPS, kl.TXBPS = l.In.BPS, l.Out.BPS
			if kl.SampleAt = l.In.SampleAt; kl.SampleAt == nil {
				kl.SampleAt = l.Out.SampleAt
			}
			kl.RXUtilization, kl.TXUtilization = l.InUtilization, l.OutUtilization
			if l.In.Points != nil {
				kl.RXTrend = l.In.Points
			}
			if l.Out.Points != nil {
				kl.TXTrend = l.Out.Points
			}
		}
		out.Lines = append(out.Lines, kl)
	}
	if s.WAN.Total.Complete {
		out.Complete, out.TotalRXBPS, out.TotalTXBPS = true, s.WAN.Total.InBPS, s.WAN.Total.OutBPS
	}
	return out
}

// EventProbeKeys returns the ping history keys of the event screen's probes
// in screen order: one per shown WAN line ("" without a gateway probe) and
// one per game server, then chosen. Keys hold addresses: they never leave the
// server.
func EventProbeKeys(s *Snapshot, chosen *EventPing) (lines, servers []string) {
	probes := map[string]string{}
	for _, g := range s.Gateways {
		switch g.Kind {
		case "isp_gateway":
			probes[g.Address] = g.Job
		case "server":
			servers = append(servers, g.Job+"|"+g.Address)
		}
	}
	for _, l := range s.WAN.Lines {
		if !eventLineShown(l.Line) {
			continue
		}
		k := ""
		if job := probes[l.Gateway]; l.Gateway != "" && job != "" {
			k = job + "|" + l.Gateway
		}
		lines = append(lines, k)
	}
	if chosenAfter(chosen, servers) {
		servers = append(servers, chosen.Key)
	}
	return lines, servers
}

// hideAddresses takes the addresses out of the names somebody typed: this
// screen is handed to people outside the venue's team.
func (k *EventWAN) hideAddresses(key []byte) {
	for i := range k.Lines {
		k.Lines[i].Name = withoutAddress(k.Lines[i].Name, key)
	}
	for i := range k.Servers {
		k.Servers[i].Name = withoutAddress(k.Servers[i].Name, key)
	}
}

// EventWANBody returns the redacted event-screen WAN body of ws with the
// snapshot's version, configuration generation and validity.
func (r *Runtime) EventWANBody(ws string, chosen *EventPing) (body json.RawMessage, version, gen int64, builtAt, validUntil time.Time, ok bool) {
	full, _, ok := r.GetPair(ws)
	if !ok || full.Snapshot == nil {
		return nil, 0, 0, time.Time{}, time.Time{}, false
	}
	s := full.Snapshot
	k := EventWANOf(s, chosen)
	k.hideAddresses(r.redactKey)
	raw, err := json.Marshal(k)
	if err != nil {
		return nil, 0, 0, time.Time{}, time.Time{}, false
	}
	red, err := Redact(raw, r.redactKey)
	if err != nil {
		return nil, 0, 0, time.Time{}, time.Time{}, false
	}
	return red, s.Sequence, s.ConfigGeneration, parseStamp(s.BuiltAt), parseStamp(k.ValidUntil), true
}

// probeSlotSalt keys EventProbeSlotsID (per process: the ID only has to
// match between the event WAN projection and the trend of one server).
var probeSlotSalt = func() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}()

// EventProbeSlotsID returns a keyed digest of the event screen's probe of
// every line and server slot, in order, and of the configuration
// generation (RC.4 R03): any configuration change (a server renamed, an
// address handed to another server) gives a new ID, so a trend read
// before it is never drawn after it.
func EventProbeSlotsID(s *Snapshot, chosen *EventPing) string {
	lines, servers := EventProbeKeys(s, chosen)
	h := hmac.New(sha256.New, probeSlotSalt)
	h.Write([]byte("G\x00" + strconv.FormatInt(s.ConfigGeneration, 10) + "\n"))
	for _, k := range lines {
		h.Write([]byte("L\x00" + k + "\n"))
	}
	for _, k := range servers {
		h.Write([]byte("S\x00" + k + "\n"))
	}
	return "slots-" + hex.EncodeToString(h.Sum(nil)[:12])
}
