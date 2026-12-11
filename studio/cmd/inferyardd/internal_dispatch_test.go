package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/embedded"
	"inferyard/internal/matrix"
	"inferyard/studio/internal/core"
)

func seedDaemonMatrixResumeFixture(t *testing.T, ver string) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	plan := map[string]any{
		"schema_version":   3,
		"run_id":           "daemon-dispatch-e2e",
		"node":             "ci",
		"expected_version": ver,
		"suite":            "zh-svg-pelican",
		"reasoning_mode":   "off",
		"groups": []any{
			map[string]any{
				"id":            "g1",
				"engines":       []any{map[string]any{"name": "E", "path": "/nonexistent/llama-server", "family": "llama-cpp"}},
				"models":        []any{map[string]any{"name": "M", "path": "/nonexistent/m.gguf"}},
				"context_sizes": []any{4096},
				"variants":      []any{map[string]any{"label": "base", "args": []any{}}},
			},
		},
	}
	planRaw, err := json.Marshal(plan)
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}
	planPath := filepath.Join(tmp, "plan.json")
	if err := os.WriteFile(planPath, planRaw, 0o644); err != nil {
		t.Fatalf("write plan: %v", err)
	}
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir out: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "matrix-plan.json"), planRaw, 0o644); err != nil {
		t.Fatalf("write matrix-plan.json: %v", err)
	}
	state := map[string]any{
		"started_at": "2026-01-01T00:00:00+00:00",
		"trials": map[string]any{
			"g1--e0m0--c4096--base": map[string]any{
				"trial_id":                 "g1--e0m0--c4096--base",
				"group":                    "g1",
				"engine":                   "E",
				"model":                    "M",
				"context_size":             4096,
				"variant":                  "base",
				"extra_args":               []any{},
				"suite":                    "zh-svg-pelican",
				"status":                   "smoke_blocked",
				"reason":                   "smoke_below_threshold",
				"passed":                   nil,
				"total":                    nil,
				"decode_tokens_per_second": nil,
				"output_tokens_per_second": nil,
				"speed_metric":             nil,
				"below_speed_floor":        nil,
				"peak_rss_bytes":           nil,
				"run_path":                 nil,
			},
		},
		"smoke": map[string]any{},
	}
	stateRaw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "state.json"), stateRaw, 0o644); err != nil {
		t.Fatalf("write state.json: %v", err)
	}
	return planPath, outDir
}

func TestInferyarddVersionDefaultsToEmbeddedToolVersion(t *testing.T) {
	origVer, origCore, origOverride := version, core.Version, embedded.VersionOverride
	t.Cleanup(func() {
		version = origVer
		core.Version = origCore
		embedded.VersionOverride = origOverride
	})

	version = ""
	core.Version = "dev"
	embedded.VersionOverride = ""
	want := embedded.ToolVersion()
	if want == "" || want == "dev" {
		t.Fatalf("expected embedded.ToolVersion() to return release version, got %q", want)
	}

	var stdout, stderr bytes.Buffer
	if code := runWithIO([]string{"--version"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("--version exit=%d stderr=%q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "inferyardd "+want {
		t.Fatalf("--version = %q, want %q", got, "inferyardd "+want)
	}

	embedded.VersionOverride = "v2.3.4"
	stdout.Reset()
	if code := runWithIO([]string{"--version"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("--version with VersionOverride exit=%d stderr=%q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "inferyardd 2.3.4" {
		t.Fatalf("--version with override = %q, want %q", got, "inferyardd 2.3.4")
	}
}

func TestInferyarddInternalSampleMemoryAndUnknownDispatch(t *testing.T) {
	for _, args := range [][]string{
		{"_internal"},
		{"_internal", "bogus"},
		{"_internal", "sample-memory", "--max-processes", "0"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithIO(args, strings.NewReader(""), &stdout, &stderr); code != 2 {
			t.Fatalf("args=%v exit=%d, want 2 (stderr=%q)", args, code, stderr.String())
		}
		if strings.TrimSpace(stderr.String()) == "" {
			t.Fatalf("args=%v expected stderr diagnostic", args)
		}
	}

	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return
	}
	var stdout, stderr bytes.Buffer
	if code := runWithIO([]string{"_internal", "sample-memory", "--max-processes", "4"}, strings.NewReader(""), &stdout, &stderr); code != 0 {
		t.Fatalf("_internal sample-memory exit=%d stderr=%q", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], `["host",`) || !strings.HasPrefix(lines[len(lines)-1], `["done",`) {
		t.Fatalf("unexpected sample-memory output: %q", stdout.String())
	}
}

func TestInferyarddInternalExtensionGuardDispatch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runWithIO(
		[]string{"_internal", "extension-guard"},
		strings.NewReader("{bad-json\n"),
		&stdout,
		&stderr,
	)
	if code != 2 {
		t.Fatalf("invalid guard JSON exit=%d, want 2 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "parse init") {
		t.Fatalf("expected parse init error, got %q", stderr.String())
	}

	guardPath := filepath.Join(t.TempDir(), "daemon-guardian.jsonl")
	initPayload, err := json.Marshal(map[string]any{
		"path":   guardPath,
		"config": map[string]any{},
		"policy": map[string]any{
			"interval_seconds":  0.05,
			"check_environment": false,
		},
	})
	if err != nil {
		t.Fatalf("marshal guard init: %v", err)
	}
	stdinData := string(initPayload) + "\n" + `{"event":"shutdown"}` + "\n"

	stdout.Reset()
	stderr.Reset()
	code = runWithIO(
		[]string{"_internal", "extension-guard", "--out", guardPath},
		strings.NewReader(stdinData),
		&stdout,
		&stderr,
	)
	if code != 0 {
		t.Fatalf("valid extension-guard exit=%d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"event":"ready"`) {
		t.Fatalf("expected ready event on stdout, got %q", stdout.String())
	}
	raw, err := os.ReadFile(guardPath)
	if err != nil {
		t.Fatalf("read guardian.jsonl: %v", err)
	}
	if strings.TrimSpace(string(raw)) == "" {
		t.Fatal("expected non-empty guardian.jsonl output")
	}
}

func TestInferyarddInternalMatrixRunDispatch(t *testing.T) {
	for _, args := range [][]string{
		{"_internal", "matrix-run"},
		{"_internal", "matrix-run", "--plan", "/tmp/p.json"},
		{"_internal", "matrix-run", "--out", "/tmp/out"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runWithIO(args, strings.NewReader(""), &stdout, &stderr); code != matrix.ExitBlocked {
			t.Fatalf("args=%v exit=%d, want %d (stderr=%q)", args, code, matrix.ExitBlocked, stderr.String())
		}
		var env map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &env); err != nil {
			t.Fatalf("args=%v stdout not JSON: %v (%q)", args, err, stdout.String())
		}
		if env["command"] != "matrix run" || env["status"] != "blocked" {
			t.Fatalf("args=%v unexpected envelope: %+v", args, env)
		}
	}

	origVer, origCore := version, core.Version
	t.Cleanup(func() { version, core.Version = origVer, origCore })
	version = ""
	core.Version = "dev"

	ver := embedded.ToolVersion()
	planPath, outDir := seedDaemonMatrixResumeFixture(t, ver)
	t.Setenv(matrix.StartTokenEnv, "daemon-tok-99")

	var stdout, stderr bytes.Buffer
	code := runWithIO(
		[]string{"_internal", "matrix-run", "--plan", planPath, "--out", outDir},
		strings.NewReader(""),
		&stdout,
		&stderr,
	)
	if code != matrix.ExitPartial {
		t.Fatalf("matrix-run exit=%d, want %d\nstdout=%s\nstderr=%s", code, matrix.ExitPartial, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "[matrix] started token=daemon-tok-99 pid=") {
		t.Fatalf("missing started marker on stderr: %q", stderr.String())
	}
	var env map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &env); err != nil {
		t.Fatalf("decode matrix-run stdout JSON: %v\nraw=%s", err, stdout.String())
	}
	if env["command"] != "matrix run" || env["status"] != "partial" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	summaryRaw, err := os.ReadFile(filepath.Join(outDir, "matrix-summary.json"))
	if err != nil {
		t.Fatalf("read matrix-summary.json: %v", err)
	}
	var summary map[string]any
	if err := json.Unmarshal(summaryRaw, &summary); err != nil {
		t.Fatalf("decode matrix-summary.json: %v", err)
	}
	if summary["inferyard_version"] != ver {
		t.Fatalf("matrix-summary inferyard_version = %v, want %q", summary["inferyard_version"], ver)
	}
}
