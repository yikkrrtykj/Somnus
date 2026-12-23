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
		// list): the new default categories are on, player Ping as saved.
		{"legacy list gets new defaults", []string{CategoryInfra, CategoryPlayerPing}, nil,
			[]string{CategoryInfra, CategoryPlayerPing, CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryNetwork, CategoryArrival}},
		// ap_icmp was known when saved and left out: it stays off.
		{"legacy list keeps its own choices", []string{CategoryInfra}, nil,
			[]string{CategoryInfra, CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryNetwork, CategoryArrival}},
		// Saved with every category known: exactly what was saved, so a
		// new category the user turned off stays off.
		{"current list is exact", []string{CategoryInfra, CategoryWANData}, Categories,
			[]string{CategoryInfra, CategoryWANData}},
		{"empty current list is all off", []string{}, Categories, []string{}},
		// Player Ping is never turned on by being unknown.
		{"player ping stays opt-in", []string{}, []string{CategoryInfra}, []string{CategoryAPICMP, CategoryAPController,
			CategoryISPBandwidth, CategoryWANData, CategoryResource, CategoryNetwork, CategoryArrival}},
		// Saved when the V1-parity categories existed but network events
		// did not: only network events are added.
		{"network events added to a list saved before them",
			[]string{CategoryInfra, CategoryWANData},
			[]string{CategoryInfra, CategoryPlayerPing, CategoryAPICMP, CategoryAPController, CategoryISPBandwidth, CategoryWANData, CategoryResource},
			[]string{CategoryInfra, CategoryWANData, CategoryNetwork, CategoryArrival}},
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
