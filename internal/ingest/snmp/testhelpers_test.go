package snmp

import "sort"

// Helpers only the tests use.

// Worst is the most serious state of parts, for a one-line summary; a slot
// without a part is no problem.
func Worst(parts []EnvPart) int {
	list := make([]int, 0, len(parts))
	for _, p := range parts {
		if p.State != EnvNotPresent && p.State > 0 {
			list = append(list, p.State)
		}
	}
	sort.Ints(list)
	if len(list) == 0 {
		return 0
	}
	return list[len(list)-1]
}
