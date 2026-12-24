package notify

import (
	"slices"
	"testing"
)

func TestEffectiveCategories(t *testing.T) {
	cases := []struct {
		name        string
		cats, known []string
		want        []string
	}{
		{"nothing saved: defaults", nil, nil, DefaultCategories},
		// A list saved before the V1-parity alerts existed (no known
		// list): the new default categories are on. player_ping no longer exists: it is
		// left out of any list that still names it.
		{"legacy list gets new defaults", []string{CategoryInfra, "player_ping"}, nil,
			[]string{CategoryInfra, CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryPortTraffic, CategoryNetwork, CategoryArrival}},
		// ap_icmp was known when saved and left out: it stays off.
		{"legacy list keeps its own choices", []string{CategoryInfra}, nil,
			[]string{CategoryInfra, CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryPortTraffic, CategoryNetwork, CategoryArrival}},
		// Saved with every category known: exactly what was saved, so a
		// new category the user turned off stays off.
		{"current list is exact", []string{CategoryInfra, CategoryWANData}, Categories,
			[]string{CategoryInfra, CategoryWANData}},
		{"empty current list is all off", []string{}, Categories, []string{}},
		{"only the retired category was on", []string{"player_ping"}, append([]string{"player_ping"}, Categories...), []string{}},
		{"unknown when saved", []string{}, []string{CategoryInfra}, []string{CategoryAPICMP, CategoryAPController,
			CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryPortTraffic, CategoryNetwork, CategoryArrival}},
		// Saved when the V1-parity categories existed but network events
		// did not: only network events are added.
		{"network events added to a list saved before them",
			[]string{CategoryInfra, CategoryWANData},
			[]string{CategoryInfra, "player_ping", CategoryAPICMP, CategoryAPController, CategoryISPBandwidth, CategoryWANData, CategoryResource},
			[]string{CategoryInfra, CategoryWANData, CategoryPortTraffic, CategoryNetwork, CategoryArrival}},
	}
	for _, c := range cases {
		got := EffectiveCategories(c.cats, c.known)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	got := EffectiveCategories(nil, nil)
	got[0] = "x"
	if DefaultCategories[0] == "x" {
		t.Fatal("defaults aliased")
	}
}
