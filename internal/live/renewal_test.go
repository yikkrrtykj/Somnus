package live

import (
	"encoding/json"
	"testing"
	"time"
)

// A domain that re-validates the same version (a later ValidUntil, no new
// version) after its published state expired yields an event that is no
// longer expired; the unified snapshot carries the new validity.
func TestRenewedValidityEmitsEvent(t *testing.T) {
	base := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	now := base
	vu := base.Add(10 * time.Second)
	src := map[string]Source{DomainInventory: func(string) (State, bool) {
		b := []byte(`{"v":1}`)
		return State{Version: 1, ConfigGeneration: 1, ValidUntil: vu, Full: b, Redacted: b}, true
	}}
	c := NewComposer(src, func() time.Time { return now })
	c.SetWorkspaces([]string{"w"})
	c.ComposeOne("w")
	sub, _, err := c.Subscribe("w", 4)
	if err != nil {
		t.Fatal(err)
	}
	now = vu.Add(time.Second)
	if !c.ComposeOne("w") {
		t.Fatal("no expiry event")
	}
	<-sub.C
	// Re-validated in place: same version, later ValidUntil.
	vu = now.Add(30 * time.Second)
	if !c.ComposeOne("w") {
		t.Fatal("renewed validity not published")
	}
	e := <-sub.C
	var body struct {
		State struct {
			Expired bool `json:"expired"`
		} `json:"state"`
	}
	if err := json.Unmarshal(e.FullData, &body); err != nil || body.State.Expired {
		t.Fatalf("renewal event still expired: %s %v", e.FullData, err)
	}
	u, _ := c.Get("w")
	if ref := u.Domains[DomainInventory]; ref.ValidUntil == "" || ref.ValidUntil < now.UTC().Format("2006-01-02T15:04:05") {
		t.Fatalf("unified snapshot kept the old validity: %+v", ref)
	}
	if c.ComposeOne("w") {
		t.Fatal("renewed domain recomposed again without change")
	}
}
