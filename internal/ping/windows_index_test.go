package ping

import (
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// The other-Workspace window query runs on every refresh; it must use the
// valid_to index, not scan a table that grows with every window closed.
func TestOtherWindowsQueryUsesValidToIndex(t *testing.T) {
	st := testutil.Store(t)
	rows, err := st.Reader().Query(`EXPLAIN QUERY PLAN `+otherWindowsSQL, "ws", "2026-12-20T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	got := strings.Join(plan, " | ")
	if !strings.Contains(got, "ping_target_windows_valid_to") || strings.Contains(got, "SCAN ping_target_windows") {
		t.Fatalf("query plan does not use the valid_to index: %s", got)
	}
}
