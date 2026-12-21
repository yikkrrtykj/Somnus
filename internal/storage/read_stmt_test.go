package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// A query prepared once on the read pool is bound to later read
// transactions and answers like a query prepared in the transaction; Close
// releases it.
func TestReadStmtSharedAcrossReadTransactions(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "monitor.db"), Options{ReadConnections: 2})
	if err != nil {
		t.Fatal(err)
	}
	const q = `SELECT ? + 1`
	if s.SharedReadStmt(q) != nil {
		t.Fatal("not prepared yet")
	}
	if err := s.ReadStmt(ctx, q); err != nil {
		t.Fatal(err)
	}
	shared := s.SharedReadStmt(q)
	if shared == nil {
		t.Fatal("ReadStmt did not keep the statement")
	}
	if err := s.ReadStmt(ctx, q); err != nil || s.SharedReadStmt(q) != shared {
		t.Fatal("a second ReadStmt must keep the first statement")
	}
	for i := 0; i < 5; i++ {
		var got int
		if err := s.Read(ctx, func(tx *sql.Tx) error {
			st := tx.StmtContext(ctx, shared)
			defer st.Close()
			return st.QueryRowContext(ctx, i).Scan(&got)
		}); err != nil {
			t.Fatal(err)
		}
		if got != i+1 {
			t.Fatalf("got %d, want %d", got, i+1)
		}
	}
	if err := s.ReadStmt(ctx, `SELECT FROM nowhere`); err == nil {
		t.Fatal("a bad query must fail to prepare")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.SharedReadStmt(q) != nil {
		t.Fatal("Close must release the shared statements")
	}
}
