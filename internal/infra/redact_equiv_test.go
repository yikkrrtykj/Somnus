package infra

import (
	"encoding/json"
	"maps"
	"math"
	"math/rand"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// refRedactString is the redaction before the pre-checks and the memo
// (every pattern on every candidate string), kept as the reference.
func refRedactString(s string, key []byte, idKey bool) string {
	if !mayHoldIdentity(s) {
		return s
	}
	s = ipv6Candidate.ReplaceAllStringFunc(s, func(m string) string {
		if strings.Count(m, ":") < 2 {
			return m
		}
		if a, err := netip.ParseAddr(m); err == nil && a.Is6() && !ownNetwork(a) {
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
			if own, err := netip.ParseAddr(a); err == nil && ownNetwork(own) {
				return m
			}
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

func refRedactValue(v any, key []byte, idKey bool) any {
	switch t := v.(type) {
	case string:
		return refRedactString(t, key, idKey)
	case []any:
		for i := range t {
			t[i] = refRedactValue(t[i], key, idKey)
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[refRedactString(k, key, false)] = refRedactValue(x, key, isIDKey(k))
		}
		return out
	}
	return v
}

func refRedact(body, key []byte) ([]byte, error) {
	var tree any
	if err := json.Unmarshal(body, &tree); err != nil {
		return nil, err
	}
	return json.Marshal(refRedactValue(tree, key, false))
}

var redactFragments = []string{
	"192.0.2.1", "010.001.002.003", "256.1.1.1", "1.2.3", "1.2.3.4.5", "1234.1.1.1", "10.7.0.1", "1.2.3.4-rc",
	"2001:db8::1", "::ffff:203.0.113.9", "fe80::1%eth0", "a:b", "::", "1:2:3:4:5:6:7:8", "abcd:ef01::", "[2001:db8::2]:443",
	"AA:BB:CC:DD:EE:FF", "aa-bb-cc-dd-ee-01", "aabb.ccdd.ee02", "aabbccddee03", "AABBCCDDEE0F", "abcdef0123456789", "0123456789ab",
	"infra-ap-ping|", "player-ping|", "custom:", "wan:", "T1-S2", "-", ":", ".", "|", " ", "_", "x", "ab", "abcd", "abcd.", "dead.beef.cafe",
	"2026-11-20T11:00:00.000000000Z", "port_not_edge", "Gi1/0/1", "sw-1", "-:-:-:-:-", "a-b-c-d-e-f", "aa:bb-cc:dd-ee:ff", "é", "\u2028",
}

func randomIdentityText(r *rand.Rand) string {
	var b strings.Builder
	for n := r.Intn(6); n >= 0; n-- {
		b.WriteString(redactFragments[r.Intn(len(redactFragments))])
	}
	return b.String()
}

// The pre-checks and the memo never change a redaction: randomized
// strings (identity forms, near misses and separators glued together) and
// bodies redact exactly as the reference, cold and from the memo.
func TestRedactMatchesReference(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	keys := [][]byte{[]byte("k"), []byte("other"), nil}
	changed := 0
	for i := 0; i < 20000; i++ {
		s := randomIdentityText(r)
		key := keys[i%len(keys)]
		for _, id := range []bool{false, true} {
			want := refRedactString(s, key, id)
			if want != s {
				changed++
			}
			for pass := 0; pass < 2; pass++ { // cold, then memoised
				if got := redactString(s, key, id); got != want {
					t.Fatalf("redactString(%q, %q, %v) pass %d = %q, want %q", s, key, id, pass, got, want)
				}
			}
		}
	}
	if changed < 10000 {
		t.Fatalf("only %d of 40000 cases redact anything", changed)
	}
	for i := 0; i < 2000; i++ {
		tree := map[string]any{}
		for n := r.Intn(8); n >= 0; n-- {
			k := randomIdentityText(r)
			if r.Intn(3) == 0 {
				k += "_id"
			}
			switch r.Intn(4) {
			case 0:
				tree[k] = randomIdentityText(r)
			case 1:
				tree[k] = []any{randomIdentityText(r), map[string]any{"id": randomIdentityText(r), randomIdentityText(r): 1.5}}
			case 2:
				tree[k] = r.Float64() * 1e6
			default:
				tree[k] = map[string]any{"line_id": randomIdentityText(r), "address": randomIdentityText(r)}
			}
		}
		body, err := json.Marshal(tree)
		if err != nil {
			t.Fatal(err)
		}
		key := keys[i%len(keys)]
		want, err1 := refRedact(body, key)
		got, err2 := Redact(body, key)
		if err1 != nil || err2 != nil || string(got) != string(want) {
			t.Fatalf("Redact(%s):\n got %s %v\nwant %s %v", body, got, err2, want, err1)
		}
	}
}

// The memo stays bounded: it never holds more than two generations.
func TestRedactMemoBounded(t *testing.T) {
	key := []byte("bound")
	for i := 0; i < 3*redactMemoMax; i++ {
		_ = redactString("10.0."+string(rune('a'+i%26))+"."+strings.Repeat("1", 1+i%3)+"-"+strconv.Itoa(i), key, false)
	}
	redactMemo.Lock()
	n := len(redactMemo.cur) + len(redactMemo.prev)
	redactMemo.Unlock()
	if n > 2*redactMemoMax {
		t.Fatalf("memo holds %d entries", n)
	}
}

// RedactString equals the JSON round trip through Redact (ping keys),
// invalid UTF-8 included.
func TestRedactStringMatchesJSONRoundTrip(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	key := []byte("k")
	for i := 0; i < 5000; i++ {
		s := randomIdentityText(r)
		if i%50 == 0 {
			s += "\xff\xfe10.0.0.1"
		}
		b, _ := json.Marshal(s)
		rb, err := refRedact(b, key)
		if err != nil {
			t.Fatal(err)
		}
		var want string
		if err := json.Unmarshal(rb, &want); err != nil {
			t.Fatal(err)
		}
		if got := RedactString(s, key); got != want {
			t.Fatalf("RedactString(%q) = %q, want %q", s, got, want)
		}
	}
}

func randomTree(r *rand.Rand, depth int) any {
	switch n := r.Intn(9); {
	case n == 0:
		return nil
	case n == 1:
		return r.Intn(2) == 0
	case n == 2:
		return float64(r.Intn(1e6)) / 8
	case n <= 4 || depth > 2:
		return randomIdentityText(r)
	case n <= 6:
		var a []any
		for k := r.Intn(5); k > 0; k-- {
			a = append(a, randomTree(r, depth+1))
		}
		return a
	default:
		m := map[string]any{}
		for k := r.Intn(5); k > 0; k-- {
			name := randomIdentityText(r)
			if r.Intn(4) == 0 {
				name += "_id"
			}
			m[name] = randomTree(r, depth+1)
		}
		return m
	}
}

// namesCollide reports two names of one object in v redacting to one token.
func namesCollide(v any, key []byte) bool {
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			if namesCollide(x, key) {
				return true
			}
		}
	case map[string]any:
		seen := map[string]bool{}
		for k, x := range t {
			red := refRedactString(k, key, false)
			if seen[red] || namesCollide(x, key) {
				return true
			}
			seen[red] = true
		}
	}
	return false
}

// RedactCache returns exactly Redact's bytes across a sequence of
// republished bodies that change a little each time (reused members and
// array elements), for changing keys and for bodies it hands to Redact.
func TestRedactCacheMatchesRedact(t *testing.T) {
	for _, seed := range []int64{5, 6, 7, 8} {
		redactCacheSequence(t, seed)
	}
}

func redactCacheSequence(t *testing.T, seed int64) {
	t.Helper()
	r := rand.New(rand.NewSource(seed))
	var c RedactCache
	keys := [][]byte{[]byte("k"), []byte("k"), []byte("k"), []byte("other")}
	body := map[string]any{"targets": []any{}, "workspace_id": "ws-a", "nodes": []any{}}
	for i := 0; i < 2000; i++ {
		// Mutate: replace, add or drop a member or an array element.
		switch r.Intn(4) {
		case 0:
			body[randomIdentityText(r)] = randomTree(r, 0)
		case 1:
			arr, _ := body["targets"].([]any)
			if len(arr) > 30 || len(arr) > 0 && r.Intn(2) == 0 {
				arr[r.Intn(len(arr))] = randomTree(r, 1)
			} else {
				arr = append(arr, randomTree(r, 1))
			}
			body["targets"] = arr
		case 2:
			// Sorted: the seed alone decides the sequence of bodies.
			for _, k := range slices.Sorted(maps.Keys(body)) {
				if len(body) > 12 || r.Intn(4) == 0 {
					delete(body, k)
				}
			}
		default:
			body["device_id"] = randomIdentityText(r)
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		key := keys[i%len(keys)]
		want, err1 := refRedact(raw, key)
		got, err2 := c.Redact(raw, key)
		if err1 == nil && err2 == nil && string(got) != string(want) && namesCollide(body, key) {
			// Two spellings of one address as names of one object: Redact
			// keeps the value of either, whichever the map yields last. Any
			// of the reference's outcomes is right.
			for try := 0; try < 1000 && string(got) != string(want); try++ {
				want, err1 = refRedact(raw, key)
			}
		}
		if (err1 == nil) != (err2 == nil) || string(got) != string(want) {
			t.Fatalf("step %d: RedactCache(%s):\n got %s %v\nwant %s %v", i, raw, got, err2, want, err1)
		}
	}
	for _, raw := range []string{`[1,"10.0.0.1"]`, `"10.0.0.1"`, `null`, `{"a":1,"a":2}`, `{"a":1} x`, `{"<b>":"10.0.0.1"}`, `{"é":"aa:bb:cc:dd:ee:ff"}`,
		`{"x":[1e400]}`, `{`, ` { "a" : [ 1 , "2001:db8::1" ] } `, `{"a":{"x":1,"x":2}}`, `{"a":[{"x":"10.0.0.1","x":"10.0.0.2"}]}`,
		`{"a":"<b>&10.0.0.1","b":"\u003c10.0.0.1","c":"\u00e9 aa:bb:cc:dd:ee:ff","d":"\ud800x","e":"tab\there"}`,
		`{"n":[1.50,1e2,-0,12345678901234567890,1e-7,0.000001,1e21,-1.5e-300],"m":{"k":[true,false,null,{}]}}`,
		`{"a":{"10.0.0.1":{"line_id":"aabbccddee05","id":"aabbccddee06"},"\u0041":1},"z":[[["10.1.1.1"]]]}`, `{"a":{"b":1e400}}`, `{}`, `{"a":[]}`} {
		want, err1 := refRedact([]byte(raw), []byte("k"))
		got, err2 := c.Redact([]byte(raw), []byte("k"))
		if (err1 == nil) != (err2 == nil) || string(got) != string(want) {
			t.Fatalf("RedactCache(%s) = %s %v, want %s %v", raw, got, err2, want, err1)
		}
	}
}

// A view-shaped body takes the in-place path (its members and elements
// are kept for the next call), not the fallback.
func TestRedactCacheKeepsViewMembers(t *testing.T) {
	var c RedactCache
	body := []byte(`{"workspace_id":"ws-a","targets":[{"key":"infra-ap-ping|203.0.113.7","address":"203.0.113.7","rtt_ms":1.5},{"key":"player-ping|10.9.0.11","address":"10.9.0.11","rtt_ms":null}],"version":3}`)
	want, _ := refRedact(body, []byte("k"))
	got, err := c.Redact(body, []byte("k"))
	if err != nil || string(got) != string(want) {
		t.Fatalf("got %s %v, want %s", got, err, want)
	}
	if n := len(c.prev[0]) + len(c.prev[1]); n != 4 { // two elements, version, workspace_id
		t.Fatalf("kept %d values: %v %v", n, c.prev[0], c.prev[1])
	}
}

// The in-place helpers agree with what they stand for: number encoding
// with json.Marshal, the byte pre-check with mayHoldIdentity.
func TestRedactCacheHelpers(t *testing.T) {
	r := rand.New(rand.NewSource(19))
	for i := 0; i < 200000; i++ {
		var f float64
		switch i % 4 {
		case 0:
			f = math.Float64frombits(r.Uint64())
		case 1:
			f = float64(r.Int63()) * math.Pow(10, float64(r.Intn(60)-30))
		case 2:
			f = float64(r.Intn(2000)-1000) / float64(1+r.Intn(64))
		default:
			f = r.NormFloat64() * math.Pow(10, float64(r.Intn(44)-22))
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		want, _ := json.Marshal(f)
		if got := appendJSONFloat(nil, f); string(got) != string(want) {
			t.Fatalf("appendJSONFloat(%v) = %s, want %s", f, got, want)
		}
	}
	for _, f := range []float64{0, math.Copysign(0, -1), 1e-6, 9.999999e-7, 1e21, 9.99999e20, 5e-324, math.MaxFloat64} {
		want, _ := json.Marshal(f)
		if got := appendJSONFloat(nil, f); string(got) != string(want) {
			t.Fatalf("appendJSONFloat(%v) = %s, want %s", f, got, want)
		}
	}
	for i := 0; i < 50000; i++ {
		s := randomIdentityText(r)
		if i%3 == 0 {
			s = "2026-11-20T11:00:00.000000000Z"[:r.Intn(31)] + s[:r.Intn(len(s)+1)]
		}
		if !plainBytes([]byte(s)) {
			continue
		}
		if got, want := mayHoldIdentityBytes([]byte(s)), mayHoldIdentity(s); got != want {
			t.Fatalf("mayHoldIdentityBytes(%q) = %v, want %v", s, got, want)
		}
	}
}

// The memo and a shared cache stay exact under concurrent use.
func TestRedactConcurrent(t *testing.T) {
	var c RedactCache
	bodies := make([][]byte, 8)
	wants := make([][]byte, 8)
	r := rand.New(rand.NewSource(23))
	for i := range bodies {
		bodies[i], _ = json.Marshal(map[string]any{"targets": []any{randomTree(r, 1), randomTree(r, 1)}, "key": randomIdentityText(r)})
		wants[i], _ = refRedact(bodies[i], []byte("k"))
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				n := (g + i) % len(bodies)
				got, err := c.Redact(bodies[n], []byte("k"))
				if err != nil || string(got) != string(wants[n]) {
					t.Errorf("concurrent RedactCache: %s, want %s", got, wants[n])
					return
				}
				if got, _ := Redact(bodies[n], []byte("k")); string(got) != string(wants[n]) {
					t.Errorf("concurrent Redact: %s, want %s", got, wants[n])
					return
				}
			}
		}()
	}
	wg.Wait()
}
