package routetrace

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func ms(v float64) *float64 { return &v }

// The very bytes the program is tested with (probe/src/trace.rs).
func TestSharedExample(t *testing.T) {
	f, err := os.Open("../../fixtures/probe/trace.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := parse(f)
	if err != nil {
		t.Fatal(err)
	}
	want := []Hop{
		{N: 1, Addresses: []string{"10.1.0.1"}, Sent: 5, Answered: 5, RTTms: ms(1)},
		{N: 2, Addresses: []string{"10.1.0.2"}, Sent: 5, Answered: 4, RTTms: ms(2)},
		{N: 3, Addresses: []string{}, Sent: 5},
		{N: 4, Addresses: []string{"10.1.0.4"}, Sent: 5, Answered: 5, RTTms: ms(4)},
		{N: 5, Addresses: []string{"203.0.113.5"}, Sent: 5, Answered: 5, RTTms: ms(20), Target: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestParse(t *testing.T) {
	got, err := parse(strings.NewReader("1 10.0.0.2 9 hop\n1 10.0.0.1 1 hop more\n1 10.0.0.1 3 refused\n"))
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Addresses, []string{"10.0.0.1", "10.0.0.2"}) || *got[0].RTTms != 3 || !got[0].Refused {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{"", "1 - -\n", "0 - - -\n", "31 - - -\n", "x - - -\n", "1 core 1 hop\n", "1 ::1 1 hop\n", "1 10.0.0.1 x hop\n", "1 10.0.0.1 -1 hop\n", "1 10.0.0.1 NaN hop\n", "2 10.0.0.1 1 hop\n"} {
		if got, err := parse(strings.NewReader(bad)); err == nil {
			t.Errorf("%q read as %+v", bad, got)
		}
	}
}

// way makes a run: "address ms" to a hop, "*" for silence, and "!" at the end
// for the target.
func way(hops ...string) Run {
	r := Run{Address: "203.0.113.5", LineState: LineUnknown}
	for i, h := range hops {
		x := Hop{N: i + 1, Addresses: []string{}, Sent: 5}
		if h != "*" {
			w := strings.Fields(strings.TrimSuffix(h, "!"))
			v := 0.0
			for _, c := range w[1] {
				v = v*10 + float64(c-'0')
			}
			x.Addresses, x.Answered, x.RTTms, x.Target = strings.Split(w[0], ","), 5, &v, strings.HasSuffix(h, "!")
		}
		r.Hops = append(r.Hops, x)
	}
	return r
}

func TestCompare(t *testing.T) {
	normal := way("a 1", "b 2", "*", "d 10", "e 12", "t 18!")
	none := []int{}
	for _, c := range []struct {
		what string
		run  Run
		want Diff
	}{
		{"the same", way("a 1", "b 3", "*", "d 11", "e 12", "t 19!"), Diff{Different: none}},
		{"silent where it was not", way("a 1", "*", "c 2", "d 11", "*", "t 19!"), Diff{Different: none}},
		{"another way from 5 on", way("a 1", "b 2", "*", "d 10", "x 30", "t 46!"), Diff{Different: []int{5}, First: 5, Slower: true}},
		{"the hop before is silent", way("a 1", "b 2", "*", "x 30", "e 12", "t 19!"), Diff{Different: []int{4}, First: 4, Unseen: 1}},
		{"one router in common", way("a 1", "x,b 2", "*", "d,y 10", "e 12", "t 18!"), Diff{Different: none}},
		{"longer", way("a 1", "b 2", "*", "d 10", "e 12", "x 13", "t 18!"), Diff{Different: []int{6}, First: 6}},
		{"shorter", way("a 1", "b 2", "t 9!"), Diff{Different: []int{3}, First: 3}},
		{"later from 4 on", way("a 1", "b 2", "*", "d 38", "e 41", "t 48!"), Diff{Different: none, Slower: true, SlowerFrom: 4}},
		{"a router that is late itself", way("a 1", "b 90", "*", "d 11", "e 45", "t 48!"), Diff{Different: none, Slower: true, SlowerFrom: 5}},
		{"only the target is late", way("a 1", "b 2", "*", "d 10", "e 12", "t 48!"), Diff{Different: none, Slower: true, SlowerFrom: 6}},
		{"late before the ways part", way("a 1", "b 32", "*", "d 40", "x 42", "t 48!"), Diff{Different: []int{5}, First: 5, Slower: true, SlowerFrom: 2}},
		{"does not get there", way("a 1", "b 2", "*", "d 10", "*"), Diff{Different: none}},
	} {
		if got := Compare(normal, c.run); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.what, got, c.want)
		}
	}
	moved := way("a 1", "t 2!")
	moved.Address = "203.0.113.9"
	telecom, unicom := way("a 1", "b 2"), way("a 1", "c 2")
	telecom.LineState, telecom.Line = LineSeen, &Line{Name: "telecom"}
	unicom.LineState, unicom.Line = LineSeen, &Line{Name: "unicom"}
	if !Compare(normal, moved).Moved || !Compare(telecom, unicom).OtherLine || Compare(telecom, telecom).OtherLine || Compare(telecom, normal).OtherLine {
		t.Error("another address or line is not told")
	}
}

func TestSlower(t *testing.T) {
	for _, c := range []struct {
		was, is float64
		want    bool
	}{{0.5, 4, false}, {18, 22, false}, {18, 24, true}, {180, 200, false}, {180, 220, true}, {40, 10, false}} {
		if slower(c.was, c.is) != c.want {
			t.Errorf("%v to %v", c.was, c.is)
		}
	}
}

func TestLineOf(t *testing.T) {
	telecom, unicom := Line{Name: "telecom", Gateway: "198.51.100.1", Address: "198.51.100.2"}, Line{Name: "unicom", Gateway: "198.51.101.1"}
	bare := Line{Name: "mobile"}
	hops := way("10.0.0.1 1", "198.51.101.1 2", "203.0.113.5 3!").Hops
	for _, c := range []struct {
		what    string
		lines   []Line
		address string
		hops    []Hop
		state   string
		name    string
	}{
		{"its gateway answers", []Line{telecom, unicom}, "203.0.113.5", hops, LineSeen, "unicom"},
		{"no gateway answers", []Line{telecom, bare}, "203.0.113.5", hops, LineUnknown, ""},
		{"there is one line", []Line{bare}, "203.0.113.5", hops, LineOnly, "mobile"},
		{"no line", nil, "203.0.113.5", hops, LineNone, ""},
		{"a server inside", []Line{bare}, "10.0.0.9", hops[:1], LineInside, ""},
	} {
		state, l := lineOf(c.lines, c.address, c.hops)
		name := ""
		if l != nil {
			name = l.Name
		}
		if state != c.state || name != c.name {
			t.Errorf("%s: %s %q", c.what, state, name)
		}
	}
}
