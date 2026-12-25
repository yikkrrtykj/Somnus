// Package wsconfig is the unified Workspace configuration aggregate
// (V2.0-C C2): one versioned document per Workspace revision covering every
// configuration domain, its strict decoding, secret handling, field-level
// redacted diff and side-effect-free pre-flight.
//
// Version terms are kept apart:
//   - SchemaVersion: the aggregate document format (this package);
//   - Config Revision: workspace_config.revision, monotonic per Workspace;
//   - Lifecycle Generation: workspace_lifecycle.generation (C1);
//   - Runtime Applied Revision: what each runtime module verified (C4);
//   - Operation ID: one apply/recovery task (C4).
package wsconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/iperf"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// SchemaVersion is the aggregate document version. Schema 1 bodies (V2.0-A
// Settings) are upgraded on read; nothing is rewritten in place.
const SchemaVersion = 2

// MaxBytes bounds an encoded aggregate.
const MaxBytes = 1 << 20

// Module is a Workspace feature switch with its mappings (Remote OB tunnel
// and Business VLAN display; schema 1 compatible): the workspace type,
// whose Source here also records an operator's change.
type Module = workspace.Module

// Mapping is one configured interface mapping.
type Mapping = workspace.Mapping

// Basics are the descriptive settings.
type Basics struct {
	EventName string `json:"event_name"`
	// Timezone is an IANA zone used for display only; stored times stay UTC
	// and are independent of the UI language.
	Timezone string `json:"timezone,omitempty"`
}

// Bigscreen is the tournament big screen configuration. Its Language is
// the screen's own setting, never an operator's.
type Bigscreen struct {
	Layout      string  `json:"layout"`
	StageGroups [][]int `json:"stage_groups"`
	// TeamSize is the players per team of this event (0: the layout's
	// default; one of the layout's team sizes; Issue #224). D-R03 keeps
	// monitor.players.team_size equal.
	TeamSize int    `json:"team_size,omitempty"`
	Language string `json:"language"`
	// TeamNames (RC.4 F) maps a team number (decimal, "1".."N" of the
	// layout) to its display name. Display metadata only: never an
	// identity, a collection label or a seat; an absent team shows its
	// default "TEAM nn". omitempty keeps existing aggregates canonical.
	TeamNames map[string]string `json:"team_names,omitempty"`
}

// Integration is an optional external platform (LibreNMS).
type Integration struct {
	Enabled  bool            `json:"enabled"`
	URL      string          `json:"url,omitempty"`
	Username string          `json:"username,omitempty"`
	Token    json.RawMessage `json:"token,omitempty"`
	Password json.RawMessage `json:"password,omitempty"`
}

// Integrations groups the optional platforms. The Grafana link (V2.0-E E5)
// is retired: V2 draws every page itself; integrations.grafana and
// integrations.unpoller of an older document are dropped on decode
// (dropRetiredFields).
type Integrations struct {
	LibreNMS Integration `json:"librenms"`
	UniFi    UniFi       `json:"unifi"`
}

// UniFi is the controller the access points are read from (internal/unifi).
// Its APs are pinged and alerted on; nothing is changed on the controller.
type UniFi struct {
	Enabled  bool            `json:"enabled"`
	URL      string          `json:"url,omitempty"`
	Username string          `json:"username,omitempty"`
	Password json.RawMessage `json:"password,omitempty"`
	// Sites by the name the controller shows; empty: all of them.
	Sites     []string `json:"sites,omitempty"`
	VerifyTLS bool     `json:"verify_tls,omitempty"`
}

// Filled reports a controller that is switched on and has something filled
// in. A new event has it on with nothing filled in, which reads no
// controller and is no mistake; one box alone is one.
func (u UniFi) Filled() bool {
	return u.Enabled && (u.URL != "" || u.Username != "" || len(u.Password) > 0)
}

// Notification is the Workspace's Feishu channel and alert rules (V2.0-E
// E3). Webhook (bot token or an allowed https URL) and SignSecret are
// secrets ({"$secret": ...}). Alerts are evaluated and recorded whether or
// not the channel is enabled; Enabled only controls delivery. Without a
// webhook the enabled FeishuBot app posts the cards to its group.
type Notification struct {
	Enabled    bool            `json:"enabled"`
	Webhook    json.RawMessage `json:"webhook,omitempty"`
	SignSecret json.RawMessage `json:"sign_secret,omitempty"`
	Mentions   []string        `json:"mentions,omitempty"`
	// Language of the cards: zh-CN (default) or en-US.
	Language string `json:"language,omitempty"`
	// Categories evaluated (nil: notify.DefaultCategories).
	Categories []string `json:"categories,omitempty"`
	// KnownCategories lists every category that existed when Categories was
	// saved (nil: notify.LegacyCategories). A default category missing from
	// it was added later and is on (notify.EffectiveCategories).
	KnownCategories []string `json:"known_categories,omitempty"`
	// SustainSeconds / RecoverSeconds override the Ping alerts (0: V1's
	// per-class timing, notify.DefaultClasses; 10-3600). RecoverSeconds
	// counts for the AP controller too, whose alert always waits two minutes.
	SustainSeconds int `json:"sustain_seconds,omitempty"`
	RecoverSeconds int `json:"recover_seconds,omitempty"`
	// Network event rules (device syslog, #231; V1 alerts.syslog_alert_types,
	// gateway_macs, gateway_uplink_ports, mac_flap_window_seconds,
	// mac_flap_threshold). NetworkEventKinds nil: syslog.DefaultKinds
	// (storm control off); an empty list turns every kind off and is kept as []
	// when saved. MACFlapWindowSeconds / MACFlapThreshold 0: 60 s / 3.
	NetworkEventKinds    *[]string `json:"network_event_kinds,omitempty"`
	GatewayMACs          []string  `json:"gateway_macs,omitempty"`
	GatewayUplinkPorts   []string  `json:"gateway_uplink_ports,omitempty"`
	MACFlapWindowSeconds int       `json:"mac_flap_window_seconds,omitempty"`
	MACFlapThreshold     int       `json:"mac_flap_threshold,omitempty"`
}

// Notifications groups the saved channels.
type Notifications struct {
	Feishu Notification `json:"feishu"`
	// FeishuBot is the Feishu custom app that answers group commands (V1
	// feishu_bridge). Absent means no bot; a pointer keeps the digest of
	// existing aggregates unchanged.
	FeishuBot *FeishuBot `json:"feishu_bot,omitempty"`
}

// FeishuBot answers "@bot <event> <command>" in one group with inspection
// cards. AppSecret is a secret ({"$secret": ...}). Chat is the group's
// oc_ id or its exact name. Lark selects the open.larksuite.com host.
//
// Pending deletion (V1 DEVICE_PENDING_DELETE): a switch alerting offline
// for 48 hours is put to the group with keep/delete buttons. DeleteApply
// false (the default) is a dry run: "确认删除" only says what would be
// removed. DeleteApply true removes the switch from the configuration
// with the rights of the V2 user DeleteAs, who must be allowed to write
// the configuration; the press is audited with the Feishu operator.
type FeishuBot struct {
	Enabled     bool            `json:"enabled"`
	AppID       string          `json:"app_id,omitempty"`
	AppSecret   json.RawMessage `json:"app_secret,omitempty"`
	Chat        string          `json:"chat,omitempty"`
	Lark        bool            `json:"lark,omitempty"`
	DeleteApply bool            `json:"delete_apply,omitempty"`
	DeleteAs    string          `json:"delete_as,omitempty"`
}

// DHCPSource is the Workspace's DHCP server for the read-only pool view
// (V1 /dhcp; V2.0-D F01/R08). Kind "" disables it; Password and
// EnablePassword are secrets ({"$secret": ...}).
type DHCPSource struct {
	Kind                string          `json:"kind"`
	Address             string          `json:"address,omitempty"`
	Port                int             `json:"port,omitempty"`
	URL                 string          `json:"url,omitempty"`
	Username            string          `json:"username,omitempty"`
	Password            json.RawMessage `json:"password,omitempty"`
	EnablePassword      json.RawMessage `json:"enable_password,omitempty"`
	SSHHostKey          string          `json:"ssh_host_key,omitempty"`
	SSHLegacyAlgorithms bool            `json:"ssh_legacy_algorithms,omitempty"`
	RefreshSeconds      int             `json:"refresh_seconds,omitempty"`
}

// Diagnostics are the operator diagnostics of a Workspace (V1 /dhcp and
// iPerf3). They run only on request; an Apply reloads nothing.
type Diagnostics struct {
	DHCP  DHCPSource     `json:"dhcp"`
	IPerf iperf.Settings `json:"iperf"`
}

// Aggregate is the whole configuration of one Workspace revision.
//
// Collection, Infra and Monitor carry the per-Workspace sections of the
// existing runtime formats (collect.WorkspaceFile without workspace_id,
// infra.WorkspaceFile without workspace_id, ping.WorkspaceFile including
// players and topology) and are validated by those runtimes' own
// validators: the aggregate never re-implements their rules. A nil section
// is not managed by the aggregate.
type Aggregate struct {
	SchemaVersion int             `json:"schema_version"`
	Basics        Basics          `json:"basics"`
	Collection    json.RawMessage `json:"collection,omitempty"`
	Infra         json.RawMessage `json:"infra,omitempty"`
	Monitor       json.RawMessage `json:"monitor,omitempty"`
	RemoteOB      Module          `json:"remote_ob"`
	BusinessVLAN  Module          `json:"business_vlan"`
	Bigscreen     Bigscreen       `json:"bigscreen"`
	Integrations  Integrations    `json:"integrations"`
	Notifications Notifications   `json:"notifications"`
	Diagnostics   Diagnostics     `json:"diagnostics"`
}

// Sections lists the top-level sections in diff and impact order.
var Sections = []string{"basics", "collection", "infra", "monitor", "remote_ob", "business_vlan", "bigscreen", "integrations", "notifications", "diagnostics"}

// Default is the configuration of a new (not imported) Workspace: Remote
// OB and Business VLAN off, no managed runtime sections, AP target
// publication off (it lives in infra.wireless and defaults false). The APs
// are watched as soon as their controller is filled in.
func Default() Aggregate {
	return Aggregate{
		SchemaVersion: SchemaVersion,
		RemoteOB:      Module{Enabled: false, Mappings: []Mapping{}, Source: "v2-default"},
		BusinessVLAN:  Module{Enabled: false, Mappings: []Mapping{}, Source: "v2-default"},
		Bigscreen:     Bigscreen{StageGroups: [][]int{}, Language: "zh-CN"},
		Integrations:  Integrations{UniFi: UniFi{Enabled: true}},
	}
}

// Decode reads a stored body of the given schema version. Schema 1 is
// upgraded losslessly (existing Remote OB / Business VLAN switches and
// mappings keep their values and source).
func Decode(schema int, body []byte) (Aggregate, error) {
	switch schema {
	case 1:
		s, err := workspace.DecodeSettings(1, body)
		if err != nil {
			return Aggregate{}, err
		}
		a := Default()
		a.Basics.EventName = s.EventName
		a.Bigscreen.Layout = s.StageLayout
		if s.StageGroups != nil {
			a.Bigscreen.StageGroups = s.StageGroups
		}
		a.RemoteOB, a.BusinessVLAN = normalizeModule(s.RemoteOB), normalizeModule(s.BusinessVLAN)
		return a, nil
	case SchemaVersion:
		return DecodeStrict(body)
	}
	return Aggregate{}, fmt.Errorf("unsupported configuration schema %d", schema)
}

func normalizeModule(m Module) Module {
	if m.Mappings == nil {
		m.Mappings = []Mapping{}
	}
	if m.Source == "" {
		m.Source = "v2-default"
	}
	return m
}

// DecodeStrict decodes a schema 2 document rejecting unknown fields and
// trailing data.
func DecodeStrict(body []byte) (Aggregate, error) {
	if len(body) > MaxBytes {
		return Aggregate{}, errors.New("configuration exceeds 1 MiB")
	}
	body, err := dropRetiredFields(body)
	if err != nil {
		return Aggregate{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var a Aggregate
	if err := dec.Decode(&a); err != nil {
		return Aggregate{}, err
	}
	if dec.More() {
		return Aggregate{}, errors.New("trailing data")
	}
	if a.SchemaVersion != SchemaVersion {
		return Aggregate{}, fmt.Errorf("schema_version must be %d", SchemaVersion)
	}
	a.RemoteOB, a.BusinessVLAN = normalizeModule(a.RemoteOB), normalizeModule(a.BusinessVLAN)
	if a.Bigscreen.StageGroups == nil {
		a.Bigscreen.StageGroups = [][]int{}
	}
	return a, nil
}

// dropRetiredFields removes integrations.grafana (the retired Grafana link)
// and integrations.unpoller (V2 signs in to the controller itself) from a
// document saved before it was retired, so stored versions, drafts
// and older exports still decode strictly. Anything else is left as is.
func dropRetiredFields(body []byte) ([]byte, error) {
	if !bytes.Contains(body, []byte(`"grafana"`)) && !bytes.Contains(body, []byte(`"unpoller"`)) {
		return body, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return body, nil // the strict decode reports it
	}
	raw, ok := top["integrations"]
	if !ok {
		return body, nil
	}
	var integ map[string]json.RawMessage
	if err := json.Unmarshal(raw, &integ); err != nil {
		return body, nil
	}
	n := len(integ)
	delete(integ, "grafana")
	delete(integ, "unpoller")
	if len(integ) == n {
		return body, nil
	}
	b, err := json.Marshal(integ)
	if err != nil {
		return nil, err
	}
	top["integrations"] = b
	return json.Marshal(top)
}

// Encode returns the canonical encoding (sorted keys, compact): the same
// aggregate always encodes to the same bytes, so its digest is stable.
func Encode(a Aggregate) ([]byte, error) {
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	return canonical(raw)
}

// canonical re-encodes raw with every object's keys sorted (encoding/json
// sorts map keys) and numbers kept exactly as written.
func canonical(raw []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// Digest is the SHA-256 of the canonical encoding.
func Digest(a Aggregate) (string, error) {
	raw, err := Encode(a)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// tree decodes an aggregate into a generic JSON tree (numbers kept exact).
func tree(a Aggregate) (map[string]any, error) {
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	return m, dec.Decode(&m)
}

func fromTree(m map[string]any) (Aggregate, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return Aggregate{}, err
	}
	return DecodeStrict(raw)
}
