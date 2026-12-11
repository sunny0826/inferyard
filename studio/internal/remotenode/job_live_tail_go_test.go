package remotenode

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveRunTailerAndExclusivityPureGo(t *testing.T) {
	t.Setenv("PATH", "")
	runDir := filepath.Join(t.TempDir(), "run-tail-1")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	inputs := map[string]any{
		"documents": map[string]any{
			"config":    map[string]any{"payload": map[string]any{"telemetry": map[string]any{"interval_ms": 500}}},
			"bundle":    map[string]any{"payload": map[string]any{"cases": []any{map[string]any{"case_id": "c1", "category": "math", "prompt": "1+1?", "reference_answer": "2"}}}},
			"selection": map[string]any{"payload": map[string]any{"case_ids": []any{"c1"}}},
		},
	}
	if err := writeAtomicPrivateJSON(filepath.Join(runDir, "inputs.json"), inputs); err != nil {
		t.Fatal(err)
	}
	tailer := newLiveRunTailer(runDir)
	evLines := strings.Join([]string{
		`{"seq":1,"phase":"formal","utc":"2026-12-11T00:00:01Z","request_id":"r1","event_type":"request_started","data":{"case_id":"c1","plan_index":0}}`,
		`{"seq":2,"phase":"formal","utc":"2026-12-11T00:00:02Z","request_id":"r1","event_type":"content","data":{"text":"ans="}}`,
		`{"seq":3,"phase":"formal","utc":"2026-12-11T00:00:03Z","request_id":"r1","event_type":"request_finished","data":{"execution_state":"completed","content":"2","t_send_ns":1000000000,"t_terminal_ns":1250000000}}`,
		`{"seq":4,"phase":"formal","utc":"2026-12-11T00:00:03Z","request_id":"r1","event_type":"score","data":{"category":"math","quality_state":"pass"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "events.jsonl"), []byte(evLines), 0o600); err != nil {
		t.Fatal(err)
	}
	memLines := strings.Join([]string{
		`{"seq":1,"phase":"formal","utc":"2026-12-11T00:00:01Z","metric_name":"service_cpu_ticks","capture":"periodic","collector":"c","source":"p","clock_id":"m","unit":"ticks","semantics":"cum","server_pid":10,"process_start_ticks":1,"boot_id":"b","clock_ticks_per_second":100,"read_started_ns":1000000000,"read_finished_ns":1000000000,"value":100,"raw_cpu":{"user_ticks":80,"system_ticks":20}}`,
		`{"seq":2,"phase":"formal","utc":"2026-12-11T00:00:02Z","metric_name":"service_cpu_ticks","capture":"periodic","collector":"c","source":"p","clock_id":"m","unit":"ticks","semantics":"cum","server_pid":10,"process_start_ticks":1,"boot_id":"b","clock_ticks_per_second":100,"read_started_ns":1500000000,"read_finished_ns":1500000000,"value":125,"raw_cpu":{"user_ticks":100,"system_ticks":25}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "memory.jsonl"), []byte(memLines), 0o600); err != nil {
		t.Fatal(err)
	}

	changed, prog, pts := tailer.poll()
	if !changed || prog["done"] != 1 || prog["total"] != 1 || len(pts) != 2 {
		t.Fatalf("unexpected tailer poll: changed=%v prog=%+v pts=%+v", changed, prog, pts)
	}
	cases, _ := prog["cases"].([]map[string]any)
	if len(cases) != 1 || cases[0]["response"] != "2" || cases[0]["quality_state"] != "pass" || cases[0]["duration_ms"] != 250.0 {
		t.Fatalf("unexpected tailed case row: %+v", cases)
	}
	if pts[0]["missing_reason"] != "baseline_required" || pts[1]["value"] != 50.0 {
		t.Fatalf("unexpected CPU percent samples: %+v", pts)
	}
	// Verify rolling cap trims oldest points beyond 600 per source.
	many := make([]map[string]any, 650)
	for i := range many {
		many[i] = map[string]any{"source": map[string]any{"metric": "service_rss"}, "seq": i}
	}
	rolled := appendRollingResources(nil, many)
	if len(rolled) != liveResourceWindow || rolled[0]["seq"] != 50 {
		t.Fatalf("expected rolled len=%d starting at seq=50, got len=%d first=%+v", liveResourceWindow, len(rolled), rolled[0])
	}

	// Verify exclusivity merge & tunnel override.
	if mergeExclusivity("", exclusivityExclusive) != exclusivityExclusive ||
		mergeExclusivity(exclusivityExclusive, exclusivityExternal) != exclusivityExternal ||
		mergeExclusivity(exclusivityExclusive, exclusivityUnknown) != exclusivityUnknown {
		t.Fatal("mergeExclusivity mismatch")
	}
	tt := newTunnelTracker(nil, nil, 0)
	endStream := tt.beginPortStream(48899)
	if got := probeExclusivity(tt, os.Getpid(), 48899); got != exclusivityExternal {
		t.Fatalf("expected external while tunnel active, got %q", got)
	}
	endStream()
	if got := probeExclusivity(tt, os.Getpid(), 48899); got != exclusivityExclusive {
		t.Fatalf("expected exclusive with no established connections, got %q", got)
	}

	// Verify serviceStartupError formatting.
	code := 2
	sErr := newServiceStartupError(ServiceRecord{Error: "engine_start_failed", ExitCode: &code, LogTail: []string{"err Bearer sk-secretkey123456"}})
	errMap := formatJobError(sErr)
	details, _ := errMap["details"].(map[string]any)
	if errMap["code"] != "engine_start_failed" || strings.Contains(stringField(details, "log_tail"), "sk-secretkey123456") {
		t.Fatalf("unexpected formatted startup error: %+v", errMap)
	}
	if _, ok := errors.AsType[*serviceStartupError](sErr); !ok {
		t.Fatal("expected errors.AsType match")
	}
}
