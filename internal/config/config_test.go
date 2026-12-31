package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The two kiosk settings are gone; a file written before still loads.
func TestLoadAppliesDefaultsAndOverrides(t *testing.T) {
	path := write(t, `{"data_dir": "/var/lib/monitor", "session_idle_timeout": "10m", "kiosk_max_ttl": "2160h", "kiosk_session_ttl": "2160h"}`)
	cfg, err := Load(path, func(key string) string {
		if key == "MONITOR_LISTEN" {
			return "127.0.0.1:19000"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:19000" || cfg.SessionIdleTimeout.D() != 10*time.Minute {
		t.Fatalf("config: %+v", cfg)
	}
	if cfg.DatabasePath() != "/var/lib/monitor/monitor.db" || cfg.KeyDir() != "/var/lib/monitor/keys" {
		t.Fatal("derived paths")
	}
}

func TestValidationRejectsUnsafeOrInvalidValues(t *testing.T) {
	cases := map[string]string{
		"hostname listen":  `{"data_dir": "/d", "listen": "localhost:18090"}`,
		"relative dir":     `{"data_dir": "data"}`,
		"unknown field":    `{"data_dir": "/d", "lisen": "127.0.0.1:1"}`,
		"bad duration":     `{"data_dir": "/d", "write_timeout": 5}`,
		"idle > absolute":  `{"data_dir": "/d", "session_idle_timeout": "96h"}`,
		"revoked active":   `{"data_dir": "/d", "revoked_backup_keys": ["k1"]}`,
		"bad origin":       `{"data_dir": "/d", "allowed_origins": ["evil.example"]}`,
		"too many readers": `{"data_dir": "/d", "read_connections": 99}`,
		"two documents":    `{"data_dir": "/d"} {"data_dir": "/e"}`,
		"infra tick 0":     `{"data_dir": "/d", "infra_refresh_interval": "500ms"}`,
		"infra tick 31s":   `{"data_dir": "/d", "infra_refresh_interval": "31s"}`,
		"relative ap dir":  `{"data_dir": "/d", "infra_ap_target_dir": "targets"}`,
		"proxy header":     `{"data_dir": "/d", "trusted_proxy_header": "X-Client-IP"}`,
	}
	for name, body := range cases {
		if _, err := Load(write(t, body), nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Load(write(t, `{"data_dir": "/d", "listen": "[::1]:18090"}`), nil); err != nil {
		t.Fatalf("IPv6 loopback rejected: %v", err)
	}
	if cfg, err := Load(write(t, `{"data_dir": "/d", "trusted_proxy_header": "X-Forwarded-For"}`), nil); err != nil || cfg.TrustedProxyHeader != "X-Forwarded-For" {
		t.Fatalf("trusted_proxy_header: %+v %v", cfg.TrustedProxyHeader, err)
	}
	big := `{"data_dir": "/d", "log_level": "` + strings.Repeat("x", MaxFileBytes) + `"}`
	if _, err := Load(write(t, big), nil); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("oversized config: %v", err)
	}
}

// The web page is served on the venue LAN by the server's IP; Prometheus stays
// on loopback.
func TestListenAddresses(t *testing.T) {
	for _, listen := range []string{"0.0.0.0:8088", "192.168.1.20:8088", "[::]:8088", "127.0.0.1:8080"} {
		cfg, err := Load(write(t, `{"data_dir": "/d", "listen": "`+listen+`"}`), nil)
		if err != nil || cfg.Listen != listen {
			t.Errorf("%s: %v", listen, err)
		}
	}
	for name, body := range map[string]string{
		"host name":      `{"data_dir": "/d", "listen": "monitor.local:8088"}`,
		"bad port":       `{"data_dir": "/d", "listen": "0.0.0.0:99999"}`,
		"no address":     `{"data_dir": "/d", "listen": ":8088"}`,
		"multicast":      `{"data_dir": "/d", "listen": "224.0.0.1:8088"}`,
		"lan prometheus": `{"data_dir": "/d", "listen": "0.0.0.0:8088", "prometheus_url": "http://192.168.1.20:19090"}`,
	} {
		if _, err := Load(write(t, body), nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// The environment override goes through the same check.
	if _, err := Load(write(t, `{"data_dir": "/d"}`), func(k string) string {
		if k == "MONITOR_LISTEN" {
			return "monitor.local:8088"
		}
		return ""
	}); err == nil {
		t.Error("MONITOR_LISTEN is not checked")
	}
}

// What an installation up to 2.3.1 wrote still loads; one that was installed
// for a trial, which never sent anything, does not become a real one unasked.
func TestRetiredDeployMode(t *testing.T) {
	const dirs = `"monitor_infra_target_dir": "/d/targets/infra", "infra_snmp_target_dir": "/d/targets/snmp"`
	cfg, err := Load(write(t, `{"data_dir": "/d", "deploy_mode": "standalone", "shadow_mode": false, "shadow_collection_approved": true, `+dirs+`}`), nil)
	if err != nil || !cfg.NotificationsEnabled || cfg.SyslogAddress() != "0.0.0.0:514" {
		t.Fatalf("%+v %v", cfg, err)
	}
	for _, body := range []string{`"shadow_mode": true`, `"deploy_mode": "shadow"`} {
		if _, err := Load(write(t, `{"data_dir": "/d", `+body+`}`), nil); err == nil || !strings.Contains(err.Error(), "install anew") {
			t.Errorf("%s: %v", body, err)
		}
	}
	if _, err := Load(write(t, `{"data_dir": "/d", "monitor_infra_target_dir": "/d/targets", "infra_snmp_target_dir": "/d/targets/snmp"}`), nil); err == nil {
		t.Error("overlapping target directories accepted")
	}
}
