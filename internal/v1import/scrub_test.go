package v1import_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/storage"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/testutil"
	"github.com/yikkrrtykj/monitor-autoconfig/internal/v1import"
)

// legacyDeferred is what BuildPlan stored as deferred_values before #184:
// retained lists and opaque maps kept their credential-looking keys.
const legacyDeferred = `{"event.team_orders":{"password":"TEAMORDERSECRET","tournament-6":[2,1]},` +
	`"isp.links":[{"api_token":"LINKTOKENSECRET","ip":"203.0.113.2","name":"Telecom","ping":"203.0.113.1","nested":{"pwd":"NESTEDPWDSECRET","level":2}}],` +
	`"unifi.controller_url":"https://admin:URLPASSSECRET@10.0.0.5:8443/manage",` +
	`"networks.firewall_management_ranges":"192.168.9.0/24"}`

var legacySecrets = []string{"TEAMORDERSECRET", "LINKTOKENSECRET", "NESTEDPWDSECRET", "URLPASSSECRET", "CONVPASSSECRET"}

func seedLegacyRun(t *testing.T, s *storage.Store, ws, run string) {
	t.Helper()
	plan, err := v1import.BuildPlan(v1import.Inputs{EventConfig: []byte("schema_version: 1\nevent:\n  name: Old\n")})
	if err != nil {
		t.Fatal(err)
	}
	report, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO import_runs (workspace_id, id, source, inputs, report, created_at)
			VALUES (?, ?, 'v1', '{}', json_set(?, '$.deferred_values', json(?), '$.conversion.unpoller_url', 'https://admin:CONVPASSSECRET@10.0.0.5:8443', '$.review.draft_id', 'draft-1'), '2026-12-10T00:00:00.000000000Z')`,
			ws, run, string(report), legacyDeferred)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// storedReport returns the stored report and the report without the two
// values ScrubStored may rewrite.
func storedReport(t *testing.T, s *storage.Store, ws, run string) (full, rest string) {
	t.Helper()
	err := s.Read(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT report, json_remove(report, '$.deferred_values', '$.conversion.unpoller_url') FROM import_runs WHERE workspace_id=? AND id=?`, ws, run).Scan(&full, &rest)
	})
	if err != nil {
		t.Fatal(err)
	}
	return full, rest
}

func TestScrubStoredRemovesLegacySecrets(t *testing.T) {
	ctx := context.Background()
	s := testutil.Store(t)
	testutil.Workspace(t, s, "w1")
	seedLegacyRun(t, s, "w1", "imp_old")
	// The legacy row is in the database file, not only in the WAL, as on a
	// server that has run for a while.
	if _, err := s.Checkpoint(ctx, "TRUNCATE"); err != nil {
		t.Fatal(err)
	}
	full, restBefore := storedReport(t, s, "w1", "imp_old")
	if !strings.Contains(full, "LINKTOKENSECRET") {
		t.Fatal("legacy row not seeded")
	}

	var audited []v1import.ScrubbedRun
	runs, err := v1import.ScrubStored(ctx, s, func(_ context.Context, _ *sql.Tx, r v1import.ScrubbedRun) error {
		audited = append(audited, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].Workspace != "w1" || runs[0].Run != "imp_old" || runs[0].Removed != 5 {
		t.Fatalf("runs = %+v", runs)
	}
	if len(audited) != 1 || audited[0] != runs[0] {
		t.Fatalf("audited = %+v", audited)
	}

	full, restAfter := storedReport(t, s, "w1", "imp_old")
	for _, secret := range legacySecrets {
		if strings.Contains(full, secret) {
			t.Fatalf("report still carries %s: %s", secret, full)
		}
	}
	// Everything else (review link, the rest of conversion) is unchanged.
	if restAfter != restBefore {
		t.Fatalf("report outside deferred_values changed:\nbefore %s\nafter  %s", restBefore, restAfter)
	}
	var got struct {
		Deferred   map[string]any `json:"deferred_values"`
		Conversion struct {
			UnpollerURL string `json:"unpoller_url"`
		} `json:"conversion"`
	}
	if err := json.Unmarshal([]byte(full), &got); err != nil {
		t.Fatal(err)
	}
	if got.Conversion.UnpollerURL != "https://10.0.0.5:8443" {
		t.Fatalf("conversion.unpoller_url = %q", got.Conversion.UnpollerURL)
	}
	want := map[string]any{
		"event.team_orders":                   map[string]any{"tournament-6": []any{2.0, 1.0}},
		"isp.links":                           []any{map[string]any{"ip": "203.0.113.2", "name": "Telecom", "ping": "203.0.113.1", "nested": map[string]any{"level": 2.0}}},
		"unifi.controller_url":                "https://10.0.0.5:8443/manage",
		"networks.firewall_management_ranges": "192.168.9.0/24",
	}
	if g, w := normalise(t, got.Deferred), normalise(t, want); !jsonEqual(g, w) {
		t.Fatalf("deferred_values = %#v, want %#v", got.Deferred, want)
	}

	// The old content is gone from the files themselves, not only from the row.
	for _, path := range []string{s.Path(), s.Path() + "-wal"} {
		raw, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		for _, secret := range legacySecrets {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("%s still holds %s", path, secret)
			}
		}
	}

	// secure_delete is back to its setting on the writer connection.
	var sd int
	if err := s.Write(ctx, func(tx *sql.Tx) error { return tx.QueryRow(`PRAGMA secure_delete`).Scan(&sd) }); err != nil {
		t.Fatal(err)
	}
	if sd != 0 {
		t.Fatalf("secure_delete left at %d", sd)
	}

	// A second run finds nothing, and the import gate still reads the plan.
	again, err := v1import.ScrubStored(ctx, s, func(context.Context, *sql.Tx, v1import.ScrubbedRun) error {
		t.Fatal("audit called for a clean run")
		return nil
	})
	if err != nil || len(again) != 0 {
		t.Fatalf("second scrub = %+v, %v", again, err)
	}
	err = s.Read(ctx, func(tx *sql.Tx) error {
		_, plan, err := v1import.LatestPlanTx(ctx, tx, "w1")
		if err == nil && plan.Settings.EventName != "Old" {
			t.Fatalf("plan settings = %+v", plan.Settings)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestScrubStoredLeavesCleanRunsAlone(t *testing.T) {
	ctx := context.Background()
	s := testutil.Store(t)
	testutil.Workspace(t, s, "w1")
	runs, err := v1import.ScrubStored(ctx, s, nil)
	if err != nil || len(runs) != 0 {
		t.Fatalf("empty database: %+v, %v", runs, err)
	}
	plan, err := v1import.BuildPlan(v1import.Inputs{EventConfig: []byte("schema_version: 1\nevent:\n  name: New\nisp:\n  links:\n    - name: Telecom\n      ping: 203.0.113.1\n")})
	if err != nil {
		t.Fatal(err)
	}
	report, _ := json.Marshal(plan)
	err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO import_runs (workspace_id, id, source, inputs, report, created_at) VALUES ('w1', 'imp_new', 'v1', '{}', ?, '2026-12-17T00:00:00.000000000Z')`, string(report))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	before, _ := storedReport(t, s, "w1", "imp_new")
	if runs, err := v1import.ScrubStored(ctx, s, nil); err != nil || len(runs) != 0 {
		t.Fatalf("clean run scrubbed: %+v, %v", runs, err)
	}
	if after, _ := storedReport(t, s, "w1", "imp_new"); after != before {
		t.Fatalf("clean report rewritten:\n%s\n%s", before, after)
	}
}

// New imports drop the user:password part of a retained URL.
func TestPlanStripsURLCredentials(t *testing.T) {
	plan, err := v1import.BuildPlan(v1import.Inputs{EventConfig: []byte("event:\n  name: U\nunifi:\n  controller_url: https://admin:URLPASSSECRET@10.0.0.5:8443\n")})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(plan)
	if strings.Contains(string(raw), "URLPASSSECRET") {
		t.Fatalf("plan carries URL password: %s", raw)
	}
	if got := plan.Deferred["unifi.controller_url"]; got != "https://10.0.0.5:8443" {
		t.Fatalf("controller_url = %v", got)
	}
	if plan.Conversion.UnpollerURL != "https://10.0.0.5:8443" {
		t.Fatalf("unpoller_url = %q", plan.Conversion.UnpollerURL)
	}
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
