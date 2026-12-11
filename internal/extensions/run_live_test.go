package extensions

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
)

func liveTestGuardPolicy() map[string]any {
	return map[string]any{
		"interval_seconds":         0.05,
		"max_external_cpu_percent": int64(20),
		"check_environment":        true,
	}
}

func makeLiveRunOptions(t *testing.T, cfg map[string]any, pol map[string]any, guardMode string) RunOptions {
	t.Helper()
	lockDir := t.TempDir()
	env := mockLinuxEnv()
	return RunOptions{
		LockPath:            filepath.Join(lockDir, "host.lock"),
		StatePath:           filepath.Join(lockDir, "host.state.json"),
		GuardCommandFactory: testGuardCommandFactory(guardMode),
		GuardPolicy:         pol,
		PreflightFn:         mockPreflightFn(cfg, env),
		EnvironmentFn:       func(context.Context) (map[string]any, error) { return deepCopyMap(env), nil },
		ExternalCPUFn:       func() (float64, bool, error) { return 1.0, true, nil },
		ProcessStartTicksFn: func(pid int) (int64, error) { return int64(10000 + pid), nil },
		BootIDFn:            func() (string, error) { return "boot-live-test", nil },
		DisableSensors:      true,
	}
}

func TestRunExtensionClosedConcurrencyLive(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("live extension runner not supported on Windows")
	}
	const secretEnv = "INFERYARD_EXT_TEST_SECRET_CLOSED"
	const secretVal = "ext-closed-secret-123"
	t.Setenv(secretEnv, secretVal)

	fx := writeTestConfigAndBundle(t, "http://127.0.0.1:1", 2, secretEnv)
	bCases, _ := strictMapSlice(fx.Bundle["cases"])
	c0, c1 := bCases[0], bCases[1]
	answers := map[string]string{
		asString(c0["prompt"]): asString(c0["reference_answer"]),
		asString(c1["prompt"]): asString(c1["reference_answer"]),
	}
	srv := newFakePrismServer(t, 2, fx.ModelPath, fx.Template, asMap(fx.Config["generation"]), answers, nil, true, 15*time.Millisecond, secretVal)
	fx = writeTestConfigAndBundle(t, srv.URL(), 2, secretEnv)
	srv.modelPath = fx.ModelPath

	spec := map[string]any{
		"schema_version":          int64(evidence.SchemaVersion),
		"definition":              "closed_concurrency.v1",
		"case_ids":                []string{asString(c0["case_id"]), asString(c1["case_id"])},
		"concurrency":             int64(2),
		"server_slots":            int64(2),
		"timeout_seconds":         10.0,
		"drain_timeout_seconds":   2.0,
		"max_wall_seconds":        30.0,
		"latency_limit_ms":        5000.0,
		"require_quality":         false,
		"max_dispatch_delay_ns":   int64(2_000_000_000),
		"max_client_cpu_fraction": 1.0,
	}
	specPath := filepath.Join(t.TempDir(), "spec.json")
	raw, _ := canonicaljson.MarshalCompact(spec)
	mustWriteFile(t, specPath, raw)

	planDir := filepath.Join(t.TempDir(), "plan")
	fRes := FreezeExtension(context.Background(), FreezeOptions{SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: planDir})
	if fRes.ExitCode != 0 {
		t.Fatalf("FreezeExtension failed: %+v", fRes)
	}

	opts := makeLiveRunOptions(t, fx.Config, liveTestGuardPolicy(), "mock_ok")
	opts.PlanPath = filepath.Join(planDir, "plan.json")
	opts.ConfigPath = fx.ConfigPath
	opts.OutDir = filepath.Join(t.TempDir(), "out")
	res := RunExtension(context.Background(), opts)
	if res.ExitCode != 0 || res.Status != "executed" || res.EvidenceDir == nil {
		t.Fatalf("RunExtension(closed) failed: %+v", res)
	}
	assertNoSecretInDir(t, *res.EvidenceDir, secretVal)
	verified, err := reporting.VerifyExtensionPacket(context.Background(), *res.EvidenceDir, nil)
	if err != nil {
		t.Fatalf("VerifyExtensionPacket(closed) failed: %v", err)
	}
	if verified["hardware_qualified"] != true || verified["complete"] != true {
		t.Fatalf("expected qualified closed summary, got %+v", verified)
	}
	if pyCode, pyPayload := runPyExtCLI(t, "verify", "--path", *res.EvidenceDir); pyCode != 0 {
		t.Fatalf("Python verify rejected Go closed packet: code=%d payload=%+v", pyCode, pyPayload)
	}
}

func TestRunExtensionNativeToolsLive(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("live extension runner not supported on Windows")
	}
	const secretEnv = "INFERYARD_EXT_TEST_SECRET_TOOLS"
	const secretVal = "ext-tools-secret-456"
	t.Setenv(secretEnv, secretVal)

	fx := writeTestConfigAndBundle(t, "http://127.0.0.1:1", 1, secretEnv)
	toolScenarios := map[string]fakeToolScenario{
		"add 2+3":      {ToolName: "add", ArgsJSON: `{"a":2,"b":3}`, FinalAnswer: "5"},
		"lookup alpha": {ToolName: "lookup", ArgsJSON: `{"key":"alpha"}`, FinalAnswer: "北京"},
	}
	srv := newFakePrismServer(t, 1, fx.ModelPath, fx.Template, asMap(fx.Config["generation"]), nil, toolScenarios, true, 0, secretVal)
	fx = writeTestConfigAndBundle(t, srv.URL(), 1, secretEnv)
	srv.modelPath = fx.ModelPath

	spec := map[string]any{
		"schema_version":  int64(evidence.SchemaVersion),
		"definition":      "native_tools.v1",
		"timeout_seconds": 10.0,
		"max_calls":       int64(4),
		"max_rounds":      int64(4),
		"track":           "capability_diagnostic",
		"cases": []map[string]any{
			{
				"case_id": "t-add", "prompt": "add 2+3", "expected_tool": "add",
				"expected_arguments": map[string]any{"a": int64(2), "b": int64(3)}, "expected_final": "5",
			},
			{
				"case_id": "t-look", "prompt": "lookup alpha", "expected_tool": "lookup",
				"expected_arguments": map[string]any{"key": "alpha"}, "expected_final": "北京",
			},
		},
	}
	specPath := filepath.Join(t.TempDir(), "spec.json")
	raw, _ := canonicaljson.MarshalCompact(spec)
	mustWriteFile(t, specPath, raw)

	planDir := filepath.Join(t.TempDir(), "plan")
	fRes := FreezeExtension(context.Background(), FreezeOptions{SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: planDir})
	if fRes.ExitCode != 0 {
		t.Fatalf("FreezeExtension failed: %+v", fRes)
	}

	opts := makeLiveRunOptions(t, fx.Config, liveTestGuardPolicy(), "mock_ok")
	opts.PlanPath = filepath.Join(planDir, "plan.json")
	opts.ConfigPath = fx.ConfigPath
	opts.OutDir = filepath.Join(t.TempDir(), "out")
	res := RunExtension(context.Background(), opts)
	if res.ExitCode != 0 || res.Status != "executed" || res.EvidenceDir == nil {
		t.Fatalf("RunExtension(native_tools) failed: %+v", res)
	}
	assertNoSecretInDir(t, *res.EvidenceDir, secretVal)
	verified, err := reporting.VerifyExtensionPacket(context.Background(), *res.EvidenceDir, nil)
	if err != nil {
		t.Fatalf("VerifyExtensionPacket(native_tools) failed: %v", err)
	}
	rates := asMap(verified["rates"])
	if verified["hardware_qualified"] != true || rates["all_pass"] != 1.0 {
		t.Fatalf("expected all_pass=1.0 qualified tools summary, got %+v", verified)
	}
	if pyCode, pyPayload := runPyExtCLI(t, "verify", "--path", *res.EvidenceDir); pyCode != 0 {
		t.Fatalf("Python verify rejected Go native_tools packet: code=%d payload=%+v", pyCode, pyPayload)
	}
}

func TestRunExtensionContextCancellation(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("live extension runner not supported on Windows")
	}
	const secretEnv = "INFERYARD_EXT_TEST_SECRET_CANCEL"
	const secretVal = "ext-cancel-secret"
	t.Setenv(secretEnv, secretVal)

	fx := writeTestConfigAndBundle(t, "http://127.0.0.1:1", 1, secretEnv)
	bCases, _ := strictMapSlice(fx.Bundle["cases"])
	c0 := bCases[0]
	srv := newFakePrismServer(t, 1, fx.ModelPath, fx.Template, asMap(fx.Config["generation"]), nil, nil, true, 5*time.Second, secretVal)
	fx = writeTestConfigAndBundle(t, srv.URL(), 1, secretEnv)
	srv.modelPath = fx.ModelPath

	spec := map[string]any{
		"schema_version": int64(3), "definition": "closed_concurrency.v1",
		"case_ids": []string{asString(c0["case_id"])}, "concurrency": int64(1), "server_slots": int64(1),
		"timeout_seconds": 10.0, "drain_timeout_seconds": 1.0, "max_wall_seconds": 30.0,
		"latency_limit_ms": 5000.0, "require_quality": false,
		"max_dispatch_delay_ns": int64(1_000_000_000), "max_client_cpu_fraction": 1.0,
	}
	specPath := filepath.Join(t.TempDir(), "spec.json")
	raw, _ := canonicaljson.MarshalCompact(spec)
	mustWriteFile(t, specPath, raw)

	planDir := filepath.Join(t.TempDir(), "plan")
	if r := FreezeExtension(context.Background(), FreezeOptions{SpecPath: specPath, ConfigPath: fx.ConfigPath, OutDir: planDir}); r.ExitCode != 0 {
		t.Fatalf("freeze failed: %+v", r)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(250 * time.Millisecond)
		cancel()
	}()
	opts := makeLiveRunOptions(t, fx.Config, liveTestGuardPolicy(), "mock_ok")
	opts.PlanPath = filepath.Join(planDir, "plan.json")
	opts.ConfigPath = fx.ConfigPath
	outDir := filepath.Join(t.TempDir(), "out")
	opts.OutDir = outDir

	res := RunExtension(runCtx, opts)
	if res.ExitCode != 130 || res.Status != "interrupted" || len(res.Limitations) != 1 || res.Limitations[0] != "cancelled" {
		t.Fatalf("expected exit 130 interrupted/cancelled, got %+v", res)
	}
	// Verify stop.json was written and sealed.
	matches, _ := filepath.Glob(filepath.Join(outDir, "*", "stop.json"))
	if len(matches) != 1 {
		t.Fatalf("expected 1 sealed stop.json after cancellation, got %v", matches)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(matches[0]), "manifest.json")); err != nil {
		t.Fatalf("expected manifest.json alongside stop.json: %v", err)
	}
	// Symlink output directory rejected on RunExtension.
	linkOut := filepath.Join(t.TempDir(), "link-out")
	if err := os.Symlink(filepath.Join(t.TempDir(), "real"), linkOut); err != nil {
		t.Fatal(err)
	}
	optsLink := makeLiveRunOptions(t, fx.Config, liveTestGuardPolicy(), "mock_ok")
	optsLink.PlanPath = filepath.Join(planDir, "plan.json")
	optsLink.ConfigPath = fx.ConfigPath
	optsLink.OutDir = linkOut
	if resLink := RunExtension(context.Background(), optsLink); resLink.ExitCode != 4 || resLink.Status != "error" {
		t.Fatalf("expected symlink rejection on RunExtension, got %+v", resLink)
	}
}
