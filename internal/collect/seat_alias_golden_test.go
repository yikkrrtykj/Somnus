package collect

import (
	"encoding/json"
	"os"
	"testing"
)

// ifAlias seat parsing matches the golden (made at tag v2.2.5) and
// additionally rejects team outside 1..999 and seat outside 1..99.
func TestSeatAliasMatchesGolden(t *testing.T) {
	raw, err := os.ReadFile("../../fixtures/v2/b3-players/dynamic-golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g struct {
		AliasCases []struct {
			Alias string `json:"alias"`
			Team  *int   `json:"team"`
			Seat  *int   `json:"seat"`
		} `json:"alias_cases"`
	}
	if err := json.Unmarshal(raw, &g); err != nil || len(g.AliasCases) == 0 {
		t.Fatalf("golden: %v", err)
	}
	for _, c := range g.AliasCases {
		team, seat, ok := parseSeatAlias(c.Alias)
		switch {
		case c.Team == nil:
			if ok {
				t.Errorf("%q: want no seat, got %d-%d", c.Alias, team, seat)
			}
		case *c.Team < 1 || *c.Team > 999 || *c.Seat < 1 || *c.Seat > 99:
			if ok {
				t.Errorf("%q: out of V2 bounds but accepted (%d-%d)", c.Alias, team, seat)
			}
		default:
			if !ok || team != *c.Team || seat != *c.Seat {
				t.Errorf("%q: want %d-%d, got %d-%d ok=%v", c.Alias, *c.Team, *c.Seat, team, seat, ok)
			}
		}
	}
}
