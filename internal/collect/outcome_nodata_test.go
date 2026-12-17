package collect

import (
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/collect/sched"
	snmp "github.com/yikkrrtykj/monitor-autoconfig/internal/ingest/snmp"
)

// The identity GET answering while every requested data section times out
// is a failed run, not a partial success that resets the backoff.
func TestOutcomeAllSectionsFailedIsFailure(t *testing.T) {
	r := snmp.Report{SystemOK: true, Sections: map[string]snmp.Section{
		snmp.CapIfMIB:  {Status: snmp.SectionTimeout, Error: "timeout"},
		snmp.CapEntity: {Status: snmp.SectionTimeout, Error: "timeout"},
		snmp.CapLLDP:   {Status: snmp.SectionUnsupported},
	}}
	if out := outcomeOf(r); out.Status != sched.StatusTimeout || out.ErrorCategory != "timeout" || !out.DataTime.IsZero() {
		t.Fatalf("all sections timed out: %+v", out)
	}
	// One section with rows keeps the run partial.
	r.Sections[snmp.CapIfMIB] = snmp.Section{Status: snmp.SectionTruncated, Rows: 12}
	if out := outcomeOf(r); out.Status != sched.StatusPartial {
		t.Fatalf("section with rows: %+v", out)
	}
	// A target asked only for unsupported sections is not a failure.
	r.Sections = map[string]snmp.Section{snmp.CapLLDP: {Status: snmp.SectionUnsupported}}
	if out := outcomeOf(r); out.Status != sched.StatusOK {
		t.Fatalf("unsupported only: %+v", out)
	}
}
