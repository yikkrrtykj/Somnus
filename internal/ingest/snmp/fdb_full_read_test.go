package snmp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp/snmptest"
)

// fullFDBTable is a switch with n learned Q-BRIDGE entries on 48 ports.
func fullFDBTable(t *testing.T, n int) map[string]snmptest.Value {
	table := fixture(t, "synthetic-cisco-access.snmprec")
	for k := range table { // the fixture's own entries
		if strings.HasPrefix(k, oidDot1qTpFdbPort.String()+".") || strings.HasPrefix(k, oidDot1qTpFdbStatus.String()+".") {
			delete(table, k)
		}
	}
	for bp := 1; bp <= 48; bp++ {
		table[fmt.Sprintf("%s.%d", oidDot1dBasePortIfIndex, bp)] = snmptest.Value{Type: gosnmp.Integer, Value: 10100 + bp}
	}
	for i := 0; i < n; i++ {
		idx := fmt.Sprintf("%d.0.0.94.%d.%d.%d", 1+i%4, i>>16&0xff, i>>8&0xff, i&0xff)
		table[fmt.Sprintf("%s.%s", oidDot1qTpFdbPort, idx)] = snmptest.Value{Type: gosnmp.Integer, Value: 1 + i%48}
		table[fmt.Sprintf("%s.%s", oidDot1qTpFdbStatus, idx)] = snmptest.Value{Type: gosnmp.Integer, Value: 3}
	}
	return table
}

// The collection's default limits read a forwarding table of
// DefaultMaxFDBRows completely: the walk row limit no longer cuts it to
// a partial read below the FDB bound, also when the agent's tooBig halves
// the repetitions twice.
func TestDefaultLimitsReadAFullFDBTable(t *testing.T) {
	if testing.Short() {
		t.Skip("reads a 50,000-entry table over UDP")
	}
	table := fullFDBTable(t, DefaultMaxFDBRows)
	for _, tooBig := range []int{0, 6} {
		t.Run(fmt.Sprintf("tooBig=%d", tooBig), func(t *testing.T) {
			a := agent(t, table)
			if tooBig > 0 {
				a.TooBigLimit = tooBig
				a.SetMode(snmptest.TooBigOver)
			}
			s := dial(t, a, fastLimits())
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			r := Collector{MaxFDBRows: DefaultMaxFDBRows}.Collect(ctx, s, map[string]bool{CapSystem: true, CapFDB: true})
			if sec := r.Sections[CapFDB]; sec.Status != SectionComplete || len(r.FDB) != DefaultMaxFDBRows {
				t.Fatalf("FDB section %+v, %d entries; want complete with %d (usage %+v)", sec, len(r.FDB), DefaultMaxFDBRows, s.Usage())
			}
		})
	}
	// One more entry than the bound is still truncated.
	a := agent(t, fullFDBTable(t, DefaultMaxFDBRows+1))
	s := dial(t, a, fastLimits())
	r := Collector{MaxFDBRows: DefaultMaxFDBRows}.Collect(context.Background(), s, map[string]bool{CapSystem: true, CapFDB: true})
	if sec := r.Sections[CapFDB]; sec.Status != SectionTruncated {
		t.Fatalf("over the bound: %+v", sec)
	}
}
