package syslog

import (
	"regexp"
	"strings"
)

// Event kinds V1 did not have: the switch's own hardware and address
// problems. The formats are taken from published Cisco IOS / IOS XE logs
// (2960X, 3750, 3650, 3850, 9200/9300); a format that is not listed here is
// kept in the log table and never guessed at.
const (
	KindDuplicateIP = "duplicate_ip"
	KindPower       = "power_supply"
	KindFan         = "fan"
	KindStack       = "stack"
)

var (
	// "%IP-4-DUPADDR: Duplicate address 192.0.2.1 on Vlan100, sourced by 0011.2233.4455"
	dupAddrRE = regexp.MustCompile(`(?i)DUPADDR:\s+Duplicate address\s+([0-9A-Fa-f.:]+)\s+on\s+(\S+),\s+sourced by\s+(` + macRE + `)`)
	// "%PLATFORM_ENV-1-FRU_PS_SIGNAL_FAULTY: ...": the environment
	// facilities, their mnemonic and their text.
	hardwareRE = regexp.MustCompile(`%(PLATFORM_ENV|PLATFORM_FEP|NGWC_PLATFORM_FEP|PLATFORM_THERMAL|IOSXE_PEM|HARDWARE)-[0-7]-([A-Z0-9_]+):\s*(.*)`)
	psSlotRE   = regexp.MustCompile(`(?i)(?:power supply|PEM in slot)\s+(P?\d+|[A-Z])\b`)
	fanSlotRE  = regexp.MustCompile(`(?i)fan(?: in slot)?\s+(P?\d+(?:/\d+)?)\b`)
	memberRE   = regexp.MustCompile(`(?i)^Switch\s+(\d+)\b[^:]*:\s*`)
	// "Switch 1 has been removed from the stack", "Switch 7 has been
	// REMOVED from the stack", "Switch 1 has been added to the stack".
	stackMemberRE = regexp.MustCompile(`(?i)STACKMGR-\d-SWITCH_(?:REMOVED|ADDED):.*?Switch\s+(\d+)\s+has been\s+(removed from|added to)\s+the stack`)
	stackPortRE   = regexp.MustCompile(`(?i)STACKMGR-\d-STACK_LINK_CHANGE:.*?Stack port\s+(\d+)\s+on switch\s+(\d+)\s+is\s+(up|down)\b`)
)

// mayHardware is the literal pre-check of parseHardwareEvent: every message
// it accepts holds one of these.
func (f folded) mayHardware() bool {
	return f.may("DUPADDR:") || f.may("%PLATFORM_") || f.may("%NGWC_PLATFORM_FEP-") ||
		f.may("%IOSXE_PEM-") || f.may("%HARDWARE-") || f.may("STACKMGR-")
}

// parseHardwareEvent parses the address conflict, power supply, fan and
// stack messages. Event.Cleared marks a message that says the part is well
// again.
func parseHardwareEvent(text string) (Event, bool) {
	if m := dupAddrRE.FindStringSubmatch(text); m != nil {
		return Event{Kind: KindDuplicateIP, IP: m[1], Port: cleanIface(m[2]), MAC: FormatMAC(m[3])}, true
	}
	if m := stackMemberRE.FindStringSubmatch(text); m != nil {
		return Event{Kind: KindStack, Member: m[1], Cleared: strings.EqualFold(m[2], "added to")}, true
	}
	if m := stackPortRE.FindStringSubmatch(text); m != nil {
		return Event{Kind: KindStack, Slot: m[1], Member: m[2], Cleared: strings.EqualFold(m[3], "up")}, true
	}
	m := hardwareRE.FindStringSubmatch(text)
	if m == nil {
		return Event{}, false
	}
	mnemonic, body := m[2], strings.TrimSpace(m[3])
	cleared, ok := hardwareState(mnemonic, strings.ToLower(body))
	if !ok {
		return Event{}, false
	}
	ev := Event{Cleared: cleared}
	if mm := memberRE.FindStringSubmatch(body); mm != nil {
		ev.Member, body = mm[1], body[len(mm[0]):]
	}
	slot := psSlotRE
	switch {
	case strings.Contains(mnemonic, "PS_") || strings.HasPrefix(mnemonic, "PEM"):
		ev.Kind = KindPower
	case strings.Contains(mnemonic, "FAN"):
		ev.Kind, slot = KindFan, fanSlotRE
	default:
		return Event{}, false
	}
	if s := slot.FindStringSubmatch(body); s != nil {
		ev.Slot = strings.ToUpper(s[1])
	}
	if !cleared {
		ev.Reason = strings.TrimRight(body, ". ")
	}
	return ev, true
}

// hardwareState tells whether a power supply or fan message reports a
// problem or its end; ok is false for one that says neither.
func hardwareState(mnemonic, body string) (cleared, ok bool) {
	has := func(parts ...string) bool {
		for _, p := range parts {
			if strings.Contains(mnemonic, p) {
				return true
			}
		}
		return false
	}
	switch {
	case has("OVERLOAD"):
		return false, false
	case has("_OIR"):
		switch {
		case strings.Contains(body, "removed"), strings.Contains(body, "powered off"):
			return false, true
		case strings.Contains(body, "inserted"), strings.Contains(body, "powered on"):
			return true, true
		}
		return false, false
	case mnemonic == "PEMOK", mnemonic == "FANOK", has("_SIGNAL_OK", "FAN_OK", "FAN_RECOVER"):
		return true, true
	case mnemonic == "FAN", has("FAIL", "FAULTY", "FAN_ERROR", "NOT_PRESENT", "PS_ACCESS"):
		return false, true
	}
	return false, false
}

// untilCleared: kinds that stay open until a message says the part is well
// again (no port and no repeat tells it).
func untilCleared(kind string) bool {
	return kind == KindPower || kind == KindFan || kind == KindStack
}

// samePart reports whether ev and the open event a are about the same part,
// for a repeat and for a Cleared message alike. A power supply or fan that
// one of the two messages does not number matches any of the same switch
// ("FRU Power Supply is not responding" is followed by "signal on power
// supply 2 is restored"); stack members and stack ports are always numbered.
func (ev Event) samePart(a Event) bool {
	if ev.Kind != a.Kind {
		return false
	}
	if ev.Kind == KindStack {
		return ev.Member == a.Member && ev.Slot == a.Slot
	}
	same := func(x, y string) bool { return x == y || x == "" || y == "" }
	return same(ev.Member, a.Member) && same(ev.Slot, a.Slot)
}
