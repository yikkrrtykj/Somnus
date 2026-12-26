package infra

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The cadences V2 adds to a V1 stack it runs beside (shadow mode).
func TestV2ScrapeDefaults(t *testing.T) {
	const file = "deploy/v2/prometheus/v2-scrape.env.example"
	b, err := os.ReadFile(filepath.Join("..", "..", file))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"PLAYER_PING_SCRAPE_INTERVAL=2s",
		"INFRA_PING_SCRAPE_INTERVAL=2s",
		"ISP_PING_SCRAPE_INTERVAL=1s",
	} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("%s missing %q", file, want)
		}
	}
}
