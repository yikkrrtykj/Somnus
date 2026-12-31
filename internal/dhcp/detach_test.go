package dhcp

import (
	"context"
	"errors"
	"io"
	"net"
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

// A Kea read leaves no keep-alive connection open: each read builds its
// own HTTP client, so an idle connection left behind would pile up an fd
// and two goroutines per read.
func TestKeaReadLeavesNoIdleConnection(t *testing.T) {
	var open atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "config-get") {
			w.Write([]byte(`[{"result":3,"text":"empty"}]`))
			return
		}
		w.Write([]byte(`[{"result":0,"arguments":{"Dhcp4":{"subnet4":[]}}}]`))
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed, http.StateHijacked:
			open.Add(-1)
		}
	}
	srv.Start()
	defer srv.Close()
	fp := "k"
	s := &Service{Provider: provider(Config{Kind: KindKea, URL: srv.URL}, &fp), Total: 5 * time.Second}
	if v, err := s.Dashboard(context.Background(), "ws", false); err != nil || v.State != "valid" {
		t.Fatalf("read: %+v %v", v, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for open.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := open.Load(); n != 0 {
		t.Fatalf("%d connection(s) left open after the read", n)
	}
}

// A service that stops does not wait for a device that does not answer, and
// what ended then says nothing about the device.
func TestStoppingEndsTheReadsInHand(t *testing.T) {
	asked := make(chan struct{}, 4)
	silent := func(context.Context, string, string) (net.Conn, error) {
		c, far := net.Pipe()
		go io.Copy(io.Discard, far)
		asked <- struct{}{}
		return c, nil
	}
	cfg := ciscoCfg("192.0.2.1:23")
	for name, read := range map[string]func(*Service) error{
		"pools": func(s *Service) error {
			v, err := s.Dashboard(context.Background(), "ws", false)
			if v.Error != "" {
				t.Errorf("reported as a device failure: %s", v.Error)
			}
			return err
		},
		"leases": func(s *Service) error { _, err := s.Leases(context.Background(), "ws"); return err },
		"login":  func(s *Service) error { _, err := s.Test(context.Background(), "ws"); return err },
		"host key": func(s *Service) error {
			_, err := s.ProbeHostKey(context.Background(), "ws", &HostKeyProbeRequest{Address: "192.0.2.1"})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			stopping, stop := context.WithCancel(context.Background())
			defer stop()
			fp := "s"
			s := &Service{Provider: provider(cfg, &fp), Dial: silent, Stopping: stopping, Step: 20 * time.Second, Total: 20 * time.Second}
			go func() {
				<-asked
				stop()
			}()
			began := time.Now()
			if err := read(s); !errors.Is(err, context.Canceled) {
				t.Errorf("ended with %v", err)
			}
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("ended after %s", took)
			}
		})
	}
}
