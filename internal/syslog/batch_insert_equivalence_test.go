package syslog

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

// insertRowsReference is the per-row insert the batch writer used before.
func insertRowsReference(ctx context.Context, tx *sql.Tx, batch []Row) error {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO syslog_messages (workspace_id, received_at, source, severity, text)
			SELECT ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM workspaces WHERE id=?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range batch {
		if _, err := stmt.ExecContext(ctx, r.ws, r.ReceivedAt, r.Source, r.Severity, r.Text, r.ws); err != nil {
			return err
		}
	}
	return nil
}

func dumpMessages(t *testing.T, db *storage.Store) []string {
	t.Helper()
	rows, err := db.Reader().Query(`SELECT id, workspace_id, received_at, source, severity, text FROM syslog_messages ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id, sev int64
		var ws, at, src, text string
		if err := rows.Scan(&id, &ws, &at, &src, &sev, &text); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d|%s|%s|%s|%d|%q", id, ws, at, src, sev, text))
	}
	return out
}

// Batches of every size, mixing Workspaces that exist and that do not,
// store the same rows with the same ids as the per-row insert; a batch
// with a row the table refuses fails as a whole in both.
func TestBatchInsertMatchesPerRowInsert(t *testing.T) {
	ctx := context.Background()
	r := rand.New(rand.NewPCG(9, 10))
	got, want := testutil.Store(t), testutil.Store(t)
	for _, db := range []*storage.Store{got, want} {
		testutil.Workspace(t, db, "ws1")
		testutil.Workspace(t, db, "ws2")
	}
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	sizes := []int{1, 2, insertChunk - 1, insertChunk, insertChunk + 1, 2*insertChunk + 3, batchRows}
	for round := range 40 {
		n := sizes[round%len(sizes)]
		batch := make([]Row, n)
		for i := range batch {
			text := fmt.Sprintf("%%LINK-3-UPDOWN: Interface Gi1/0/%d, changed state to down é", r.IntN(48))
			if r.IntN(50) == 0 {
				text = ""
			}
			batch[i] = Row{ws: []string{"ws1", "ws2", "gone", "ws1"}[r.IntN(4)], ReceivedAt: at.Add(time.Duration(i) * time.Millisecond).Format(time.RFC3339Nano),
				Source: stormHost(r.IntN(300)), Severity: r.IntN(9) - 1, Text: text}
		}
		if round%13 == 12 {
			batch[r.IntN(n)].Severity = 9 // refused by the table's check
		}
		errGot := got.Write(ctx, func(tx *sql.Tx) error { return insertRowsTx(ctx, tx, batch) })
		errWant := want.Write(ctx, func(tx *sql.Tx) error { return insertRowsReference(ctx, tx, batch) })
		if (errGot == nil) != (errWant == nil) {
			t.Fatalf("round %d: error %v, want %v", round, errGot, errWant)
		}
	}
	g, w := dumpMessages(t, got), dumpMessages(t, want)
	if len(g) != len(w) || len(g) == 0 {
		t.Fatalf("%d rows, want %d", len(g), len(w))
	}
	for i := range g {
		if g[i] != w[i] {
			t.Fatalf("row %d: %s, want %s", i, g[i], w[i])
		}
	}
}
