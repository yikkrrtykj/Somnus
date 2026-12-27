package infra

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// MAC addresses and serials are identity values (inventory.identity_values).
// For readers without that right every MAC in any string of the snapshot —
// values at any depth, object keys, IDs, anomaly codes and free text — is
// replaced by a keyed digest: stable within the process (the same address
// maps to the same token, so the view stays consistent) and not reversible
// without the key, which never leaves the process (B2-R06).
//
// IP addresses are kept, public ones too: who looks at a page has to know
// which device and which Internet line it is about, without an account (the
// venue's decision, 2.2.2). An IPv6 address made of a MAC (link-local, or
// with ff:fe in its interface part) outside the venue's own ranges is
// replaced like one. The event screen shows no address at all (event_wan.go).
//
// Forms covered: MAC as six colon or hyphen separated pairs, Cisco dotted
// triples (aabb.ccdd.eeff), bare 12 hex digits, and such an IPv6 address in
// any textual form (validated by netip). A bare 12-hex token in the value of
// an ID key (*_id, id) is an identifier, not a MAC, and is kept.
var (
	ipv4Pattern    = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	ipv6Candidate  = regexp.MustCompile(`(?i)[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){2,7}(?:(?::|\b)\d{1,3}(?:\.\d{1,3}){3})?`)
	macPattern     = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)
	macDotted      = regexp.MustCompile(`(?i)\b[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}\b`)
	macBarePattern = regexp.MustCompile(`(?i)\b[0-9a-f]{12}\b`)
)

// NewRedactKey returns a key for this run of the program.
func NewRedactKey() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	return key
}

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
	return memoRedact(string(key), s, key, idKey)
}

// redactMemo caches redacted strings process wide: every refresh redacts
// the same keys, addresses and names again, and the result depends only on
// the string, the key and idKey. Two generations bound it: a hit in the
// previous generation is promoted; a full current generation becomes the
// previous one.
var redactMemo struct {
	sync.Mutex
	cur, prev map[memoKey]string
}

type memoKey struct {
	key, s string
	idKey  bool
}

const redactMemoMax = 1 << 15

func memoRedact(ks, s string, key []byte, idKey bool) string {
	mk := memoKey{ks, s, idKey}
	redactMemo.Lock()
	out, ok := redactMemo.cur[mk]
	if !ok {
		if out, ok = redactMemo.prev[mk]; ok {
			memoPutLocked(mk, out)
		}
	}
	redactMemo.Unlock()
	if ok {
		return out
	}
	out = redactIdentity(s, key, idKey)
	redactMemo.Lock()
	memoPutLocked(mk, out)
	redactMemo.Unlock()
	return out
}

func memoPutLocked(mk memoKey, v string) {
	if redactMemo.cur == nil || len(redactMemo.cur) >= redactMemoMax {
		redactMemo.prev, redactMemo.cur = redactMemo.cur, make(map[memoKey]string, 1024)
	}
	redactMemo.cur[mk] = v
}

// redactIdentity replaces every identity form in s. Each pattern runs only
// when s holds the separators every match of it needs (an exact pre-check:
// a skipped pattern could not match).
func redactIdentity(s string, key []byte, idKey bool) string {
	if strings.Count(s, ":") >= 2 {
		s = ipv6Candidate.ReplaceAllStringFunc(s, func(m string) string {
			if strings.Count(m, ":") < 2 {
				return m
			}
			if a, err := netip.ParseAddr(m); err == nil && holdsMAC(a) {
				return token("addr-", strings.ToLower(a.String()), key)
			}
			return m
		})
	}
	if strings.Count(s, ":")+strings.Count(s, "-") >= 5 {
		s = macPattern.ReplaceAllStringFunc(s, func(m string) string { return token("mac-", normalizeMAC(m), key) })
	}
	if strings.Count(s, ".") >= 2 {
		if hexRun(s) >= 4 {
			s = macDotted.ReplaceAllStringFunc(s, func(m string) string { return token("mac-", normalizeMAC(m), key) })
		}
	}
	if !idKey && hexRun(s) >= 12 {
		s = macBarePattern.ReplaceAllStringFunc(s, func(m string) string {
			if n := normalizeMAC(m); n != "" {
				return token("mac-", n, key)
			}
			return m
		})
	}
	return s
}

// holdsMAC reports an IPv6 address that tells the MAC of its device.
func holdsMAC(a netip.Addr) bool {
	if !a.Is6() || a.Is4In6() || ownNetwork(a) {
		return false
	}
	b := a.As16()
	return a.IsLinkLocalUnicast() || b[11] == 0xff && b[12] == 0xfe
}

// withoutAddress replaces the public addresses in s as well.
func withoutAddress(s string, key []byte) string {
	s = ipv6Candidate.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Count(m, ":") < 2 {
			return m
		}
		if a, err := netip.ParseAddr(m); err == nil && a.Is6() && !ownNetwork(a) {
			return token("addr-", strings.ToLower(a.String()), key)
		}
		return m
	})
	return ipv4Pattern.ReplaceAllStringFunc(s, func(m string) string {
		if !validIPv4(m) {
			return m
		}
		if a, ok := ipv4(stripZeros(m)); ok {
			if own, err := netip.ParseAddr(a); err == nil && ownNetwork(own) {
				return m
			}
			return token("addr-", a, key)
		}
		return token("addr-", m, key)
	})
}

// ownNetwork reports an address that means nothing outside the network it
// is used in. A link-local IPv6 address is not one: it is made of the MAC;
// nor is 100.64.0.0/10: a line gets it from its provider.
func ownNetwork(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsPrivate() || a.IsLoopback() || a.Is4() && a.IsLinkLocalUnicast()
}

// hexRun is the longest run of hex digits in s.
func hexRun(s string) int {
	best, run := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' {
			if run++; run > best {
				best = run
			}
		} else {
			run = 0
		}
	}
	return best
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

// redacter is one redaction: the key, also as a string for the memo.
type redacter struct {
	key []byte
	ks  string
}

func (r redacter) str(s string, idKey bool) string {
	if !mayHoldIdentity(s) {
		return s
	}
	return memoRedact(r.ks, s, r.key, idKey)
}

func (r redacter) value(v any, idKey bool) any {
	switch t := v.(type) {
	case string:
		return r.str(t, idKey)
	case []any:
		for i := range t {
			t[i] = r.value(t[i], idKey)
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[r.str(k, false)] = r.value(x, isIDKey(k))
		}
		return out
	}
	return v
}

// RedactString returns the string s as Redact returns the JSON string s
// (a target key, for instance), without the JSON round trip.
func RedactString(s string, key []byte) string {
	if utf8.ValidString(s) {
		return redactString(s, key, false)
	}
	// Marshal replaces each invalid byte: take the long way.
	b, err := json.Marshal(s)
	if err == nil {
		if b, err = Redact(b, key); err == nil {
			var out string
			if json.Unmarshal(b, &out) == nil {
				return out
			}
		}
	}
	return ""
}

// Redact returns body with every identity value replaced.
func Redact(body []byte, key []byte) ([]byte, error) {
	var tree any
	if err := json.Unmarshal(body, &tree); err != nil {
		return nil, err
	}
	return json.Marshal(redacter{key, string(key)}.value(tree, false))
}

// RedactCache redacts the bodies of one republished view (a Workspace's
// topology, Ping or players view): most top-level members, and most
// elements of top-level arrays, repeat byte for byte from one publication
// to the next, so each reuses its redacted form from the previous call
// instead of being decoded, redacted and encoded again. The output is
// always Redact's; a body outside the simple shape (not one valid object,
// a duplicate or escaped member name) goes through Redact itself. Safe
// for concurrent use.
type RedactCache struct {
	mu   sync.Mutex
	key  string
	prev [2]map[string][]byte // [idKey] raw value -> redacted value
}

// Redact returns Redact(body, key) (a nil cache: Redact itself).
func (c *RedactCache) Redact(body, key []byte) ([]byte, error) {
	if c == nil {
		return Redact(body, key)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ks := string(key)
	if ks != c.key {
		c.key, c.prev = ks, [2]map[string][]byte{}
	}
	next := [2]map[string][]byte{make(map[string][]byte, len(c.prev[0])), make(map[string][]byte, len(c.prev[1]))}
	out, ok := c.redactObject(body, redacter{key, ks}, &next)
	if !ok {
		return Redact(body, key)
	}
	c.prev = next
	return out, nil
}

type redMember struct {
	name []byte
	val  []byte
}

func (c *RedactCache) redactObject(body []byte, r redacter, next *[2]map[string][]byte) ([]byte, bool) {
	if !json.Valid(body) {
		return nil, false
	}
	i := skipWS(body, 0)
	if body[i] != '{' {
		return nil, false
	}
	return redactMembers(body[i:valueEnd(body, i)], r, func(raw []byte, idKey bool) ([]byte, bool) {
		if raw[0] == '[' {
			// Elements are cached one by one; the whole array is not
			// (it would hold the body twice).
			return redactElements(raw, func(el []byte) ([]byte, bool) { return c.cached(el, r, idKey, next) })
		}
		return c.cached(raw, r, idKey, next)
	})
}

// cached redacts one value, reusing the previous call's result for the
// same bytes.
func (c *RedactCache) cached(raw []byte, r redacter, idKey bool, next *[2]map[string][]byte) ([]byte, bool) {
	f := 0
	if idKey {
		f = 1
	}
	if v, ok := next[f][string(raw)]; ok {
		return v, true
	}
	if v, ok := c.prev[f][string(raw)]; ok {
		next[f][string(raw)] = v
		return v, true
	}
	v, ok := redactRaw(raw, r, idKey)
	if !ok {
		return nil, false
	}
	if len(v) > 0 && &v[0] == &raw[0] {
		v = bytes.Clone(v) // never keep the caller's body
	}
	next[f][string(raw)] = v
	return v, true
}

// redactRaw returns json.Marshal(r.value(v, idKey)) for the value v that
// raw (valid JSON) decodes to, without building v: objects and arrays are
// walked in place, plain strings and literals are written directly (raw
// itself when unchanged). false: a shape it leaves to the decoder (an
// escaped or duplicate member name, two names redacting to one token, a
// number out of range).
func redactRaw(raw []byte, r redacter, idKey bool) ([]byte, bool) {
	switch raw[0] {
	case '{':
		return redactMembers(raw, r, func(v []byte, id bool) ([]byte, bool) { return redactRaw(v, r, id) })
	case '[':
		return redactElements(raw, func(el []byte) ([]byte, bool) { return redactRaw(el, r, idKey) })
	case '"':
		if in := raw[1 : len(raw)-1]; plainBytes(in) {
			if !mayHoldIdentityBytes(in) {
				return raw, true
			}
			if red := r.str(string(in), idKey); plainName(red) {
				return []byte(`"` + red + `"`), true
			}
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, false
		}
		out, err := json.Marshal(r.str(s, idKey))
		return out, err == nil
	case 't', 'f', 'n':
		return raw, true // true, false, null
	}
	f, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return nil, false
	}
	return appendJSONFloat(nil, f), true
}

// appendJSONFloat appends f as json.Marshal writes a float64.
func appendJSONFloat(b []byte, f float64) []byte {
	format := byte('f')
	if abs := math.Abs(f); abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		format = 'e'
	}
	b = strconv.AppendFloat(b, f, format, -1, 64)
	if format == 'e' {
		// 1e-07 -> 1e-7
		if n := len(b); n >= 4 && b[n-4] == 'e' && b[n-3] == '-' && b[n-2] == '0' {
			b[n-2] = b[n-1]
			b = b[:n-1]
		}
	}
	return b
}

// redactMembers redacts the object raw (valid JSON): member names as
// Redact's map keys (sorted, after redaction), each value by val with the
// name's idKey.
func redactMembers(raw []byte, r redacter, val func([]byte, bool) ([]byte, bool)) ([]byte, bool) {
	var ms []redMember
	size := 2
	for i := skipWS(raw, 1); raw[i] != '}'; {
		end := valueEnd(raw, i)
		name := raw[i+1 : end-1]
		if !plainBytes(name) {
			return nil, false // escaped or not plain: the decoder's
		}
		i = skipWS(raw, skipWS(raw, end)+1) // past ':'
		end = valueEnd(raw, i)
		red := name
		if mayHoldIdentityBytes(name) {
			s := r.str(string(name), false)
			if !plainName(s) {
				return nil, false
			}
			red = []byte(s)
		}
		v, ok := val(raw[i:end], isIDKey(string(name)))
		if !ok {
			return nil, false
		}
		ms = append(ms, redMember{red, v})
		size += len(red) + len(v) + 4
		if i = skipWS(raw, end); raw[i] == ',' {
			i = skipWS(raw, i+1)
		}
	}
	slices.SortFunc(ms, func(a, b redMember) int { return bytes.Compare(a.name, b.name) })
	out := make([]byte, 0, size)
	out = append(out, '{')
	for i, m := range ms {
		if i > 0 {
			if bytes.Equal(m.name, ms[i-1].name) {
				return nil, false // a duplicate name, or two names redacting to one token
			}
			out = append(out, ',')
		}
		out = append(out, '"')
		out = append(out, m.name...)
		out = append(out, '"', ':')
		out = append(out, m.val...)
	}
	return append(out, '}'), true
}

// redactElements redacts the array raw (valid JSON), each element by el.
func redactElements(raw []byte, el func([]byte) ([]byte, bool)) ([]byte, bool) {
	out := append(make([]byte, 0, len(raw)), '[')
	for i := skipWS(raw, 1); raw[i] != ']'; {
		end := valueEnd(raw, i)
		v, ok := el(raw[i:end])
		if !ok {
			return nil, false
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(out, v...)
		if i = skipWS(raw, end); raw[i] == ',' {
			i = skipWS(raw, i+1)
		}
	}
	return append(out, ']'), true
}

// plainBytes: printable ASCII that Marshal writes unchanged in a string
// (nothing escaped, no HTML-escaped character).
func plainBytes(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7e || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return false
		}
	}
	return true
}

// mayHoldIdentityBytes is mayHoldIdentity for the bytes of a plain string.
func mayHoldIdentityBytes(b []byte) bool {
	if len(b) == 30 && b[4] == '-' && b[7] == '-' && b[10] == 'T' && b[13] == ':' && b[16] == ':' && b[19] == '.' && b[29] == 'Z' {
		stamp := true
		for i, c := range b {
			switch i {
			case 4, 7, 10, 13, 16, 19, 29:
				continue
			}
			if c < '0' || c > '9' {
				stamp = false
				break
			}
		}
		if stamp {
			return false
		}
	}
	run := 0
	for _, c := range b {
		switch {
		case c == ':' || c == '.' || c == '-':
			return true
		case c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F':
			if run++; run >= 12 {
				return true
			}
		default:
			run = 0
		}
	}
	return false
}

func skipWS(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// valueEnd is the end of the JSON value starting at b[i]; b is valid JSON
// (json.Valid), so strings, nesting and scalars need no further checks.
func valueEnd(b []byte, i int) int {
	switch b[i] {
	case '"':
		for i++; b[i] != '"'; i++ {
			if b[i] == '\\' {
				i++
			}
		}
		return i + 1
	case '{', '[':
		depth := 0
		for ; ; i++ {
			switch b[i] {
			case '"':
				i = valueEnd(b, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return i + 1
				}
			}
		}
	}
	for i < len(b) && !strings.ContainsRune(",}] \t\n\r", rune(b[i])) {
		i++
	}
	return i
}

// plainName: a member name Marshal writes unchanged between quotes and
// whose order is plain byte order (printable ASCII, nothing escaped).
func plainName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c > 0x7e || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return false
		}
	}
	return true
}

var ipv4Port = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)

// NameWithoutAddress is a typed name without any address in it, "" when
// nothing else is left.
func NameWithoutAddress(s string) string {
	out := ipv4Port.ReplaceAllString(ipv6Candidate.ReplaceAllStringFunc(s, func(m string) string {
		if a, err := netip.ParseAddr(m); err == nil && a.Is6() {
			return ""
		}
		return m
	}), "")
	if out == s {
		return s
	}
	for _, empty := range []string{"()", "（）", "[]"} {
		out = strings.ReplaceAll(out, empty, "")
	}
	return strings.Trim(strings.Join(strings.Fields(out), " "), " -/·,，:：")
}
