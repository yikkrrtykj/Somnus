package infra

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Management addresses (IPv4, IPv6) and MAC addresses are identity values
// (inventory.identity_values). For readers without that right every
// occurrence in any string of the snapshot — values at any depth, object
// keys, IDs, anomaly codes and free text — is replaced by a keyed digest:
// stable within the process (the same address maps to the same token, so
// the view stays consistent) and not reversible without the key, which
// never leaves the process (B2-R06).
//
// Forms covered: dotted IPv4 (leading zeros included, every octet <= 255),
// IPv6 in any textual form (validated by netip, embedded IPv4 included),
// MAC as six colon or hyphen separated pairs, Cisco dotted triples
// (aabb.ccdd.eeff) and bare 12 hex digits. A bare 12-hex token in the
// value of an ID key (*_id, id) is an identifier, not a MAC, and is kept.
var (
	ipv4Pattern    = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	ipv6Candidate  = regexp.MustCompile(`(?i)[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7}(?:(?::|\b)\d{1,3}(?:\.\d{1,3}){3})?`)
	macPattern     = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)
	macDotted      = regexp.MustCompile(`(?i)\b[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}\b`)
	macBarePattern = regexp.MustCompile(`(?i)\b[0-9a-f]{12}\b`)
)

func token(prefix, m string, key []byte) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(m))
	return prefix + hex.EncodeToString(h.Sum(nil)[:6])
}

func validIPv4(m string) bool {
	for _, p := range strings.Split(m, ".") {
		n, err := strconv.Atoi(p)
		if err != nil || n > 255 {
			return false
		}
	}
	return true
}

// isStamp reports a fixed-width timestamp (timefmt: 2006-01-02T15:04:05.000000000Z).
func isStamp(s string) bool {
	if len(s) != 30 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[19] != '.' || s[29] != 'Z' {
		return false
	}
	for i, c := range s {
		switch i {
		case 4, 7, 10, 13, 16, 19, 29:
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// mayHoldIdentity is a cheap pre-check: every covered form has a ':' or
// '.' or '-' separator, or 12 hex digits in a row.
func mayHoldIdentity(s string) bool {
	if isStamp(s) {
		return false
	}
	if strings.ContainsAny(s, ":.-") {
		return true
	}
	run := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' {
			if run++; run >= 12 {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

func redactString(s string, key []byte, idKey bool) string {
	if !mayHoldIdentity(s) {
		return s
	}
	s = ipv6Candidate.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Count(m, ":") < 2 {
			return m
		}
		if a, err := netip.ParseAddr(m); err == nil && a.Is6() {
			return token("addr-", strings.ToLower(a.String()), key)
		}
		return m
	})
	s = macPattern.ReplaceAllStringFunc(s, func(m string) string { return token("mac-", normalizeMAC(m), key) })
	s = macDotted.ReplaceAllStringFunc(s, func(m string) string { return token("mac-", normalizeMAC(m), key) })
	s = ipv4Pattern.ReplaceAllStringFunc(s, func(m string) string {
		if !validIPv4(m) {
			return m
		}
		if a, ok := ipv4(stripZeros(m)); ok {
			return token("addr-", a, key)
		}
		return token("addr-", m, key)
	})
	if !idKey {
		s = macBarePattern.ReplaceAllStringFunc(s, func(m string) string {
			if n := normalizeMAC(m); n != "" {
				return token("mac-", n, key)
			}
			return m
		})
	}
	return s
}

// stripZeros turns 010.001.002.003 into 10.1.2.3 (one token per address
// whatever its spelling).
func stripZeros(m string) string {
	parts := strings.Split(m, ".")
	for i, p := range parts {
		n, _ := strconv.Atoi(p)
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

func isIDKey(k string) bool { return k == "id" || strings.HasSuffix(k, "_id") }

// redactor redacts the strings of one document, remembering each result
// (the same address, ID or code repeats across a snapshot).
type redactor struct {
	key  []byte
	memo [2]map[string]string // by idKey
}

func (r *redactor) str(s string, idKey bool) string {
	i := 0
	if idKey {
		i = 1
	}
	if v, ok := r.memo[i][s]; ok {
		return v
	}
	v := redactString(s, r.key, idKey)
	r.memo[i][s] = v
	return v
}

// Redact returns body with every address replaced. It rewrites only the
// string literals of the JSON document, in place, instead of decoding it
// into a generic tree and encoding it again (4.5 times faster on a
// 200-device snapshot): object keys keep their order and numbers their
// exact text. A string is an ID value when its object key is an ID key,
// or when it is inside an array that is such a value.
func Redact(body []byte, key []byte) ([]byte, error) {
	if !json.Valid(body) {
		return nil, errors.New("redact: invalid JSON")
	}
	r := &redactor{key: key, memo: [2]map[string]string{{}, {}}}
	out := make([]byte, 0, len(body))
	type frame struct {
		obj   bool
		idKey bool   // an array's elements are ID values
		key   string // an object's current key
	}
	stack := []frame{{}}
	idValue := func(top frame) bool {
		if top.obj {
			return isIDKey(top.key)
		}
		return top.idKey
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch c {
		case '{', '[':
			stack = append(stack, frame{obj: c == '{', idKey: idValue(stack[len(stack)-1])})
			out = append(out, c)
			continue
		case '}', ']':
			stack = stack[:len(stack)-1]
			out = append(out, c)
			continue
		case '"':
		default:
			out = append(out, c)
			continue
		}
		j, esc := i+1, false
		for ; body[j] != '"'; j++ {
			if body[j] == '\\' {
				esc = true
				j++
			}
		}
		lit := body[i : j+1]
		var str string
		if esc {
			if err := json.Unmarshal(lit, &str); err != nil {
				return nil, err
			}
		} else {
			str = string(lit[1 : len(lit)-1])
		}
		k := j + 1
		for k < len(body) && (body[k] == ' ' || body[k] == '\n' || body[k] == '\t' || body[k] == '\r') {
			k++
		}
		top := &stack[len(stack)-1]
		var red string
		if top.obj && k < len(body) && body[k] == ':' {
			top.key = str
			red = r.str(str, false)
		} else {
			red = r.str(str, idValue(*top))
		}
		if red == str {
			out = append(out, lit...)
		} else {
			b, err := json.Marshal(red)
			if err != nil {
				return nil, err
			}
			out = append(out, b...)
		}
		i = j
	}
	return out, nil
}
