package httpapi_test

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/httpapi"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/live"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/workspace"
)

// A revoked stream counts once as revoked, never also as slow_closed.
func TestSSERevocationCountsOnce(t *testing.T) {
	e := setup(t)
	f := &sseDomains{v: map[string]int64{live.DomainPing: 1}}
	comp := live.NewComposer(f.sources(), nil)
	comp.SetWorkspaces([]string{"demo"})
	comp.ComposeOne("demo")
	api := httpapi.New(httpapi.Deps{
		Store: e.store, Auth: e.auth, Workspaces: workspace.New(e.store), Inventory: e.inv, Snapshots: e.hub,
		Live:   comp,
		SSE:    httpapi.SSEOptions{MaxPerPrincipal: 5, MaxPerWorkspace: 5, MaxEventBytes: 4096, Revalidate: time.Hour, Heartbeat: time.Hour, QueueSize: 8},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()
	defer comp.Close()
	e2 := *e
	e2.server = srv
	oper := e2.login("oper")

	_, ch, done := stream(t, srv.URL+"/api/v2/workspaces/demo/stream", oper)
	defer done()
	next(t, ch, "snapshot")
	var uid string
	if err := e.store.Reader().QueryRow(`SELECT id FROM principals WHERE username='oper'`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := e.auth.Revoke(ctx, "test", uid, "operator", "demo"); err != nil {
		t.Fatal(err)
	}
	f.bump(live.DomainPing)
	comp.ComposeOne("demo")
	next(t, ch, "revoked")
	waitSSEOpen(t, api, 0)
	st := api.SSEStats()
	if st.Revoked != 1 || st.SlowClosed != 0 {
		t.Fatalf("revoked=%d slow_closed=%d, want 1 and 0", st.Revoked, st.SlowClosed)
	}
}
