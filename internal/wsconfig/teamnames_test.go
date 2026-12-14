package wsconfig_test

import (
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/wsconfig"
)

// RC.4 F: team names are display metadata of stable team numbers.
func TestCheckTeamNames(t *testing.T) {
	teams := []int{1, 2}
	if out, err := wsconfig.CheckTeamNames(map[string]string{"1": "雷霆战队", "2": "Team Ωmega 🐉"}, teams); err != nil || len(out) != 0 {
		t.Fatalf("valid names refused: %v %v", out, err)
	}
	if _, err := wsconfig.CheckTeamNames(nil, teams); err != nil {
		t.Fatalf("no names: %v", err)
	}
	// A name of a team outside the layout is kept and reported, never
	// silently dropped or refused.
	if out, err := wsconfig.CheckTeamNames(map[string]string{"14": "X"}, teams); err != nil || len(out) != 1 || out[0] != 14 {
		t.Fatalf("outside: %v %v", out, err)
	}
	for _, bad := range []struct {
		team, name, reason string
	}{
		{"01", "A", "team_number_invalid"},
		{"0", "A", "team_number_invalid"},
		{"257", "A", "team_number_invalid"},
		{"+3", "A", "team_number_invalid"},
		{"x", "A", "team_number_invalid"},
		{"1", "", "empty"},
		{"1", " A", "surrounding_space"},
		{"1", strings.Repeat("长", wsconfig.MaxTeamNameRunes+1), "too_long"},
		{"1", "=HYPERLINK(\"x\")", "formula_prefix"},
		{"1", "@SUM(A1)", "formula_prefix"},
		{"1", "A\tB", "control_character"},
		{"1", "A‮B", "control_character"},
		{"1", "A\x00", "control_character"},
	} {
		_, err := wsconfig.CheckTeamNames(map[string]string{bad.team: bad.name}, teams)
		te, ok := err.(*wsconfig.TeamNameError)
		if !ok || te.Reason != bad.reason {
			t.Fatalf("%q=%q: got %v, want %s", bad.team, bad.name, err, bad.reason)
		}
	}
	if utf := wsconfig.CheckTeamName(string([]byte{0xff})); utf != "invalid_utf8" {
		t.Fatalf("invalid utf8: %s", utf)
	}
	if wsconfig.CheckTeamName(strings.Repeat("长", wsconfig.MaxTeamNameRunes)) != "" {
		t.Fatal("a name of exactly the limit is refused")
	}
}
