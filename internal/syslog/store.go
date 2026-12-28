package syslog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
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
	return &Store{DB: db, MaxAge: maxAge, MaxRows: maxRows, queue: make(chan Row, queued)}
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
	t := time.NewTicker(writeEvery)
	defer t.Stop()
	pruned := s.written.Load()
	for {
		select {
		case <-ctx.Done():
			flush, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			s.drain(flush, report)
			cancel()
			return
		case <-t.C:
			s.tick(ctx, report)
			// A storm brings in an hour more than is kept in a week.
			if n := s.written.Load(); n-pruned > int64(s.MaxRows/10) {
				pruned = n
				if err := s.Prune(ctx, time.Now()); err != nil && report != nil {
					report(err)
				}
			}
		}
	}
}

// tick keeps writing full batches (bounded per tick, so the shared writer
// is not held for long).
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

// batchRows is the most rows written in one transaction, maxBatchesPerTick
// the most batches every writeEvery. The queue holds what a storm of ten
// thousand messages a second brings in three seconds: written once a second
// from a queue of eight thousand, such a storm lost some.
const (
	batchRows         = 2000
	maxBatchesPerTick = 4
	writeEvery        = 200 * time.Millisecond
	queued            = 32768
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

// pruneRows is the most rows one transaction deletes: the shared writer is
// not held for long.
const pruneRows = 20_000

// Prune deletes messages older than MaxAge and, beyond MaxRows, the oldest of
// the devices that sent the most: a switch that floods the log pushes out its
// own messages, not those of the others.
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	if err := s.deleteAll(ctx, `received_at < ?`, timefmt.Format(now.Add(-s.MaxAge))); err != nil {
		return err
	}
	type source struct {
		ws, address string
		rows        int
	}
	var list []source
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		list = nil
		rows, err := tx.QueryContext(ctx, `SELECT workspace_id, source, count(*) FROM syslog_messages GROUP BY workspace_id, source`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x source
			if err := rows.Scan(&x.ws, &x.address, &x.rows); err != nil {
				return err
			}
			list = append(list, x)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	counts := make([]int, len(list))
	for i, x := range list {
		counts[i] = x.rows
	}
	share := fairShare(counts, s.MaxRows)
	for _, x := range list {
		if x.rows <= share {
			continue
		}
		var last int64
		if err := s.DB.Reader().QueryRowContext(ctx, `SELECT id FROM syslog_messages WHERE workspace_id=? AND source=? ORDER BY id DESC LIMIT 1 OFFSET ?`, x.ws, x.address, share).Scan(&last); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		if err := s.deleteAll(ctx, `workspace_id=? AND source=? AND id<=?`, x.ws, x.address, last); err != nil {
			return err
		}
	}
	return nil
}

// fairShare is the most rows each may keep so that together they keep at most
// total: who has fewer keeps all.
func fairShare(counts []int, total int) int {
	sorted := slices.Sorted(slices.Values(counts))
	for i, n := range sorted {
		if share := total / (len(sorted) - i); n > share {
			return share
		}
		total -= n
	}
	return math.MaxInt
}

// deleteAll deletes the messages that match where, pruneRows at a time.
func (s *Store) deleteAll(ctx context.Context, where string, args ...any) error {
	for {
		var n int64
		if err := s.DB.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `DELETE FROM syslog_messages WHERE id IN (SELECT id FROM syslog_messages WHERE `+where+` LIMIT ?)`, append(slices.Clone(args), pruneRows)...)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			return err
		}); err != nil {
			return err
		}
		if n < pruneRows {
			return nil
		}
	}
}

// Query selects stored messages, newest first.
type Query struct {
	Source string // exact source address
	// Sources keeps those of any of these addresses (nil: all).
	Sources []string
	Text    string // case-insensitive substring
	// MaxSeverity keeps messages at least this severe (0..7, -1: all).
	MaxSeverity int
	// From and To bound the time the message was received (zero: open).
	From, To time.Time
	Before   int64 // id cursor (0: newest)
	Limit    int   // 1..500 (default 200)
	// Oldest: the first ones instead of the last ones, oldest first.
	Oldest bool
}

// List returns ws's messages matching q.
func (s *Store) List(ctx context.Context, ws string, q Query) ([]Row, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 200
	}
	var where []string
	args := []any{ws}
	add := func(cond string, v ...any) { where, args = append(where, cond), append(args, v...) }
	where = append(where, "workspace_id = ?")
	if q.Source != "" {
		add("source = ?", q.Source)
	}
	if q.Sources != nil {
		list, err := json.Marshal(q.Sources)
		if err != nil {
			return nil, err
		}
		// The + keeps the rows in the order of id: no sort.
		add("+source IN (SELECT value FROM json_each(?))", string(list))
	}
	if q.Text != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q.Text)
		add(`text LIKE ? ESCAPE '\'`, "%"+esc+"%")
	}
	if q.MaxSeverity >= 0 && q.MaxSeverity <= 7 {
		add("severity BETWEEN 0 AND ?", q.MaxSeverity)
	}
	// Messages are stored in the order they came. The bounds by id lead to the
	// time asked for instead of reading everything since.
	if !q.From.IsZero() {
		from := timefmt.Format(q.From)
		add("+received_at >= ?", from)
		add("id >= coalesce((SELECT id FROM syslog_messages WHERE received_at >= ? ORDER BY received_at LIMIT 1), 9223372036854775807)", from)
	}
	if !q.To.IsZero() {
		to := timefmt.Format(q.To)
		add("+received_at <= ?", to)
		add("id <= coalesce((SELECT id FROM syslog_messages WHERE received_at > ? ORDER BY received_at LIMIT 1), 9223372036854775807)", to)
	}
	if q.Before > 0 {
		add("id < ?", q.Before)
	}
	// A search reads until it has enough: with rare words that is the whole
	// table, which is several times faster in its own order than through the
	// index of the Workspace.
	table := "syslog_messages"
	if q.Source == "" && (q.Text != "" || q.MaxSeverity >= 0 && q.MaxSeverity < 7) {
		table += " NOT INDEXED"
	}
	args = append(args, q.Limit)
	order := "DESC"
	if q.Oldest {
		order = "ASC"
	}
	out := []Row{}
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, received_at, source, severity, text FROM `+table+` WHERE `+
			strings.Join(where, " AND ")+` ORDER BY id `+order+` LIMIT ?`, args...)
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

// Around are the messages of sources in [from, to], the newest first: the
// each last ones before at and the each first ones after it. more: there were
// more than that.
func (s *Store) Around(ctx context.Context, ws string, sources []string, from, at, to time.Time, each int) (out []Row, more bool, err error) {
	if len(sources) == 0 {
		return []Row{}, false, nil
	}
	after, err := s.List(ctx, ws, Query{Sources: sources, MaxSeverity: -1, From: at, To: to, Limit: each + 1, Oldest: true})
	if err != nil {
		return nil, false, err
	}
	before, err := s.List(ctx, ws, Query{Sources: sources, MaxSeverity: -1, From: from, To: at.Add(-time.Nanosecond), Limit: each + 1})
	if err != nil {
		return nil, false, err
	}
	more = len(after) > each || len(before) > each
	after = after[:min(len(after), each)]
	slices.Reverse(after)
	return append(after, before[:min(len(before), each)]...), more, nil
}

// Since is when the oldest message that is kept of ws came, zero without any.
func (s *Store) Since(ctx context.Context, ws string) (time.Time, error) {
	var at string
	err := s.DB.Reader().QueryRowContext(ctx, `SELECT received_at FROM syslog_messages WHERE workspace_id=? ORDER BY id LIMIT 1`, ws).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return timefmt.Parse(at)
}

// Status is the instance-level health of log intake shown with the log
// page: whether the port is open, what arrived and what was dropped.
type Status struct {
	Receiver       ReceiverStats `json:"receiver"`
	Store          StoreStats    `json:"store"`
	TrackerDropped int64         `json:"tracker_dropped"`
}
