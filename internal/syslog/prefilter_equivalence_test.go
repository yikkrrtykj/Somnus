package syslog

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"
)

// parseFrameReference is ParseFrame as it was before the printable-ASCII
// shortcut.
func parseFrameReference(b []byte) Frame {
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
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	f.Text = strings.TrimSpace(s)
	return f
}

// fragments are pieces of the messages the patterns look for, mixed with
// noise, odd case, control bytes and non-ASCII text (including characters
// that case-insensitive patterns fold onto ASCII letters).
var fragments = []string{
	"%CDP-4-NATIVE_VLAN_MISMATCH: ", "Native VLAN mismatch discovered on ", "GigabitEthernet1/0/7 (10)", ", with ", "SW-B ", "Gi1/0/9 (20).",
	"%SW_MATM-4-MACFLAP_NOTIF: ", "Host ", "0011.2233.4455", "00:11:22:33:44:55", " in vlan 10 is flapping between port ", "Gi1/0/3", " and port ", "Gi1/0/48",
	"%PM-4-ERR_DISABLE: ", "%PM-4-ERRDISABLE: ", "bpduguard", "link-flap", " error detected on ", "Gi1/0/5", ", putting ", " in err-disable state",
	"%SPANTREE-2-BLOCK_BPDUGUARD: ", "BPDU Guard", "bpdu guard", "Received BPDU on port ", "interface ", "Fa0/1",
	"%STORM_CONTROL-3-FILTERED: ", "storm-control", "Storm Control", "A packet storm was detected on ", "Gi1/0/11.",
	"%ETHCNTR-3-LOOP_BACK_DETECTED: ", "loop_back_detected", "Keepalive packet loop-back detected on ",
	"%IP-4-DUPADDR: ", "Duplicate address ", "192.0.2.1", " on ", "Vlan100", ", sourced by ",
	"%PLATFORM_ENV-1-FRU_PS_ACCESS: ", "%PLATFORM_FEP-6-FRU_PS_OIR: ", "%PLATFORM_THERMAL-1-FRU_FAN_FAILURE: ", "%IOSXE_PEM-6-FANOK: ", "%HARDWARE-2-FAN_ERROR: ",
	"Switch 1: ", "power supply B", "System fan 2", " removed", " inserted", " is not responding",
	"%STACKMGR-4-SWITCH_REMOVED: ", "%STACKMGR-4-SWITCH_ADDED: ", "Switch 1 has been removed from the stack", "Switch 1 has been added to the stack",
	"%STACKMGR-6-STACK_LINK_CHANGE: ", "Stack port 1 on Switch 2 is ",
	"%LINK-3-UPDOWN: ", "%LINEPROTO-5-UPDOWN: ", "Line protocol on ", "Interface ", "GigabitEthernet1/0/8", ", changed state to ", "up", "down", "administratively down",
	"CHANGED STATE TO ", "%SYS-5-CONFIG_I: Configured from console", " ", "  ", "\t", ",", ".", ";", "(", ")", "<189>", "<7>", "<999>",
	"\u212a", "LIN\u212a-3-UPDOWN: ", "\u017ftorm control", "STORM_CONTRO\u0141", "é", "\u2028", "\x00", "\x7f", "\xff", "\xc3",
}

func randomLine(r *rand.Rand) string {
	var b strings.Builder
	for n := 1 + r.IntN(12); n > 0; n-- {
		f := fragments[r.IntN(len(fragments))]
		switch r.IntN(4) {
		case 0:
			f = strings.ToLower(f)
		case 1:
			f = strings.ToUpper(f)
		}
		b.WriteString(f)
	}
	return b.String()
}

// The pre-checked parsers answer exactly what the pattern-only parsers
// answer, for message-shaped and arbitrary text.
func TestPrecheckedParsersMatchPatterns(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	lines := []string{lineNative, lineFlap, lineErr, lineErrFlap, lineLoop, lineStorm, lineUp8, lineUp7, "", " ", "x"}
	events, links := 0, 0
	for range 20000 {
		lines = append(lines[:11], randomLine(r))
		for _, raw := range lines {
			text := ParseFrame([]byte(raw)).Text
			for _, s := range []string{raw, text} {
				f := fold(s)
				wantL, wantLOK := ParseLinkState(s)
				gotL, gotLOK := parseLinkState(s, f)
				if wantL != gotL || wantLOK != gotLOK {
					t.Fatalf("link state %q: got %+v %v, want %+v %v", s, gotL, gotLOK, wantL, wantLOK)
				}
				wantE, wantEOK := ParseEvent(s)
				gotE, gotEOK := parseEvent(s, f)
				if wantE != gotE || wantEOK != gotEOK {
					t.Fatalf("event %q: got %+v %v, want %+v %v", s, gotE, gotEOK, wantE, wantEOK)
				}
				if wantEOK {
					events++
				}
				if wantLOK {
					links++
				}
			}
		}
	}
	// The run must reach the matching paths, not only the rejections.
	if events < 50000 || links < 50000 {
		t.Fatalf("too few matches exercised: %d events, %d link states", events, links)
	}
}

func TestParseFrameMatchesReference(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 200000 {
		var b []byte
		if r.IntN(2) == 0 {
			b = []byte(randomLine(r))
		} else {
			b = make([]byte, r.IntN(64))
			for i := range b {
				b[i] = byte(r.IntN(256))
			}
		}
		if got, want := ParseFrame(b), parseFrameReference(b); got != want {
			t.Fatalf("%q: got %+v, want %+v", b, got, want)
		}
	}
}

// checkPortIndex verifies the port index against a scan of every active:
// each port's set is exactly the actives a scan by Workspace, device and
// normalized port finds, which is what the per-port loops used to visit.
func checkPortIndex(t *testing.T, tr *Tracker) {
	t.Helper()
	n := 0
	for r, set := range tr.byPort {
		if len(set) == 0 {
			t.Fatalf("empty set kept for %+v", r)
		}
		for a := range set {
			n++
			if k := a.ws + "|" + a.key; tr.actives[k] != a {
				t.Fatalf("index holds an active that is not tracked: %+v", r)
			}
			if a.ws != r.ws || a.host != r.host || NormalizeIface(a.ev.Port) != r.port || a.norm != r.port || !a.indexed {
				t.Fatalf("active %q indexed under %+v", a.key, r)
			}
		}
	}
	if n != len(tr.actives) {
		t.Fatalf("index holds %d actives, tracker %d", n, len(tr.actives))
	}
	for _, a := range tr.actives {
		scan := 0
		for _, b := range tr.actives {
			if b.ws == a.ws && b.host == a.host && NormalizeIface(b.ev.Port) == NormalizeIface(a.ev.Port) {
				scan++
			}
		}
		if got := len(tr.portActivesLocked(a.ws, a.host, NormalizeIface(a.ev.Port))); got != scan {
			t.Fatalf("port of %q: index %d actives, scan %d", a.key, got, scan)
		}
	}
}

// A random run of messages, table flaps, port reads, sweeps and Forget
// keeps the index equal to a scan.
func TestPortIndexFollowsActives(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	tr := NewTracker()
	for _, ws := range []string{"a", "b"} {
		tr.Configure(ws, Config{Kinds: []string{"all"}, GatewayMACs: []string{"0011.2233.4455"}, UplinkPorts: []string{"Gi1/0/48"}})
	}
	hosts := []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"}
	ports := []string{"Gi1/0/1", "GigabitEthernet1/0/1", "Gi1/0/2", "Te1/1/1", "", "..."}
	lines := []string{
		"%%LINK-3-UPDOWN: Interface %s, changed state to up",
		"%%LINK-3-UPDOWN: Interface %s, changed state to down",
		"%%STORM_CONTROL-3-FILTERED: A packet storm was detected on %s.",
		"%%PM-4-ERR_DISABLE: bpduguard error detected on %s, putting %s in err-disable state",
		"%%ETHCNTR-3-LOOP_BACK_DETECTED: Keepalive packet loop-back detected on %s.",
		"%%CDP-4-NATIVE_VLAN_MISMATCH: Native VLAN mismatch discovered on %s (10), with SW-B Gi1/0/9 (20).",
		"%%SPANTREE-2-BLOCK_BPDUGUARD: Received BPDU on port %s with BPDU Guard enabled.",
		"%%SW_MATM-4-MACFLAP_NOTIF: Host 0011.2233.4455 in vlan 10 is flapping between port %s and port Gi1/0/48",
	}
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	for i := range 20000 {
		now = now.Add(time.Duration(r.IntN(30000)) * time.Millisecond)
		ws, host, port := []string{"a", "b"}[r.IntN(2)], hosts[r.IntN(len(hosts))], ports[r.IntN(len(ports))]
		switch k := r.IntN(100); {
		case k < 80:
			line := strings.ReplaceAll(lines[r.IntN(len(lines))], "%s", port)
			tr.Observe(ws, host, strings.ReplaceAll(line, "%%", "%"), now)
		case k < 88:
			tr.ObserveTableFlap(ws, host, "0011.2233.44"+string(rune('0'+r.IntN(4)))+"5", "10", port, "Gi1/0/48", 3, time.Minute, time.Minute, now)
		case k < 94:
			tr.ObservePortStates(ws, host, map[string]int{port: 1 + r.IntN(2)}, now)
		case k < 99:
			tr.Tick(now)
		default:
			tr.Forget(ws)
			tr.Configure(ws, Config{Kinds: []string{"all"}})
		}
		if i%10 == 0 {
			checkPortIndex(t, tr)
		}
	}
	checkPortIndex(t, tr)
	if len(tr.actives) == 0 {
		t.Fatal("the run left no actives to check")
	}
}
