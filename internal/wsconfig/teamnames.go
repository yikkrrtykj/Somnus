package wsconfig

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// RC.4 F: team display names (bigscreen.team_names). A name is display
// metadata of a stable team number: it never becomes an identity, a seat,
// a collection label or a history key, so renaming a team changes nothing
// but the text on the screens.

const (
	// MaxTeamNameRunes bounds one name (the screen ellipsizes long names).
	MaxTeamNameRunes = 48
	// MaxTeamNames bounds the map (team numbers are 1..256).
	MaxTeamNames = 256
)

// TeamNameError is a precise validation failure of one entry.
type TeamNameError struct {
	Team   string
	Reason string
}

func (e *TeamNameError) Error() string { return fmt.Sprintf("team %q: %s", e.Team, e.Reason) }

// CheckTeamName validates one name: trimmed, 1..48 characters, no control
// or bidirectional formatting characters and no leading spreadsheet
// formula character (= + - @), so an exported or pasted list can never
// become a formula.
func CheckTeamName(name string) string {
	switch {
	case name == "":
		return "empty"
	case !utf8.ValidString(name):
		return "invalid_utf8"
	case strings.TrimSpace(name) != name:
		return "surrounding_space"
	case utf8.RuneCountInString(name) > MaxTeamNameRunes:
		return "too_long"
	case strings.ContainsAny(name[:1], "=+-@"):
		return "formula_prefix"
	}
	for _, r := range name {
		if unicode.IsControl(r) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0xFEFF {
			return "control_character"
		}
	}
	return ""
}

// CheckTeamNames validates the map: canonical decimal team numbers 1..256
// (no sign, no leading zero), valid names. teams, when not nil, are the
// layout's team numbers: names of other teams are reported in outside
// (kept, not shown) rather than refused, so a layout change never loses
// the names of the previous one.
func CheckTeamNames(names map[string]string, teams []int) (outside []int, err error) {
	if len(names) > MaxTeamNames {
		return nil, fmt.Errorf("at most %d team names", MaxTeamNames)
	}
	in := map[int]bool{}
	for _, t := range teams {
		in[t] = true
	}
	for k, v := range names {
		n, perr := strconv.Atoi(k)
		if perr != nil || n < 1 || n > 256 || strconv.Itoa(n) != k {
			return nil, &TeamNameError{Team: k, Reason: "team_number_invalid"}
		}
		if reason := CheckTeamName(v); reason != "" {
			return nil, &TeamNameError{Team: k, Reason: reason}
		}
		if teams != nil && !in[n] {
			outside = append(outside, n)
		}
	}
	return outside, nil
}
