package main

import "testing"

// The files in the repository are exactly what is generated here.
func TestFixturesAreUpToDate(t *testing.T) {
	if err := run("../../..", true); err != nil {
		t.Fatal(err)
	}
}

func TestAnOIDTwiceIsRefused(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("written twice")
		}
	}()
	var r rows
	r.str("1.3.6.1.2.1.1.1.0", "a")
	r.str("1.3.6.1.2.1.1.1.0", "b")
	r.render()
}
