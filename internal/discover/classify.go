// Package discover finds the switches of an operator's address range by
// SNMP. Only a device whose SNMP identity says it is a switch is admitted:
// an address that merely answers Ping, a printer or an empty address is
// never listed and so never raises an alert.
package discover

import (
	"regexp"
	"strconv"
	"strings"
)

// Identity is one SNMP system-group reading.
type Identity struct {
	Descr, ObjectID, Name string
	// Services is sysServices; 0 when the agent does not report it.
	Services int64
}

// Verdict of one identity.
type Verdict string

// Verdicts. Unknown is an inconclusive reading: it never admits a device
// and never removes one that was confirmed before.
const (
	Switch    Verdict = "switch"
	NotSwitch Verdict = "not_switch"
	Unknown   Verdict = "unknown"
)

// switchVendors are the enterprise numbers of vendors that ship switches.
// The vendor alone never confirms a switch; it enables the sysServices rule.
var switchVendors = map[int]bool{
	9: true, 11: true, 171: true, 207: true, 674: true, 890: true, 1588: true, 1916: true, 2011: true,
	2636: true, 4526: true, 4881: true, 11863: true, 25506: true, 30065: true,
}

// switchMarkers are the words of a system description that name a
// switch and that the word "switch" does not already cover.
var switchMarkers = []string{"catalyst", "nexus", "nx-os", "procurve", "arubaos-switch", "arubaos-cx", "edgeswitch", "powerswitch", "powerconnect"}

var (
	switchWord        = regexp.MustCompile(`(?i)\bswitch\b`)
	ciscoSwitchModel  = regexp.MustCompile(`(?i)\bc(?:1000|2960|3560|3650|3750|3850|9200|9300|9400|9500|9600)[a-z0-9-]*\b`)
	seriesSwitchModel = regexp.MustCompile(`(?i)\bs(?:5130|5560|5720|5735|6520|6720|6800|12500|12700)[a-z0-9-]*\b`)
	// notSwitch: word boundaries keep "ASA" from matching "LAN BASE".
	notSwitch = regexp.MustCompile(`(?i)\b(?:router|isr|asr|asa|firepower|adaptive security|srx|usg|fortigate|fortios|wireless|access point|wlc|aironet|controller|printer|jetdirect|windows|linux|vmware|esxi|server)\b|\bap[- ]?\d`)
)

const (
	serviceDatalink = 2 // bridging
	serviceInternet = 4 // routing
)

// Classify tells what kind of device an identity describes.
func Classify(id Identity) Verdict {
	descr := strings.TrimSpace(id.Descr)
	switch {
	case descr != "" && notSwitch.MatchString(descr):
		return NotSwitch
	case switchDescription(descr):
		return Switch
	case !switchVendors[enterprise(id.ObjectID)], id.Services <= 0:
		return Unknown
	case id.Services&serviceDatalink == 0:
		return NotSwitch
	case id.Services&serviceInternet != 0:
		return Unknown // bridging and routing: no cheap way to be sure
	}
	return Switch
}

func switchDescription(descr string) bool {
	low := strings.ToLower(descr)
	for _, m := range switchMarkers {
		if strings.Contains(low, m) {
			return true
		}
	}
	return switchWord.MatchString(descr) || ciscoSwitchModel.MatchString(descr) || seriesSwitchModel.MatchString(descr)
}

func enterprise(oid string) int {
	rest, ok := strings.CutPrefix(strings.TrimPrefix(strings.TrimSpace(oid), "."), "1.3.6.1.4.1.")
	if !ok {
		return 0
	}
	num, _, _ := strings.Cut(rest, ".")
	n, err := strconv.Atoi(num)
	if err != nil {
		return 0
	}
	return n
}
