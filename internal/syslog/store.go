package syslog

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/timefmt"
)

// Row is one stored message.
type Row struct {
	ID         int64  `json:"id"`
	ReceivedAt string `json:"received_at"`
	Source     string `json:"source"`
	Severity   int    `json:"severity"`
	Text       string `json:"text"`
	ws         string
}

// Store keeps received messages in SQLite: writes are batched off the
// receive path; a full queue drops (counted) instead of blocking.
type Store struct {
	DB      *storage.Store
	MaxAge  time.Duration
	MaxRows int

	queue   chan Row
	dropped atomic.Int64
	written atomic.Int64
}

// NewStore returns a store with a bounded queue.
func NewStore(db *storage.Store, maxAge time.Duration, maxRows int) *Store {
	return &Store{DB: db, MaxAge: maxAge, MaxRows: maxRows, queue: make(chan Row, 8192)}
}

// Enqueue queues one message; false when the queue is full.
func (s *Store) Enqueue(ws string, src string, f Frame, at time.Time) bool {
	text := f.Text
	if len(text) > MaxDatagram {
		text = strings.ToValidUTF8(text[:MaxDatagram], "")
	}
	select {
	case s.queue <- Row{ws: ws, ReceivedAt: timefmt.Format(at), Source: src, Severity: f.Severity, Text: text}:
		return true
	default:
		s.dropped.Add(1)
		return false
	}
}

// StoreStats are the store's counters.
type StoreStats struct {
	Written int64 `json:"written"`
	Dropped int64 `json:"dropped"`
	Queued  int   `json:"queued"`
}

// Stats returns the counters.
func (s *Store) Stats() StoreStats {
	return StoreStats{Written: s.written.Load(), Dropped: s.dropped.Load(), Queued: len(s.queue)}
}

// Run writes queued messages in batches until ctx ends, then writes what
// is still queued within three seconds.
func (s *Store) Run(ctx context.Context, report func(error)) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			flush, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			s.drain(flush, report)
			cancel()
			return
		case <-t.C:
			s.tick(ctx, report)
		}
	}
}

// tick keeps writing full batches (bounded per tick, so the shared writer
// is not held for long): one batch per second capped the store at 2000
// rows/s and a storm filled the queue.
func (s *Store) tick(ctx context.Context, report func(error)) {
	for i := 0; i < maxBatchesPerTick; i++ {
		n, err := s.flush(ctx)
		if err != nil {
			if report != nil {
				report(err)
			}
			return
		}
		if n < batchRows {
			return
		}
	}
}

// drain writes batches until the queue is empty or a write fails or ctx
// ends; what is still queued then is dropped and counted.
func (s *Store) drain(ctx context.Context, report func(error)) {
	for len(s.queue) > 0 && ctx.Err() == nil {
		if _, err := s.flush(ctx); err != nil {
			if report != nil {
				report(err)
			}
			break
		}
	}
	for {
		select {
		case <-s.queue:
			s.dropped.Add(1)
			continue
		default:
		}
		return
	}
}

// batchRows is the most rows written in one transaction; up to
// maxBatchesPerTick batches are written per second.
const (
	batchRows         = 2000
	maxBatchesPerTick = 8
)

// flush writes one batch and returns how many rows it took off the queue.
func (s *Store) flush(ctx context.Context) (int, error) {
	var batch []Row
	for len(batch) < batchRows {
		select {
		case r := <-s.queue:
			batch = append(batch, r)
			continue
		default:
		}
		break
	}
	if len(batch) == 0 {
		return 0, nil
	}
	err := s.DB.Write(ctx, func(tx *sql.Tx) error { return insertRowsTx(ctx, tx, batch) })
	if err != nil {
		s.dropped.Add(int64(len(batch)))
		return len(batch), err
	}
	s.written.Add(int64(len(batch)))
	return len(batch), nil
}

// insertChunk is how many rows one INSERT statement writes (5 parameters
// a row, well under SQLite's parameter limit).
const insertChunk = 128

// insertRowsTx stores rows in order, skipping rows of Workspaces that do
// not exist. Whether a Workspace exists is read once per Workspace in tx
// (nothing in tx removes one), the same answer the per-row check gave;
// the rows are then written insertChunk to a statement instead of one
// statement each, which was most of a batch's time under the shared
// writer.
func insertRowsTx(ctx context.Context, tx *sql.Tx, batch []Row) error {
	exists := map[string]bool{}
	keep := batch[:0:0]
	for _, r := range batch {
		ok, seen := exists[r.ws]
		if !seen {
			var one int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM workspaces WHERE id=?`, r.ws).Scan(&one)
			switch {
			case err == nil:
				ok = true
			case errors.Is(err, sql.ErrNoRows):
			default:
				return err
			}
			exists[r.ws] = ok
		}
		if ok {
			keep = append(keep, r)
		}
	}
	var full *sql.Stmt
	defer func() {
		if full != nil {
			full.Close()
		}
	}()
	args := make([]any, 0, 5*insertChunk)
	for len(keep) > 0 {
		n := min(len(keep), insertChunk)
		args = args[:0]
		for _, r := range keep[:n] {
			args = append(args, r.ws, r.ReceivedAt, r.Source, r.Severity, r.Text)
		}
		var err error
		if n == insertChunk {
			if full == nil {
				if full, err = tx.PrepareContext(ctx, insertRowsSQL(insertChunk)); err != nil {
					return err
				}
			}
			_, err = full.ExecContext(ctx, args...)
		} else {
			_, err = tx.ExecContext(ctx, insertRowsSQL(n), args...)
		}
		if err != nil {
			return err
		}
		keep = keep[n:]
	}
	return nil
}

// insertRowsSQL is the INSERT of n rows.
func insertRowsSQL(n int) string {
	var b strings.Builder
	b.WriteString(`INSERT INTO syslog_messages (workspace_id, received_at, source, severity, text) VALUES `)
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`(?, ?, ?, ?, ?)`)
	}
	return b.String()
}

// Prune deletes messages older than MaxAge and the oldest beyond MaxRows.
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM syslog_messages WHERE received_at < ?`, timefmt.Format(now.Add(-s.MaxAge))); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM syslog_messages WHERE id <= (SELECT id FROM syslog_messages ORDER BY id DESC LIMIT 1 OFFSET ?)`, s.MaxRows)
		return err
	})
}

// Query selects stored messages, newest first.
type Query struct {
	Source string // exact source address
	Text   string // case-insensitive substring
	// MaxSeverity keeps messages at least this severe (0..7, -1: all).
	MaxSeverity int
	Before      int64 // id cursor (0: newest)
	Limit       int   // 1..500 (default 200)
}

// List returns ws's messages matching q.
func (s *Store) List(ctx context.Context, ws string, q Query) ([]Row, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 200
	}
	var where []string
	args := []any{ws}
	where = append(where, "workspace_id = ?")
	if q.Source != "" {
		where, args = append(where, "source = ?"), append(args, q.Source)
	}
	if q.Text != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q.Text)
		where, args = append(where, `text LIKE ? ESCAPE '\'`), append(args, "%"+esc+"%")
	}
	if q.MaxSeverity >= 0 && q.MaxSeverity <= 7 {
		where, args = append(where, "severity BETWEEN 0 AND ?"), append(args, q.MaxSeverity)
	}
	if q.Before > 0 {
		where, args = append(where, "id < ?"), append(args, q.Before)
	}
	args = append(args, q.Limit)
	out := []Row{}
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, received_at, source, severity, text FROM syslog_messages WHERE `+
			strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Row
			if err := rows.Scan(&r.ID, &r.ReceivedAt, &r.Source, &r.Severity, &r.Text); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// Status is the instance-level health of log intake shown with the log
// page: whether the port is open, what arrived and what was dropped.
type Status struct {
	Receiver       ReceiverStats `json:"receiver"`
	Store          StoreStats    `json:"store"`
	TrackerDropped int64         `json:"tracker_dropped"`
}
