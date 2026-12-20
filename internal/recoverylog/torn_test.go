package recoverylog

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

// A crash that leaves the last line half written must not block every later
// backup verify and restore: the torn bytes are set aside and the log keeps
// a valid chain.
func TestTornLastLineIsSetAside(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	if err := Append(ctx, dir, Record{OpID: "a", Phase: PhaseStarted, Command: "backup-verify"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"at":"2026-12-17T00:00:00Z","op_id":"a","pha`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if recs, err := Verify(dir); err != nil || len(recs) != 1 {
		t.Fatalf("torn tail: %d records, err %v", len(recs), err)
	}
	if err := Append(ctx, dir, Record{OpID: "a", Phase: PhaseFinished, Command: "backup-verify", Outcome: "success"}); err != nil {
		t.Fatal(err)
	}
	recs, err := Verify(dir)
	if err != nil || len(recs) != 2 || recs[1].Phase != PhaseFinished {
		t.Fatalf("after append: %+v, err %v", recs, err)
	}
	side, _ := filepath.Glob(path + ".torn-*")
	if len(side) != 1 {
		t.Fatalf("torn bytes not kept for inspection: %v", side)
	}
	// A whole record missing only its line break is finished, not dropped.
	f, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	full := `{"at":"2026-12-17T00:00:01Z","op_id":"b","phase":"started","command":"backup-restore","backup_dir":"","uid":0,"prev":"x"}`
	_, _ = f.WriteString(full)
	f.Close()
	if err := setAsideTornTail(path); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	side, _ = filepath.Glob(path + ".torn-*")
	if len(raw) == 0 || raw[len(raw)-1] != '\n' || len(side) != 1 {
		t.Fatalf("whole record not finished with a line break")
	}
	// A malformed line in the middle is still an error.
	if err := os.WriteFile(path, []byte("not json\n"+full+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(dir); err == nil {
		t.Fatal("malformed inner line accepted")
	}
}

// A damaged log with a huge run of bytes and no line break is refused as
// soon as the line passes the limit, without reading the run into memory.
func TestOverlongLineIsRefusedWithoutReadingItWhole(t *testing.T) {
	dir := t.TempDir()
	if err := Append(context.Background(), dir, Record{OpID: "a", Phase: PhaseStarted, Command: "backup-verify"}); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, FileName), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	junk := make([]byte, 1<<20)
	for i := range junk {
		junk[i] = 'x'
	}
	for range 32 {
		if _, err := f.Write(junk); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	recs, err := Verify(dir)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "too long") || len(recs) != 1 {
		t.Fatalf("32 MiB line: %d records, err %v", len(recs), err)
	}
	if used := after.TotalAlloc - before.TotalAlloc; used > 8<<20 {
		t.Fatalf("Verify allocated %d bytes for a 32 MiB line; the read must stop at the limit", used)
	}
}

// A record longer than 64 KiB still chains: the next record hashes the
// whole previous line, not its last 64 KiB. Error text is clipped on a
// UTF-8 boundary so a quoted command output cannot make a record unbounded.
func TestLongRecordKeepsTheChain(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	if err := Append(ctx, dir, Record{OpID: "a", Phase: PhaseStarted, Command: "restore", Target: "/" + strings.Repeat("d", 100<<10)}); err != nil {
		t.Fatal(err)
	}
	if err := Append(ctx, dir, Record{OpID: "a", Phase: PhaseFinished, Command: "restore", Outcome: "failure", Error: strings.Repeat("恢复失败", 20<<10)}); err != nil {
		t.Fatal(err)
	}
	if err := Append(ctx, dir, Record{OpID: "b", Phase: PhaseStarted, Command: "backup-verify"}); err != nil {
		t.Fatal(err)
	}
	recs, err := Verify(dir)
	if err != nil || len(recs) != 3 {
		t.Fatalf("chain after a long record: %d records, err %v", len(recs), err)
	}
	if e := recs[1].Error; len(e) > maxErrorBytes+len("…") || !utf8.ValidString(e) {
		t.Fatalf("error text not clipped on a rune boundary: %d bytes, valid=%v", len(e), utf8.ValidString(e))
	}
}
