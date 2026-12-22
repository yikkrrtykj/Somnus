// Package syslog receives network device syslog (UDP) and turns Cisco-style
// security events into alert signals (V2 parity with V1's
// librenms+grafana/network_syslog.py and the syslog watcher of
// alertmanager-feishu-bridge.py).
//
// Contract:
//   - only datagrams from addresses in the collection plan are accepted;
//     anything else is counted and dropped, never stored or evaluated;
//   - parsing, priorities, the correlation window, the MAC flap threshold
//     and the gateway MAC rules are V1's;
//   - port events recover when the port comes up and stays clear for the
//     recover period (V1 SYSLOG_RECOVER_STABLE_SECONDS); events V1 never
//     recovered (MAC flap, storm, native VLAN mismatch) recover after a
//     quiet period with no repeat;
//   - an address conflict recovers after a longer quiet period; power
//     supply, fan and stack events recover when the switch logs that the
//     part is back and it stays so for the recover period.
package syslog

import (
	"regexp"
	"strconv"
	"strings"
)

// Event kinds (V1 SYSLOG_ALERT_TYPES).
const (
	KindNativeVLAN = "native_vlan_mismatch"
	KindMACFlap    = "mac_flap"
	KindErrDisable = "errdisable"
	KindBPDUGuard  = "bpduguard"
	KindLoopback   = "loopback"
	KindStorm      = "storm_control"
)

// Kinds lists every kind; DefaultKinds are evaluated when none are
// configured (V1 default: storm control off; the kinds of hardware.go on).
var (
	Kinds = []string{KindNativeVLAN, KindMACFlap, KindErrDisable, KindBPDUGuard, KindLoopback, KindStorm,
		KindDuplicateIP, KindPower, KindFan, KindStack}
	DefaultKinds = []string{KindNativeVLAN, KindMACFlap, KindErrDisable, KindBPDUGuard, KindLoopback,
		KindDuplicateIP, KindPower, KindFan, KindStack}
)

// Frame is one received syslog message.
type Frame struct {
	// Severity is the RFC 5424 severity 0 (emergency) .. 7 (debug); -1
	// when the message has no priority.
	Severity int
	// Text is the message without the <PRI> prefix.
	Text string
}

// ParseFrame splits the <PRI> prefix off a datagram. Control characters
// are replaced and the text is trimmed; it never fails.
func ParseFrame(b []byte) Frame {
	s := string(b)
	f := Frame{Severity: -1}
	if strings.HasPrefix(s, "<") {
		if end := strings.IndexByte(s, '>'); end > 1 && end <= 4 {
			if pri, err := strconv.Atoi(s[1:end]); err == nil && pri >= 0 && pri <= 191 {
				f.Severity = pri & 7
				s = s[end+1:]
			}
		}
	}
	if !printableASCII(s) {
		s = cleanText(s)
	}
	f.Text = strings.TrimSpace(s)
	return f
}

// printableASCII reports whether s holds only printable ASCII (0x20..0x7e):
// such text is already valid UTF-8 without control characters, so
// cleanText would return it unchanged.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// cleanText replaces invalid UTF-8 and control characters.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

const macRE = `[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){5}|[0-9A-Fa-f]{4}(?:\.[0-9A-Fa-f]{4}){2}|[0-9A-Fa-f]{12}`

var (
	macFlapRE    = regexp.MustCompile(`(?i)MACFLAP_NOTIF:\s+Host\s+(` + macRE + `)\s+in\s+vlan\s+(\d+)\s+is\s+flapping\s+between\s+port\s+(\S+)\s+and\s+port\s+(\S+)`)
	nativeVLANRE = regexp.MustCompile(`(?i)NATIVE_VLAN_MISMATCH:\s+Native VLAN mismatch discovered on\s+(\S+)\s+\((\d+)\),\s+with\s+(.+?)\s+(\S+)\s+\((\d+)\)`)
	errDisableRE = regexp.MustCompile(`(?i)ERR_?DISABLE:\s+(.+?)\s+error detected on\s+(\S+),\s+putting\s+\S+\s+in err-disable state`)
	bpduGuardRE  = regexp.MustCompile(`(?i)(?:BPDUGUARD|BPDU Guard).*?(?:port|interface)\s+(\S+)`)
	stormRE      = regexp.MustCompile(`(?i)(?:STORM_CONTROL|storm-control|storm control).*?(?:on|interface)\s+(\S+)`)
	loopbackRE   = regexp.MustCompile(`(?i)LOOP_BACK_DETECTED.*?(?:on|interface)\s+(\S+)`)
	linkStateRE  = regexp.MustCompile(`(?i)(?:LINK-\d+-\w+|LINEPROTO-\d+-UPDOWN):\s+(?:Line protocol on\s+)?Interface\s+(\S+),\s+changed state to\s+(administratively down|up|down)`)
)

// Event is one parsed network security event (V1 parse_network_syslog_event).
type Event struct {
	Kind string
	Port string // the affected port (native VLAN: the local port)
	// Native VLAN mismatch.
	LocalVLAN, PeerDevice, PeerPort, PeerVLAN string
	// MAC flap.
	MAC, VLAN, PortA, PortB string
	// Err-disable reason; power supply and fan: the switch's own words.
	Reason string
	// IP is the address in conflict; MAC is then the other device's.
	IP string
	// Member is the stack member (switch number) and Slot its power
	// supply, fan or stack port ("" when the message names none).
	Member, Slot string
	// Cleared: the message says that the problem is over.
	Cleared bool
}

// LinkState is a link / line protocol change.
type LinkState struct {
	Port  string
	State string // up, down, administratively down
}

// folded is a message upper-cased for the literal pre-checks below. The
// pre-checks only run on ASCII text: there a case-insensitive pattern
// matches exactly the ASCII case variants of its literals, so a message
// without a pattern's literal cannot match it. Other text (where (?i)
// also folds characters such as U+212A KELVIN SIGN onto K) always goes
// through the patterns.
type folded struct {
	up    string
	ascii bool
}

func fold(text string) folded {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return folded{}
		}
	}
	b := make([]byte, len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		b[i] = c
	}
	return folded{up: string(b), ascii: true}
}

// may reports whether the message may contain lit (an upper-case ASCII
// literal); always true for text the pre-checks do not cover.
func (f folded) may(lit string) bool { return !f.ascii || strings.Contains(f.up, lit) }

// parseLinkState is ParseLinkState with the literal pre-check: every
// link-state message says "changed state to".
func parseLinkState(text string, f folded) (LinkState, bool) {
	if !f.may("CHANGED STATE TO") {
		return LinkState{}, false
	}
	return ParseLinkState(text)
}

// parseEvent is ParseEvent with literal pre-checks; it returns what
// ParseEvent returns for every text.
func parseEvent(text string, f folded) (Event, bool) {
	if !f.ascii {
		return ParseEvent(text)
	}
	if f.may("NATIVE_VLAN_MISMATCH:") {
		if m := nativeVLANRE.FindStringSubmatch(text); m != nil {
			return Event{Kind: KindNativeVLAN, Port: cleanIface(m[1]), LocalVLAN: m[2],
				PeerDevice: strings.TrimSpace(m[3]), PeerPort: cleanIface(m[4]), PeerVLAN: m[5]}, true
		}
	}
	if f.may("MACFLAP_NOTIF:") {
		if m := macFlapRE.FindStringSubmatch(text); m != nil {
			return Event{Kind: KindMACFlap, MAC: FormatMAC(m[1]), VLAN: m[2], PortA: cleanIface(m[3]), PortB: cleanIface(m[4])}, true
		}
	}
	if f.may("ERROR DETECTED ON") {
		if m := errDisableRE.FindStringSubmatch(text); m != nil {
			return Event{Kind: KindErrDisable, Port: cleanIface(m[2]), Reason: strings.TrimSpace(m[1])}, true
		}
	}
	// ASCII text: strings.ToUpper and strings.ToLower are the ASCII case
	// mappings, so the upper-cased text answers the lower-case checks.
	if strings.Contains(f.up, "BPDUGUARD") || strings.Contains(text, "BPDU Guard") {
		e := Event{Kind: KindBPDUGuard}
		if m := bpduGuardRE.FindStringSubmatch(text); m != nil {
			e.Port = cleanIface(m[1])
		}
		return e, true
	}
	if strings.Contains(f.up, "STORM_CONTROL") || strings.Contains(f.up, "STORM-CONTROL") || strings.Contains(f.up, "STORM CONTROL") {
		e := Event{Kind: KindStorm}
		if m := stormRE.FindStringSubmatch(text); m != nil {
			e.Port = cleanIface(m[1])
		}
		return e, true
	}
	if strings.Contains(f.up, "LOOP_BACK_DETECTED") {
		e := Event{Kind: KindLoopback}
		if m := loopbackRE.FindStringSubmatch(text); m != nil {
			e.Port = cleanIface(m[1])
		}
		return e, true
	}
	if f.mayHardware() {
		return parseHardwareEvent(text)
	}
	return Event{}, false
}

// ParseLinkState parses a LINK / LINEPROTO up-down message.
func ParseLinkState(text string) (LinkState, bool) {
	m := linkStateRE.FindStringSubmatch(text)
	if m == nil {
		return LinkState{}, false
	}
	return LinkState{Port: cleanIface(m[1]), State: strings.ToLower(m[2])}, true
}

// ParseEvent parses a network security event; ok is false for any other
// message. The match order is V1's.
func ParseEvent(text string) (Event, bool) {
	if m := nativeVLANRE.FindStringSubmatch(text); m != nil {
		return Event{Kind: KindNativeVLAN, Port: cleanIface(m[1]), LocalVLAN: m[2],
			PeerDevice: strings.TrimSpace(m[3]), PeerPort: cleanIface(m[4]), PeerVLAN: m[5]}, true
	}
	if m := macFlapRE.FindStringSubmatch(text); m != nil {
		return Event{Kind: KindMACFlap, MAC: FormatMAC(m[1]), VLAN: m[2], PortA: cleanIface(m[3]), PortB: cleanIface(m[4])}, true
	}
	if m := errDisableRE.FindStringSubmatch(text); m != nil {
		return Event{Kind: KindErrDisable, Port: cleanIface(m[2]), Reason: strings.TrimSpace(m[1])}, true
	}
	upper := strings.ToUpper(text)
	if strings.Contains(upper, "BPDUGUARD") || strings.Contains(text, "BPDU Guard") {
		e := Event{Kind: KindBPDUGuard}
		if m := bpduGuardRE.FindStringSubmatch(text); m != nil {
			e.Port = cleanIface(m[1])
		}
		return e, true
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "storm_control") || strings.Contains(lower, "storm-control") || strings.Contains(lower, "storm control") {
		e := Event{Kind: KindStorm}
		if m := stormRE.FindStringSubmatch(text); m != nil {
			e.Port = cleanIface(m[1])
		}
		return e, true
	}
	if strings.Contains(upper, "LOOP_BACK_DETECTED") {
		e := Event{Kind: KindLoopback}
		if m := loopbackRE.FindStringSubmatch(text); m != nil {
			e.Port = cleanIface(m[1])
		}
		return e, true
	}
	return parseHardwareEvent(text)
}

// priority is V1 network_event_priority: a higher event on the same port
// within the correlation window suppresses a lower one.
func priority(kind string) int {
	switch kind {
	case KindNativeVLAN:
		return 3
	case KindLoopback:
		return 2
	case KindErrDisable, KindBPDUGuard:
		return 1
	}
	return 0
}

// IsBPDU reports a BPDU guard event, reported as one or as an err-disable
// whose reason names BPDU (V1 is_bpdu_event).
func (e Event) IsBPDU() bool {
	return e.Kind == KindBPDUGuard || (e.Kind == KindErrDisable && strings.Contains(strings.ToLower(e.Reason), "bpdu"))
}

// NormalizeMAC returns the 12 lowercase hex digits of a MAC, or "".
func NormalizeMAC(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
			b.WriteRune(r)
		case r >= 'A' && r <= 'F':
			b.WriteRune(r + ('a' - 'A'))
		case r == ':' || r == '.' || r == '-':
		default:
			return ""
		}
	}
	if b.Len() != 12 {
		return ""
	}
	return b.String()
}

// FormatMAC formats a MAC as aa:bb:cc:dd:ee:ff (unparseable input is kept).
func FormatMAC(s string) string {
	m := NormalizeMAC(s)
	if m == "" {
		return strings.TrimSpace(s)
	}
	parts := make([]string, 6)
	for i := range parts {
		parts[i] = m[2*i : 2*i+2]
	}
	return strings.Join(parts, ":")
}

func cleanIface(s string) string { return strings.TrimRight(strings.TrimSpace(s), ".,;:") }

var ifacePrefixes = [][2]string{
	{"hundredgigabitethernet", "hu"},
	{"twentyfivegigabitethernet", "twe"},
	{"fortygigabitethernet", "fo"},
	{"tengigabitethernet", "te"},
	{"gigabitethernet", "gi"},
	{"fastethernet", "fa"},
	{"port-channel", "po"},
	{"portchannel", "po"},
}

// NormalizeIface is V1 normalize_iface_key: long and short interface names
// compare equal (GigabitEthernet1/0/1 == Gi1/0/1).
func NormalizeIface(s string) string {
	t := strings.ReplaceAll(strings.ToLower(cleanIface(s)), " ", "")
	for _, p := range ifacePrefixes {
		if strings.HasPrefix(t, p[0]) {
			return p[1] + t[len(p[0]):]
		}
	}
	return t
}
