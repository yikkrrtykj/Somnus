package dhcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A caller that goes away (browser closed or reloaded) does not cut the
// device read short: the read finishes and is cached, and no cancellation
// is recorded as a device timeout for everyone else.
func TestDashboardReadSurvivesCallerCancel(t *testing.T) {
	var n atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "config-get") {
			w.Write([]byte(`[{"result":3,"text":"empty"}]`))
			return
		}
		n.Add(1)
		<-release
		w.Write([]byte(`[{"result":0,"arguments":{"Dhcp4":{"subnet4":[]}}}]`))
	}))
	defer srv.Close()
	fp := "d"
	s := &Service{Provider: provider(Config{Kind: KindKea, URL: srv.URL}, &fp), Total: 5 * time.Second}

	// Metrics readers never trigger a device read, even with no cache.
	if v, err := s.CachedDashboard(context.Background(), "ws"); err != nil || v.State != "unknown" || n.Load() != 0 {
		t.Fatalf("cached view before any read: %+v %v (device reads %d)", v, err, n.Load())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Dashboard(ctx, "ws", false); close(done) }()
	for n.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("dashboard read did not return")
	}
	v, err := s.CachedDashboard(context.Background(), "ws")
	if err != nil || v.State != "valid" || v.Error != "" {
		t.Fatalf("caller cancel recorded as a device failure: %+v %v", v, err)
	}
	if n.Load() != 1 {
		t.Fatalf("device reads: %d", n.Load())
	}
}
