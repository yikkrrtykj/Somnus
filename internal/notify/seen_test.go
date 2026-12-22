package notify

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A device that goes down while the service restarts still alerts; after a
// night without the service nothing is assumed to be up.
func TestSeenDevicesSurviveAShortRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alert_seen.json")
	now := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
	rules := Rules{Classes: map[string]ClassRule{ClassDevice: {RequireSeenOK: true}}}
	up := []Signal{{Key: "infra:sw", Class: ClassDevice, Status: StatusOK}}
	down := []Signal{{Key: "infra:sw", Class: ClassDevice, Status: StatusProblem}, {Key: "infra:new", Class: ClassDevice, Status: StatusProblem}}
	s := &Service{SeenPath: path}
	s.gateSeen("w", nil, up, rules, now)
	if err := s.keepSeen(now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("written before the interval")
	}
	saved := now.Add(seenSaveInterval)
	if err := s.keepSeen(saved); err != nil {
		t.Fatal(err)
	}
	status := func(after time.Duration) (Status, Status) {
		got := (&Service{SeenPath: path}).gateSeen("w", nil, down, rules, saved.Add(after))
		return got[0].Status, got[1].Status
	}
	if sw, fresh := status(5 * time.Minute); sw != StatusProblem || fresh != StatusUnknown {
		t.Fatalf("after a restart: %s, never seen: %s", sw, fresh)
	}
	if sw, _ := status(8 * time.Hour); sw != StatusUnknown {
		t.Fatalf("after a night: %s", sw)
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if sw, _ := status(time.Minute); sw != StatusUnknown {
		t.Fatalf("damaged file: %s", sw)
	}
}
