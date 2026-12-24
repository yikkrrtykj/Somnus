package infra

import (
	"encoding/json"
	"strings"
	"testing"
)

// B2-R06: every MAC form is replaced, in values and in map keys, with stable
// tokens; IP addresses, ids, timestamps and counters are kept.
func TestRedactHidesMACsOnly(t *testing.T) {
	key := []byte("k")
	in := map[string]any{
		"v4": "192.0.2.1", "in_text": "target 198.51.100.7:9116 down", "cgnat": "100.64.3.9",
		"v6": "2001:db8::1", "v6mapped": "::ffff:203.0.113.9",
		"v6mac":   "2001:db8::a8bb:ccff:fedd:ee06",
		"v6link":  "fe80::a8bb:ccff:fedd:ee07",
		"mac":     "AA:BB:CC:DD:EE:FF",
		"machy":   "aa-bb-cc-dd-ee-01",
		"macdot":  "aabb.ccdd.ee02",
		"macbare": "aabbccddee03",
		"keys":    map[string]any{"192.0.2.66": 1, "aa:bb:cc:dd:ee:04": 2},
		"list":    []any{"203.0.113.10", map[string]any{"x": "aa:bb:cc:dd:ee:ff"}},
		"line_id": "wan:aabbccddee05",
		"at":      "2026-11-20T11:00:00.000000000Z",
		"count":   123456789012,
	}
	body, _ := json.Marshal(in)
	out, err := Redact(body, key)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, leak := range []string{"aa:bb", "AA:BB", "aa-bb", "aabb.ccdd", "aabbccddee03", "ccff", "fe80"} {
		if strings.Contains(s, leak) {
			t.Errorf("leak %q in %s", leak, s)
		}
	}
	var got map[string]any
	json.Unmarshal(out, &got)
	for _, k := range []string{"v4", "in_text", "cgnat", "v6", "v6mapped", "line_id", "at"} {
		if got[k] != in[k] {
			t.Errorf("%s changed to %v", k, got[k])
		}
	}
	if !strings.Contains(s, `"192.0.2.66"`) || !strings.Contains(s, `"203.0.113.10"`) || got["count"].(float64) != 123456789012 {
		t.Errorf("values changed: %s", s)
	}
	if !strings.HasPrefix(got["mac"].(string), "mac-") || got["mac"] == got["machy"] || got["mac"] != got["list"].([]any)[1].(map[string]any)["x"] {
		t.Errorf("tokens: %v", got)
	}
	// Same input, same token; another key, another token.
	again, _ := Redact(body, key)
	other, _ := Redact(body, []byte("other"))
	if string(again) != s || string(other) == s {
		t.Error("tokens not stable per key")
	}
}

// The fast path never skips a string holding an identity form.
func TestRedactFastPathKeepsCoverage(t *testing.T) {
	for _, s := range []string{"2001:db8::1", "aa-bb-cc-dd-ee-ff", "aabb.ccdd.eeff", "xaabbccddeeffx", "aabbccddeeff",
		"2026-11-20T11:00:00.000000000Z 192.0.2.1"} {
		if !mayHoldIdentity(s) {
			t.Errorf("fast path skips %q", s)
		}
	}
	for _, s := range []string{"2026-11-20T11:00:00.000000000Z", "healthy", "wan_line"} {
		if mayHoldIdentity(s) {
			t.Errorf("fast path scans %q", s)
		}
	}
}
