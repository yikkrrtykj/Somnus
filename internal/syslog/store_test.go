package syslog

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
)

func TestStoreWritesQueriesAndPrunes(t *testing.T) {
	ctx := context.Background()
	db := testutil.Store(t)
	testutil.Workspace(t, db, "ws1")
	s := NewStore(db, 24*time.Hour, 1000)
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	s.Enqueue("ws1", "192.0.2.10", ParseFrame([]byte("<189>%LINK-3-UPDOWN: Interface Gi1/0/1, changed state to up")), at)
	s.Enqueue("ws1", "192.0.2.11", ParseFrame([]byte("<187>%PM-4-ERR_DISABLE: 100%_off error detected on Gi1/0/2, putting Gi1/0/2 in err-disable state")), at.Add(time.Second))
	s.Enqueue("ws1", "192.0.2.10", ParseFrame([]byte("plain text")), at.Add(2*time.Second))
	s.Enqueue("gone", "192.0.2.10", ParseFrame([]byte("<189>workspace removed")), at)
	if _, err := s.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if st := s.Stats(); st.Written != 4 || st.Dropped != 0 {
		t.Fatalf("stats %+v", st)
	}
	all, err := s.List(ctx, "ws1", Query{MaxSeverity: -1})
	if err != nil || len(all) != 3 || all[0].Text != "plain text" || all[0].Severity != -1 {
		t.Fatalf("got %+v %v", all, err)
	}
	if got, _ := s.List(ctx, "gone", Query{MaxSeverity: -1}); len(got) != 0 {
		t.Fatal("a message for a missing workspace was stored")
	}
	if got, _ := s.List(ctx, "ws1", Query{Source: "192.0.2.10", MaxSeverity: -1}); len(got) != 2 {
		t.Fatalf("source filter: %+v", got)
	}
	// LIKE wildcards in the search are literal.
	if got, _ := s.List(ctx, "ws1", Query{Text: "100%_OFF", MaxSeverity: -1}); len(got) != 1 {
		t.Fatalf("text filter: %+v", got)
	}
	if got, _ := s.List(ctx, "ws1", Query{Text: "%_", MaxSeverity: -1}); len(got) != 1 {
		t.Fatalf("literal percent: %+v", got)
	}
	if got, _ := s.List(ctx, "ws1", Query{MaxSeverity: 4}); len(got) != 1 || got[0].Severity != 3 {
		t.Fatalf("severity filter: %+v", got)
	}
	if got, _ := s.List(ctx, "ws1", Query{Before: all[0].ID, Limit: 1, MaxSeverity: -1}); len(got) != 1 || got[0].ID != all[1].ID {
		t.Fatalf("cursor: %+v", got)
	}
	if err := s.Prune(ctx, at.Add(24*time.Hour+time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, "ws1", Query{MaxSeverity: -1}); len(got) != 2 {
		t.Fatalf("age prune: %+v", got)
	}
	s.MaxRows = 1
	if err := s.Prune(ctx, at); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.List(ctx, "ws1", Query{MaxSeverity: -1}); len(got) != 1 || got[0].Text != "plain text" {
		t.Fatalf("row prune: %+v", got)
	}
}

func TestStoreQueueIsBounded(t *testing.T) {
	s := &Store{queue: make(chan Row, 1)}
	if !s.Enqueue("w", "a", Frame{Text: strings.Repeat("x", 3000)}, time.Now()) || s.Enqueue("w", "a", Frame{}, time.Now()) {
		t.Fatal("queue bound")
	}
	if r := <-s.queue; len(r.Text) != MaxDatagram {
		t.Fatalf("text not cut: %d", len(r.Text))
	}
	if s.Stats().Dropped != 1 {
		t.Fatal("drop not counted")
	}
}

func TestReceiverAcceptsOnlyPlannedSources(t *testing.T) {
	known := netip.MustParseAddr("127.0.0.1")
	var mu sync.Mutex
	var got []string
	done := make(chan struct{}, 4)
	r := &Receiver{
		Resolve: func(a netip.Addr) (string, bool) { return "ws1", a == known },
		Handle: func(ws string, src netip.Addr, f Frame, _ time.Time) {
			mu.Lock()
			got = append(got, ws+" "+src.String()+" "+f.Text)
			mu.Unlock()
			done <- struct{}{}
		},
	}
	if err := r.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { r.Run(ctx); close(stopped) }()
	c, err := net.Dial("udp", r.Stats().Listening)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("<189>hello")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("message not received")
	}
	cancel()
	<-stopped
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != "ws1 127.0.0.1 hello" {
		t.Fatalf("got %v", got)
	}

	// Unknown sources are counted, listed (latest 16) and dropped.
	for i := range 20 {
		r.accept(netip.AddrFrom4([4]byte{198, 51, 100, byte(i)}), []byte("x"), time.Unix(int64(i), 0))
	}
	st := r.Stats()
	if st.Unknown != 20 || len(st.UnknownSources) != 16 || st.UnknownSources[0] != "198.51.100.19" || st.Accepted != 1 {
		t.Fatalf("stats %+v", st)
	}
	if len(got) != 1 {
		t.Fatal("unknown source handled")
	}
}

// Stopping writes everything queued, past the size of one batch.
func TestStoreRunDrainsTheQueueOnStop(t *testing.T) {
	db := testutil.Store(t)
	testutil.Workspace(t, db, "ws1")
	s := NewStore(db, 24*time.Hour, 100000)
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	const n = 5000
	for i := 0; i < n; i++ {
		if !s.Enqueue("ws1", "192.0.2.10", ParseFrame([]byte("<189>queued")), at) {
			t.Fatal("queue full")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Run(ctx, func(err error) { t.Error(err) })
	if st := s.Stats(); st.Written != n || st.Dropped != 0 || st.Queued != 0 {
		t.Fatalf("stats %+v", st)
	}
}

// A queue the shutdown write cannot finish is counted as dropped.
func TestStoreDrainCountsWhatItCannotWrite(t *testing.T) {
	s := &Store{queue: make(chan Row, 4)}
	for i := 0; i < 3; i++ {
		s.Enqueue("w", "a", Frame{}, time.Now())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.drain(ctx, nil)
	if st := s.Stats(); st.Dropped != 3 || st.Queued != 0 {
		t.Fatalf("stats %+v", st)
	}
}

// One tick writes every full batch that is queued (bounded per tick), so a
// burst of more than one batch is written within a second, not at 2000
// rows a second.
func TestStoreWritesSeveralBatchesPerTick(t *testing.T) {
	db := testutil.Store(t)
	testutil.Workspace(t, db, "ws1")
	s := NewStore(db, 24*time.Hour, 100000)
	at := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5000; i++ {
		if !s.Enqueue("ws1", "192.0.2.10", ParseFrame([]byte("<189>%LINK-3-UPDOWN: Interface Gi1/0/1, changed state to up")), at) {
			t.Fatal("queue full")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, nil); close(done) }()
	deadline := time.Now().Add(1800 * time.Millisecond)
	for s.Stats().Written < 5000 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	written := s.Stats().Written
	cancel()
	<-done
	if written != 5000 {
		t.Fatalf("one tick wrote %d of 5000 queued rows", written)
	}
}
