package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func series(n int, step time.Duration, f func(i int, s *Sample)) []Sample {
	t0 := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	out := make([]Sample, n)
	for i := range out {
		out[i] = Sample{
			At:                t0.Add(time.Duration(i) * step),
			Ready:             true,
			ReadyStatus:       200,
			ReadyMillis:       2,
			RSSBytes:          100 << 20,
			OpenFiles:         40,
			ProcessAlive:      true,
			ProcessStartTicks: 1001,
			ProcessCmdline:    "/usr/local/bin/monitor serve",
		}
		if f != nil {
			f(i, &out[i])
		}
	}
	return out
}

var th = Thresholds{
	MinAvailability: 0.999,
	MaxReadyMillis:  500,
	MaxRSSGrowth:    0.25,
	MaxFDGrowth:     64,
	MaxWALBytes:     256 << 20,
	MaxSampleGap:    30 * time.Second,
	Warmup:          10 * time.Minute,
	ShadowNoSend:    true,
}

func TestShortRunNeverClaims72h(t *testing.T) {
	rep := EvaluateWithOptions(series(30, 10*time.Second, nil), 72*time.Hour, th, EvalOptions{Mode: "self-test"})
	if rep.Verdict != "self_test_passed" {
		t.Fatalf("verdict %s", rep.Verdict)
	}
	long := Thresholds{MinAvailability: 0.999, MaxReadyMillis: 500, MaxRSSGrowth: 0.25, MaxFDGrowth: 64, MaxWALBytes: 256 << 20, Warmup: 10 * time.Minute, ShadowNoSend: true}
	// A self-test never yields an acceptance verdict, however long: 72 h of
	// idle /readyz is not a shadow acceptance.
	rep = EvaluateWithOptions(series(7, 12*time.Hour, nil), 72*time.Hour, long, EvalOptions{Mode: "self-test"})
	if rep.Verdict != "self_test_passed" {
		t.Fatalf("self-test 72h: %s %v", rep.Verdict, rep.Failures)
	}
	full := series(7, 12*time.Hour, withEvidence)
	opts := EvalOptions{Mode: "standalone", BinarySHA256: "ab", BinaryVersion: "2.0.0-rc.2", ConfigSHA256: "cd"}
	if rep = EvaluateWithOptions(full, 72*time.Hour, long, opts); rep.Verdict != "passed_72h" {
		t.Fatalf("standalone 72h with evidence: %s %v %v", rep.Verdict, rep.Failures, rep.MissingEvidence)
	}
	// A lowered -require is a short run, never a "passed" verdict.
	if rep = EvaluateWithOptions(full, time.Hour, long, opts); rep.Verdict != "short_run_passed" {
		t.Fatalf("require 1h: %s", rep.Verdict)
	}
	// Each piece of runtime evidence is required.
	for name, drop := range map[string]func(*Sample){
		"runtime_health":  func(s *Sample) { s.HealthSeen = false },
		"players_runtime": func(s *Sample) { s.PlayersFresh = false },
		"cpu":             func(s *Sample) { s.CPUSeconds = 0 },
		"live_sse_event":  func(s *Sample) { s.SSEOK = false },
	} {
		partial := series(7, 12*time.Hour, func(i int, s *Sample) { withEvidence(i, s); drop(s) })
		rep = EvaluateWithOptions(partial, 72*time.Hour, long, opts)
		if rep.Verdict == "passed_72h" || (rep.Verdict == "incomplete_evidence" && !slices.Contains(rep.MissingEvidence, name)) {
			t.Errorf("%s: %s %v %v", name, rep.Verdict, rep.MissingEvidence, rep.Failures)
		}
	}
	if rep = EvaluateWithOptions(full, 72*time.Hour, long, EvalOptions{Mode: "standalone"}); rep.Verdict != "incomplete_evidence" ||
		!slices.Contains(rep.MissingEvidence, "binary_identity") || !slices.Contains(rep.MissingEvidence, "config_sha256") {
		t.Fatalf("unbound binary/config: %s %v", rep.Verdict, rep.MissingEvidence)
	}
}

// withEvidence fills a sample with the runtime evidence a standalone run
// collects from a healthy instance.
func withEvidence(i int, s *Sample) {
	s.CPUSeconds = 10 + float64(i)*60
	s.DBReadAttempted = true
	s.LiveAttempted, s.LiveOK, s.LiveStatus, s.LiveMillis = true, true, 200, 5
	s.SSEAttempted, s.SSEOK = true, true
	s.PromAttempted, s.PromOK, s.PromUpTargets, s.PromStaleSeconds, s.PromQueryMillis = true, true, 9, 2, 3
	s.HealthSeen, s.HeapAllocBytes, s.Goroutines = true, 20<<20, 80
	s.PingFresh, s.InfraFresh, s.PlayersFresh = true, true, true
}

func TestRuntimeEvidenceFailures(t *testing.T) {
	long := Thresholds{MinAvailability: 0.999, MaxReadyMillis: 500, MaxRSSGrowth: 0.25, MaxFDGrowth: 64, MaxWALBytes: 256 << 20, Warmup: time.Hour,
		ShadowNoSend: true, MaxCPUPercent: 200, MaxGoroutineGrowth: 500, MaxHeapGrowth: 1, MaxPromStale: time.Minute, MaxLiveMillis: 1000, MaxPromQueryMs: 1000}
	opts := EvalOptions{Mode: "shadow", BinarySHA256: "ab", BinaryVersion: "v", ConfigSHA256: "cd", V1ParityChecked: true, V1ParityPassed: true}
	for name, c := range map[string]struct {
		mut  func(i int, s *Sample)
		want string
	}{
		// An uncertain or failed delivery may have reached Feishu: it is an
		// external send even though its state is not "sent".
		"uncertain send":     {func(i int, s *Sample) { s.SendAttempts = int64(i / 3) }, "with send attempts"},
		"goroutine leak":     {func(i int, s *Sample) { s.Goroutines = 80 + i*200 }, "goroutines grew"},
		"heap growth":        {func(i int, s *Sample) { s.HeapAllocBytes = uint64(20+i*40) << 20 }, "heap grew"},
		"stale scrapes":      {func(i int, s *Sample) { s.PromStaleSeconds = float64(i * 30) }, "prometheus scrapes stale"},
		"down targets":       {func(i int, s *Sample) { s.PromDownTargets = int64(i % 2) }, "down targets"},
		"cpu":                {func(i int, s *Sample) { s.CPUSeconds = float64(i) * 12 * 3600 * 3 }, "average cpu"},
		"stale ping":         {func(i int, s *Sample) { s.PingFresh = i%2 == 0 }, "ping domain fresh"},
		"sse rejected":       {func(i int, s *Sample) { s.SSERejected = int64(i) }, "sse rejected"},
		"degraded component": {func(i int, s *Sample) { s.DegradedComps = []string{"prometheus:stale"} }, "degraded components"},
		"slow live":          {func(i int, s *Sample) { s.LiveMillis = 3000 }, "live p99"},
	} {
		rep := EvaluateWithOptions(series(7, 12*time.Hour, func(i int, s *Sample) { withEvidence(i, s); c.mut(i, s) }), 72*time.Hour, long, opts)
		if rep.Verdict != "failed" || !strings.Contains(strings.Join(rep.Failures, ";"), c.want) {
			t.Errorf("%s: %s %v", name, rep.Verdict, rep.Failures)
		}
	}
}

func TestProcStatCPU(t *testing.T) {
	raw := "123 (mon itor) S 1 123 123 0 -1 4194560 100 0 0 0 250 150 0 0 20 0 9 0 4321 0 0"
	if v, ok := parseProcStatCPU(raw); !ok || v != 4 {
		t.Fatalf("%v %v", v, ok)
	}
}

func TestFailuresAndPIDRestartAndSampleGap(t *testing.T) {
	cases := map[string]func(i int, s *Sample){
		"availability": func(i int, s *Sample) { s.Ready = i%2 == 0 },
		"rss":          func(i int, s *Sample) { s.RSSBytes = int64(100+i*10) << 20 },
		"fd":           func(i int, s *Sample) { s.OpenFiles = 40 + i*10 },
		"wal":          func(i int, s *Sample) { s.WALBytes = 300 << 20 },
		"sent":         func(i int, s *Sample) { s.Sent = int64(i / 50) },
		"gap":          func(i int, s *Sample) { s.ProcessAlive = i != 40 },
		"latency":      func(i int, s *Sample) { s.ReadyMillis = 900 },
		"pid_reuse": func(i int, s *Sample) {
			if i >= 60 {
				s.ProcessStartTicks = 2002
			}
		},
		"cmdline_changed": func(i int, s *Sample) {
			if i >= 60 {
				s.ProcessCmdline = "/tmp/other"
			}
		},
		"db_error": func(i int, s *Sample) {
			if i == 10 {
				s.DBReadError = "sqlite_busy"
			}
		},
		"sample_gap": func(i int, s *Sample) {
			if i >= 50 {
				s.At = s.At.Add(2 * time.Minute)
			}
		},
	}
	for name, f := range cases {
		rep := EvaluateWithOptions(series(120, 10*time.Second, f), 72*time.Hour, th, EvalOptions{Mode: "self-test"})
		if rep.Verdict != "failed" || len(rep.Failures) == 0 {
			t.Errorf("%s: verdict=%s failures=%v", name, rep.Verdict, rep.Failures)
		}
	}
	if rep := EvaluateWithOptions(nil, time.Hour, th, EvalOptions{Mode: "self-test"}); rep.Verdict != "no_samples" {
		t.Fatal(rep.Verdict)
	}
}

func TestProcStatParserWithSpacesInComm(t *testing.T) {
	line := "1234 (monitor (v2) daemon) S 1 1234 1234 0 -1 4194304 100 0 0 0 10 5 0 0 20 0 4 0 987654 12345678 100 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0"
	ticks, ok := parseProcStatStartTicks(line)
	if !ok || ticks != 987654 {
		t.Fatalf("got ticks=%d ok=%v", ticks, ok)
	}
}

func TestStandaloneAndShadowRejectIdleReadyzOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"ready":true}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	for _, mode := range []string{"standalone", "shadow"} {
		outDir := filepath.Join(t.TempDir(), "soak-"+mode)
		var outBuf strings.Builder
		err := run([]string{
			"-mode", mode,
			"-url", srv.URL,
			"-duration", "120ms",
			"-interval", "50ms",
			"-require", "100ms",
			"-expect-down", "firewall-snmp/192.0.2.2",
			"-out", outDir,
		}, &outBuf)
		if err == nil || !strings.Contains(err.Error(), "incomplete_evidence") {
			t.Fatalf("%s idle /readyz-only should fail with incomplete_evidence, got err=%v out=%s", mode, err, outBuf.String())
		}
		var rep Report
		if jerr := json.Unmarshal([]byte(outBuf.String()), &rep); jerr != nil {
			t.Fatalf("decode report: %v", jerr)
		}
		if rep.Verdict != "incomplete_evidence" || len(rep.MissingEvidence) < 5 {
			t.Fatalf("%s expected incomplete_evidence with missing list: %+v", mode, rep)
		}
	}
}

func TestEndToEndStandaloneAndShadowSoakRuns(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dataDir, "monitor.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE notification_deliveries (state TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0); INSERT INTO notification_deliveries(state) VALUES ('suppressed_disabled');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	cfgFile := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(cfgFile, []byte(`{"deploy_mode":"standalone"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pwFile := filepath.Join(tmp, "pw")
	if err := os.WriteFile(pwFile, []byte("secret-pass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parityFile := filepath.Join(tmp, "parity.json")
	if err := os.WriteFile(parityFile, []byte(`{"passed":true,"v1_mutated":false,"compared_targets":12}`), 0o600); err != nil {
		t.Fatal(err)
	}

	v2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"ready":true}`))
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "monitor_session", Value: "tok-1", Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"csrf_token": "c1"}})
		case "/api/v2/workspaces/demo/live":
			c, err := r.Cookie("monitor_session")
			if err != nil || c.Value != "tok-1" {
				http.Error(w, "unauth", 401)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"workspace_id": "demo",
					"domains": map[string]any{
						"system_health": map[string]any{
							"expired": false,
							"body": map[string]any{
								"component_states": map[string]any{"storage": map[string]any{"state": "ok"}, "notify": map[string]any{"state": "disabled"}},
								"domains": map[string]any{
									"ping": map[string]any{"available": true}, "infra": map[string]any{"available": true}, "players": map[string]any{"available": true},
								},
								"process":  map[string]any{"heap_alloc_bytes": 1 << 20, "goroutines": 40},
								"delivery": map[string]any{"rejected": 0, "slow_closed": 0},
							},
						},
					},
				},
			})
		case "/api/v2/workspaces/demo/stream":
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(200)
			_, _ = fmt.Fprint(w, "retry: 2000\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer v2Srv.Close()

	// Active targets: a 1 s ICMP job just scraped, a 600 s SNMP job scraped
	// 290 s ago (on time for its own interval) and one SNMP target that is
	// down; promLate makes the ICMP job 40 s late, promExtraDown adds a
	// second (unexpected) down target.
	var promLate, promExtraDown atomic.Bool
	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/targets" {
			now := time.Now()
			icmpAge := 500 * time.Millisecond
			if promLate.Load() {
				icmpAge = 41 * time.Second
			}
			tg := func(job, inst, health, iv string, age time.Duration) map[string]any {
				return map[string]any{"labels": map[string]string{"job": job, "instance": inst}, "health": health,
					"scrapeInterval": iv, "lastScrape": now.Add(-age).Format(time.RFC3339Nano)}
			}
			active := []any{
				tg("player-ping", "192.0.2.31", "up", "1s", icmpAge),
				tg("infra-switch-snmp", "core-gw", "up", "600s", 290*time.Second),
				tg("firewall-snmp", "192.0.2.2", "down", "10s", 2*time.Second),
			}
			if promExtraDown.Load() {
				active = append(active, tg("infra-core-ping", "core-1", "down", "2s", time.Second))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"activeTargets": active}})
			return
		}
		if r.URL.Path != "/api/v1/query" {
			http.NotFound(w, r)
			return
		}
		result := []any{map[string]any{"value": []any{1765188000, "4"}}}
		switch q := r.URL.Query().Get("query"); {
		case strings.Contains(q, "up==0"):
			result = []any{}
		case strings.Contains(q, "timestamp"):
			result = []any{map[string]any{"value": []any{1765188000, "1.5"}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data":   map[string]any{"resultType": "vector", "result": result},
		})
	}))
	defer promSrv.Close()

	pid := os.Getpid()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Base(self)
	for _, tc := range []struct {
		mode  string
		extra []string
	}{
		{mode: "standalone"},
		{mode: "shadow", extra: []string{"-v1-parity-file", parityFile}},
	} {
		outDir := filepath.Join(tmp, "out-"+tc.mode)
		args := []string{
			"-mode", tc.mode,
			"-url", v2Srv.URL,
			"-pid", fmt.Sprint(pid),
			"-data-dir", dataDir,
			"-workspace", "demo",
			"-username", "admin",
			"-password-file", pwFile,
			"-prom-url", promSrv.URL,
			"-config", cfgFile,
			"-binary-version", "v2.0.0-rc",
			"-expect-exe", exe,
			"-duration", "160ms",
			"-interval", "60ms",
			"-require", "100ms",
			"-expect-down", "firewall-snmp/192.0.2.2",
			"-out", outDir,
		}
		args = append(args, tc.extra...)
		var outBuf strings.Builder
		if err := run(args, &outBuf); err != nil {
			t.Fatalf("%s soak failed: %v\nout=%s", tc.mode, err, outBuf.String())
		}
		var rep Report
		if err := json.Unmarshal([]byte(outBuf.String()), &rep); err != nil {
			t.Fatal(err)
		}
		if rep.Verdict != "short_run_passed" || len(rep.MissingEvidence) != 0 || rep.BinarySHA256 == "" || rep.SamplesSHA256 == "" || rep.GoroutinesMax != 40 || rep.LiveAvailability != 1 || rep.PromAvailability != 1 || rep.SSEChecksPassed == 0 || rep.ConfigSHA256 == "" || rep.BinaryVersion != "v2.0.0-rc" {
			t.Fatalf("%s unexpected report: %+v", tc.mode, rep)
		}
		if tc.mode == "shadow" && !rep.V1ParityPassed {
			t.Fatalf("shadow mode did not record v1_parity_passed: %+v", rep)
		}
		// The 600 s job scraped 290 s ago is on time; the expected down
		// target is recorded, not hidden.
		if rep.PromStaleMaxSeconds > 1 || !slices.Equal(rep.PromExpectedDown, []string{"firewall-snmp/192.0.2.2"}) || len(rep.PromUnexpectedDown) != 0 {
			t.Fatalf("%s prometheus evidence: stale=%v expected=%v unexpected=%v", tc.mode, rep.PromStaleMaxSeconds, rep.PromExpectedDown, rep.PromUnexpectedDown)
		}
	}

	// Counter-examples: a down target that -expect-down does not list, the
	// same run without -expect-down, and a 1 s job scraped 41 s ago fail.
	for _, tc := range []struct {
		name, want string
		expect     []string
		setup      func()
	}{
		{"unexpected down", "core-1", []string{"-expect-down", "firewall-snmp/192.0.2.2"}, func() { promExtraDown.Store(true) }},
		{"no expect-down", "firewall-snmp/192.0.2.2", nil, func() {}},
		{"late scrape", "player-ping/192.0.2.31", []string{"-expect-down", "firewall-snmp/192.0.2.2"}, func() { promLate.Store(true) }},
	} {
		promLate.Store(false)
		promExtraDown.Store(false)
		tc.setup()
		var out strings.Builder
		args := append([]string{"-mode", "standalone", "-url", v2Srv.URL, "-pid", fmt.Sprint(pid), "-data-dir", dataDir,
			"-workspace", "demo", "-username", "admin", "-password-file", pwFile, "-prom-url", promSrv.URL, "-config", cfgFile,
			"-binary-version", "v2.0.0-rc", "-expect-exe", exe, "-duration", "160ms", "-interval", "60ms", "-require", "100ms",
			"-out", filepath.Join(tmp, "out-"+strings.ReplaceAll(tc.name, " ", "-"))}, tc.expect...)
		err := run(args, &out)
		if err == nil || !strings.Contains(out.String(), `"verdict": "failed"`) || !strings.Contains(out.String(), tc.want) {
			t.Fatalf("%s: want failed naming %s, err=%v out=%s", tc.name, tc.want, err, out.String())
		}
	}
	promLate.Store(false)
	promExtraDown.Store(false)

	// Bad parity file (v1_mutated=true) must fail shadow soak.
	badParity := filepath.Join(tmp, "bad-parity.json")
	_ = os.WriteFile(badParity, []byte(`{"passed":true,"v1_mutated":true,"compared_targets":12}`), 0o600)
	var badOut strings.Builder
	err = run([]string{
		"-mode", "shadow", "-url", v2Srv.URL, "-pid", fmt.Sprint(pid), "-data-dir", dataDir,
		"-workspace", "demo", "-username", "admin", "-password-file", pwFile,
		"-prom-url", promSrv.URL, "-v1-parity-file", badParity, "-expect-exe", exe,
		"-duration", "120ms", "-interval", "50ms", "-require", "100ms", "-out", filepath.Join(tmp, "out-bad-parity"),
	}, &badOut)
	if err == nil || !strings.Contains(badOut.String(), `"verdict": "failed"`) {
		t.Fatalf("expected failed verdict on v1_mutated parity file, err=%v out=%s", err, badOut.String())
	}
}

// A PID that is not the monitor executable is refused before sampling.
func TestPIDMustBeMonitor(t *testing.T) {
	err := run([]string{"-mode", "standalone", "-url", "http://127.0.0.1:1", "-pid", fmt.Sprint(os.Getpid()),
		"-duration", "60ms", "-interval", "50ms", "-out", filepath.Join(t.TempDir(), "o")}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "not monitor") {
		t.Fatalf("want pid identity refusal, got %v", err)
	}
}

// TestResourceGrowthWindows covers the cold-start failure seen in the
// blank-machine run: heap and RSS move in a GC sawtooth, so single points
// (a GC low against mid-cycle) doubled without any leak. Window maxima
// must pass that sawtooth, still fail a real leak hidden under it, and the
// fill phase before the warm-up must not set the baseline.
func TestResourceGrowthWindows(t *testing.T) {
	th := Thresholds{MinAvailability: 0.999, MaxReadyMillis: 500, MaxRSSGrowth: 0.25, MaxFDGrowth: 64, MaxWALBytes: 256 << 20,
		Warmup: 5 * time.Minute, ShadowNoSend: true, MaxGoroutineGrowth: 500, MaxHeapGrowth: 1, MaxLiveMillis: 1000, MaxPromQueryMs: 1000}
	opts := EvalOptions{Mode: "standalone", BinarySHA256: "ab", BinaryVersion: "v", ConfigSHA256: "cd"}
	const n, step = 240, 5 * time.Second                        // 20 minutes
	saw := func(i int) uint64 { return uint64(6+(i%12)) << 20 } // 6..17 MiB, period 1 min
	fill := func(i int, s *Sample) {
		withEvidence(i, s)
		// Cold-start fill for 3.5 minutes, then a plateau.
		s.RSSBytes = int64(30+min(i, 42)*17/42) << 20
		s.HeapAllocBytes = saw(i)
		if i < 42 {
			s.HeapAllocBytes = uint64(2+i/6) << 20
		}
	}
	rep := EvaluateWithOptions(series(n, step, fill), 20*time.Minute, th, opts)
	for _, f := range rep.Failures {
		if strings.Contains(f, "grew") {
			t.Fatalf("sawtooth after fill reported growth: %v (heap %d->%d, rss %d->%d, k=%d)",
				rep.Failures, rep.HeapBaseline, rep.HeapEnd, rep.RSSBaseline, rep.RSSEnd, rep.ResourceWindowSamples)
		}
	}
	if rep.ResourceWindowSamples != 18 { // 180 post-warm-up samples / 10
		t.Fatalf("window %d", rep.ResourceWindowSamples)
	}
	// The same series with a warm-up shorter than the fill: the baseline
	// lands in the fill and heap growth is reported (the tool is not
	// lenient; the operator must give a warm-up covering the fill).
	short := th
	short.Warmup = 30 * time.Second
	rep = EvaluateWithOptions(series(n, step, fill), 20*time.Minute, short, opts)
	if !contains2(rep.Failures, "heap grew") {
		t.Fatalf("fill inside the baseline window passed: %v", rep.Failures)
	}
	// A leak under the sawtooth: +3 MiB heap and +1.2 MiB RSS per minute.
	leak := func(i int, s *Sample) {
		withEvidence(i, s)
		s.HeapAllocBytes = saw(i) + uint64(i)<<20/4
		s.RSSBytes = 47<<20 + int64(i)<<20/10
	}
	rep = EvaluateWithOptions(series(n, step, leak), 20*time.Minute, th, opts)
	if rep.Verdict == "short_run_passed" || !contains2(rep.Failures, "heap grew") || !contains2(rep.Failures, "rss grew") {
		t.Fatalf("leak under sawtooth passed: %s %v (heap %d->%d rss %d->%d)", rep.Verdict, rep.Failures,
			rep.HeapBaseline, rep.HeapEnd, rep.RSSBaseline, rep.RSSEnd)
	}
}

func contains2(list []string, sub string) bool {
	return strings.Contains(strings.Join(list, ";"), sub)
}
