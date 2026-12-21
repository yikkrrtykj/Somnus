package snmp

import "github.com/yikkrrtykj/monitor-autoconfig/internal/identity"

// normMAC is identity.NormalizeMAC with a fast path for a MAC already in
// canonical form (six lower-case hex pairs joined by colons, as macText
// writes it): that is returned as is, without allocating. Every FDB and
// ARP row of every refresh is normalised, and the reads deliver canonical
// MACs.
func normMAC(s string) string {
	if canonicalMAC(s) {
		return s
	}
	return identity.NormalizeMAC(s)
}

// NormalizeMAC is identity.NormalizeMAC without allocating for a MAC
// already in canonical form (what the FDB and ARP reads deliver).
func NormalizeMAC(s string) string { return normMAC(s) }

func canonicalMAC(s string) bool {
	if len(s) != 17 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i%3 == 2 {
			if c != ':' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// usableMAC is identity.UsableChassisMAC for a MAC normMAC returned (""
// or canonical): not zero, broadcast or multicast (the group bit is the
// low bit of the first octet, i.e. of its second hex digit).
func usableMAC(norm string) bool {
	if norm == "" || norm == "00:00:00:00:00:00" || norm == "ff:ff:ff:ff:ff:ff" {
		return false
	}
	c := norm[1]
	var n byte
	if c >= 'a' {
		n = c - 'a' + 10
	} else {
		n = c - '0'
	}
	return n&1 == 0
}
