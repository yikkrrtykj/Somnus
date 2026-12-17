package inventory_test

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/identity"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/inventory"
)

// An ENTITY/stack read that timed out carries no hardware at all. Like any
// incomplete run it proves nothing is gone: serial-bound ports keep their
// mapping window instead of freezing and reopening on the next good read.
func TestUnreadHardwareDoesNotFreezePorts(t *testing.T) {
	for _, q := range []string{"timeout", "complete"} {
		t.Run(q, func(t *testing.T) {
			repo, s := setup(t)
			ingest(t, repo, "ws-a", hwObs(0, module(nmSerial), true, te(61, "module:1/1"), po, gi1))
			o := hwObs(5, nil, false, te(61, ""), po, identity.Interface{IfIndex: 1, Name: "Gi1/0/1", Type: 6})
			res, err := repo.IngestWith(ctx, "ws-a", o, inventory.IngestMeta{Quality: q})
			if err != nil {
				t.Fatal(err)
			}
			if res.Disposition != inventory.DispositionAttached {
				t.Fatalf("disposition %s", res.Disposition)
			}
			idx, mapped, _, serial, _ := teState(t, s)
			if q == "timeout" && (!mapped || idx != 61 || serial != nmSerial) {
				t.Fatalf("timed-out hardware read froze the port: mapped=%t idx=%d serial=%q", mapped, idx, serial)
			}
			if q == "complete" && mapped {
				t.Fatal("a complete run without hardware evidence must still freeze (B0-R04)")
			}
		})
	}
}
