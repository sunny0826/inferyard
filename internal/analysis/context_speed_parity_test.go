package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/schemas"
)

func TestBatchHistoryImmutableConfigAndDiagnostics(t *testing.T) {
	cfg := map[string]any{
		"endpoint": map[string]any{"url": "http://127.0.0.1:8080", "server_pid": 42},
		"engine":   map[string]any{"adapter": "prism_llama_server_v1", "startup_args": []any{"-m", "m.gguf", "--host", "127.0.0.1", "--port=8080", "-p", "9090", "--host=0.0.0.0", "-p=1234", "-c", "65536"}},
		"bundle":   map[string]any{"path": "/tmp/bundle.json", "version": "2026.10.1"},
	}
	imm := ImmutableConfig(cfg)
	if _, ok := imm["endpoint"]; ok || asMap(imm["bundle"])["path"] != nil || !deepEqualJSON(asMap(imm["engine"])["startup_args"], []string{"-m", "m.gguf", "-c", "65536"}) {
		t.Fatalf("unexpected ImmutableConfig: %#v", imm)
	}
	if cfg["endpoint"] == nil || asMap(cfg["bundle"])["path"] != "/tmp/bundle.json" {
		t.Fatalf("ImmutableConfig mutated caller input")
	}

	diagDir := buildParityBatches(t)["diag"]
	frozen, err := config.ReadFrozenPlan(filepath.Join(diagDir, "frozen-plan", "plan.json"))
	if err != nil {
		t.Fatalf("ReadFrozenPlan: %v", err)
	}
	if _, err := BatchHistory(context.Background(), diagDir, frozen, BatchHistoryOptions{FullVerification: true}); err == nil {
		t.Fatalf("expected BatchHistory fail-fast error on diag batch")
	}
	res, err := HistoryDiagnostics(context.Background(), diagDir, frozen)
	if err != nil || len(res.Runs) != 1 || len(res.Diagnostics) != 5 {
		t.Fatalf("HistoryDiagnostics = (%d runs, %d diags, %v), want (1, 5, nil)", len(res.Runs), len(res.Diagnostics), err)
	}
	if asString(res.Runs[0].Trial.Run["run_id"]) != "speed-run-0" || !res.Runs[0].ServiceBindingSealed {
		t.Fatalf("unexpected primary run in HistoryDiagnostics: %+v", res.Runs[0])
	}
	assertCanonicalValid(t, "history_diagnostics", res.Diagnostics)
}

func TestBatchHistoryVerify(t *testing.T) {
	dirs := buildParityBatches(t)
	cases := []struct {
		name         string
		wantComplete bool
		wantExecComp string
	}{
		{"complete", true, "complete"},
		{"partial", true, "incomplete"},
		{"unsealed", false, "incomplete"},
		{"non_speed", true, "incomplete"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			details, complete, err := VerifyBatch(context.Background(), dirs[tc.name])
			if err != nil {
				t.Fatalf("VerifyBatch(%s): %v", tc.name, err)
			}
			if complete != tc.wantComplete || asString(details["execution_completeness"]) != tc.wantExecComp {
				t.Fatalf("VerifyBatch(%s) = (complete=%v, exec=%v), want (%v, %q)", tc.name, complete, details["execution_completeness"], tc.wantComplete, tc.wantExecComp)
			}
			assertCanonicalValid(t, "verify-batch/"+tc.name, details)
		})
	}
	for _, bad := range []string{"corrupt", "unsupported"} {
		if _, _, err := VerifyBatch(context.Background(), dirs[bad]); err == nil {
			t.Fatalf("expected VerifyBatch(%s) error", bad)
		}
	}
}

func TestContextSpeedContracts(t *testing.T) {
	dirs := buildParityBatches(t)
	sch, err := schemas.Compile("context_speed_result")
	if err != nil {
		t.Fatalf("compile context_speed_result schema: %v", err)
	}

	for _, tc := range []struct {
		name     string
		wantCode int
	}{{"complete", 0}, {"partial", 3}, {"unsealed", 3}, {"gaps", 0}, {"non_speed", 2}, {"unsupported", 2}, {"corrupt", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			execRes, err := ExecuteContextSpeed(context.Background(), dirs[tc.name])
			if err != nil || execRes.ExitCode != tc.wantCode {
				t.Fatalf("ExecuteContextSpeed(%s) = (code=%d, err=%v), want %d", tc.name, execRes.ExitCode, err, tc.wantCode)
			}
			assertCanonicalValid(t, "speed-results/"+tc.name, execRes.CommandPayload())
			if tc.name == "complete" {
				if asString(asMap(execRes.Details["measurement"])["status"]) != "complete" || execRes.Details["summary"] == nil {
					t.Fatalf("complete batch missing summary/complete status")
				}
				rawDetails, err := canonicaljson.MarshalCompact(execRes.Details)
				if err != nil {
					t.Fatal(err)
				}
				var generic any
				if err := json.Unmarshal(rawDetails, &generic); err != nil {
					t.Fatal(err)
				}
				if err := sch.Validate(generic); err != nil {
					t.Fatalf("context_speed_result schema validation failed: %v", err)
				}
			}
			if tc.name == "gaps" && execRes.Details["summary"] != nil {
				t.Fatalf("gaps batch should have nil summary")
			}
		})
	}
	inputs, err := ReadContextSpeedInputs(context.Background(), dirs["complete"])
	if err != nil {
		t.Fatalf("ReadContextSpeedInputs: %v", err)
	}
	proj, err := ProjectContextSpeed(context.Background(), inputs)
	if err != nil {
		t.Fatalf("ProjectContextSpeed: %v", err)
	}
	direct, err := ReadContextSpeed(context.Background(), dirs["complete"])
	if err != nil {
		t.Fatalf("ReadContextSpeed: %v", err)
	}
	projRaw, _ := canonicaljson.Marshal(proj, canonicaljson.Options{TrailingNewline: true})
	assertCanonicalEqual(t, "ReadContextSpeed==ProjectContextSpeed", direct, projRaw)

	var notSpeed *NotSpeedError
	if _, err := ReadContextSpeedInputs(context.Background(), dirs["non_speed"]); !errors.As(err, &notSpeed) {
		t.Fatalf("expected NotSpeedError, got %v", err)
	}
}

func TestBatchHistoryAndContextSpeedCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dummy := t.TempDir()
	checks := []struct {
		name string
		fn   func() error
	}{
		{"VerifyBatch", func() error { _, _, err := VerifyBatch(ctx, dummy); return err }},
		{"BatchHistory", func() error { _, err := BatchHistory(ctx, dummy, &config.FrozenPlan{Plan: map[string]any{}}, BatchHistoryOptions{}); return err }},
		{"HistoryDiagnostics", func() error { _, err := HistoryDiagnostics(ctx, dummy, &config.FrozenPlan{Plan: map[string]any{}}); return err }},
		{"ReadContextSpeedInputs", func() error { _, err := ReadContextSpeedInputs(ctx, dummy); return err }},
		{"ProjectContextSpeed", func() error { _, err := ProjectContextSpeed(ctx, &ContextSpeedInputs{Plan: map[string]any{}}); return err }},
		{"ReadContextSpeed", func() error { _, err := ReadContextSpeed(ctx, dummy); return err }},
		{"ExecuteContextSpeed", func() error { _, err := ExecuteContextSpeed(ctx, dummy); return err }},
	}
	for _, c := range checks {
		if err := c.fn(); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s cancelled err = %v, want context.Canceled", c.name, err)
		}
	}
}
