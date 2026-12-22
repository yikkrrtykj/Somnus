package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/config"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/ping"
)

// The devices added on the Ping page need no switch in the configuration,
// and a domain name resolves as on the host.
func TestCustomPingsAreOpenWherePublished(t *testing.T) {
	old := resolvConf
	defer func() { resolvConf = old }()
	resolvConf = filepath.Join(t.TempDir(), "resolv.conf")
	if err := os.WriteFile(resolvConf, []byte("# host\nsearch lan\nnameserver 127.0.0.53\nnameserver fe80::1\nnameserver 10.0.0.53\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := ping.Validate("w", ping.WorkspaceFile{})
	if err != nil {
		t.Fatal(err)
	}
	a := &App{Config: config.Default()}
	if got := a.withCustomPings(c).Custom; got.Enabled || got.Publish || len(got.Nameservers) != 0 {
		t.Fatalf("nowhere to publish: %+v", got)
	}
	a.Config.MonitorCustomTargetDir = "/targets/custom"
	got := a.withCustomPings(c).Custom
	if !got.Enabled || !got.Publish || len(got.Nameservers) != 2 || got.Nameservers[0].String() != "127.0.0.53:53" || got.Nameservers[1].String() != "10.0.0.53:53" {
		t.Fatalf("open: %+v", got)
	}
	own, err := ping.Validate("w", ping.WorkspaceFile{Custom: ping.CustomFile{Nameservers: []string{"10.0.0.9:53"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.withCustomPings(own).Custom.Nameservers; len(got) != 1 || got[0].String() != "10.0.0.9:53" {
		t.Fatalf("configured resolvers win: %v", got)
	}
	resolvConf += ".missing"
	if got := a.withCustomPings(c).Custom; !got.Enabled || len(got.Nameservers) != 0 {
		t.Fatalf("no resolv.conf: %+v", got)
	}
}
