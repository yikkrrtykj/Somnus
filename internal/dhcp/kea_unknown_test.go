package dhcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A Kea subnet without statistics shows unknown, never total 0 / good.
func TestKeaMissingStatsAreUnknown(t *testing.T) {
	for _, mode := range []string{"unsupported", "subnet_missing"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct{ Command string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req.Command {
			case "config-get":
				w.Write([]byte(`[{"result":0,"arguments":{"Dhcp4":{"subnet4":[{"id":1,"subnet":"10.1.0.0/24","pools":[{"pool":"10.1.0.10 - 10.1.0.200"}]},{"id":2,"subnet":"10.2.0.0/24","pools":[{"pool":"10.2.0.10 - 10.2.0.200"}]}]}}}]`))
			case "stat-lease4-get":
				if mode == "unsupported" {
					w.Write([]byte(`[{"result":2,"text":"unknown command"}]`))
					return
				}
				w.Write([]byte(`[{"result":0,"arguments":{"result-set":{"columns":["subnet-id","total-addresses","assigned-addresses","declined-addresses"],"rows":[[1,191,180,0]]}}}]`))
			}
		}))
		r, _ := NewReader(Config{Kind: KindKea, URL: srv.URL}, nil, time.Second)
		d, err := r.Dashboard(context.Background())
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range d.Pools {
			if p.Name == "10.1.0.0/24" && mode == "subnet_missing" {
				if p.Total != 191 || p.Leased != 180 || len(p.Unknown) != 0 {
					t.Errorf("%s: pool with stats: %+v", mode, p)
				}
				continue
			}
			if p.Level != LevelUnknown {
				t.Errorf("%s: pool %s without stats has level %s, want unknown", mode, p.Name, p.Level)
			}
			if p.Total == 0 && len(p.Unknown) == 0 {
				t.Errorf("%s: pool %s has no stats but shows total=0 leased=0 level=%s unknown=%v; summary unknown=%v", mode, p.Name, p.Level, p.Unknown, d.Summary.Unknown)
			}
		}
	}
}
