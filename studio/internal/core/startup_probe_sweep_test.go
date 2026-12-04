package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/inferyard"
)

func TestPrepareSweepAvoidsDoubleDeviceCheckAndReusesRecentSnapshot(t *testing.T) {
	gib := int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{
		"kind": "device_preflight.v1",
		"hardware": map[string]any{
			"apple_silicon":          true,
			"memory_total_bytes":     32 * gib,
			"memory_available_bytes": 28 * gib,
		},
		"models":                []any{},
		"recommendation":        map[string]any{},
		"platform_capabilities": map[string]any{},
	})

	ws := t.TempDir()
	modelsDir := filepath.Join(ws, "models")
	engineBin := filepath.Join(ws, "engines", "llama", "llama-server")
	mustMkdir(t, modelsDir)
	mustWriteFile(t, filepath.Join(modelsDir, "m.gguf"), []byte("GGUF"), 0o600)
	mustWriteFile(t, engineBin, []byte("#!/bin/sh\n"), 0o755)
	receipt, _ := json.Marshal(managedEngineReceipt{Definition: managedEngineDefinition, Family: "llama-cpp", Version: "b9999", InstallMode: "archive"})
	mustWriteFile(t, filepath.Join(filepath.Dir(engineBin), managedEngineReceiptName), receipt, 0o644)

	var deviceCalls atomic.Int32
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		if len(args) >= 2 && args[0] == "assets" && args[1] == "scan" {
			sz := 4 * gib
			arch := "llama"
			ctxLen := int64(32768)
			payload, _ := json.Marshal(map[string]any{
				"command": "assets scan", "status": "scanned", "completeness": "complete", "limitations": []string{},
				"details": inferyard.AssetScan{
					Definition: inferyard.AssetScanDefinition,
					Models:     []inferyard.ScannedModel{{Path: filepath.Join(modelsDir, "m.gguf"), Name: "m.gguf", Format: "gguf", SizeBytes: &sz, Architecture: &arch, ContextLength: &ctxLen, Available: true}},
					Engines:    []inferyard.ScannedEngine{{Path: engineBin, ModifiedNs: 1, Family: "llama-cpp", Version: "b9999"}},
				},
			})
			return inferyard.Execution{Stdout: payload}, nil
		}
		if len(args) > 0 && args[0] == "device-check" {
			deviceCalls.Add(1)
			envelope, _ := json.Marshal(map[string]any{
				"command": "device-check", "status": "inspected", "completeness": "complete", "limitations": []string{}, "details": json.RawMessage(hw),
			})
			return inferyard.Execution{Stdout: envelope}, nil
		}
		return inferyard.Execution{ExitCode: 1}, nil
	})
	s.mu.Lock()
	s.settings.WorkspaceRoot = &ws
	s.mu.Unlock()
	s.RefreshAssets()
	wait(t, func() bool { return !s.Registry().Refreshing && len(s.Registry().Engines) == 1 && len(s.Registry().Models) == 1 })
	engine := s.Registry().Engines[0].Name
	s.sweepTarget = newFakeSweepTarget()

	rec1, apiErr := s.StartSweep(context.Background(), SweepStartRequest{
		Base: StandaloneStartRequest{Model: "m.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}},
	})
	if apiErr != nil {
		t.Fatalf("first StartSweep failed: %+v", apiErr)
	}
	s.waitSweepDone()
	if got := deviceCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 device-check when no services were stopped, got %d (id=%s)", got, rec1.ID)
	}

	rec2, apiErr := s.StartSweep(context.Background(), SweepStartRequest{
		Base: StandaloneStartRequest{Model: "m.gguf", Engine: engine, ContextSize: 4096},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"8"}}},
	})
	if apiErr != nil {
		t.Fatalf("second StartSweep failed: %+v", apiErr)
	}
	s.waitSweepDone()
	if got := deviceCalls.Load(); got != 1 {
		t.Fatalf("expected 0 additional device-check calls when recent snapshot is fresh, total=%d (id=%s)", got, rec2.ID)
	}
}

func TestAsyncExclusivityNonBlockingAndNoCrossRunContamination(t *testing.T) {
	origProbe := probePortFunc
	defer func() { probePortFunc = origProbe }()

	var probeCalls atomic.Int32
	var extConnected atomic.Bool
	extConnected.Store(true)
	probePortFunc = func(_ context.Context, port int, _ []int) ExternalConnProbe {
		n := probeCalls.Add(1)
		if n == 1 {
			time.Sleep(120 * time.Millisecond)
		}
		if extConnected.Load() {
			return ExternalConnProbe{Status: ExclusivityExternal, Clients: []string{"ext (PID 9999)"}, Count: 1, Port: port}
		}
		return ExternalConnProbe{Status: ExclusivityExclusive, Port: port}
	}

	var execStartedAt atomic.Int64
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		execStartedAt.CompareAndSwap(0, time.Now().UnixNano())
		return result(0), nil
	})
	ws := t.TempDir()
	root := filepath.Join(ws, "results")
	s.settings.WorkspaceRoot = &ws

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	bundleRaw, _ := json.Marshal(map[string]string{"bundle_id": "a"})
	mustWriteFile(t, filepath.Join(filepath.Dir(cfgPath), "a.json"), bundleRaw, 0o600)
	mustWriteFile(t, cfgPath, []byte(fmt.Sprintf("[output]\nroot = %q\n[bundle]\npath = \"a.json\"\n[endpoint]\nurl = \"http://127.0.0.1:49123\"\nserver_pid = 1\nprocess_start_ticks = 1\n", root)), 0o600)

	launchAt := time.Now()
	tasks, apiErr := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfgPath}, AllowSingleBundle: ptr(true)})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	wait(t, func() bool { return execStartedAt.Load() != 0 })
	if delay := time.Unix(0, execStartedAt.Load()).Sub(launchAt); delay >= 80*time.Millisecond {
		t.Fatalf("expected s.exec to start without waiting for 120ms exclusivity probe, took %v", delay)
	}
	wait(t, func() bool {
		d, _ := s.RunDetail(tasks[0].TaskId)
		return terminal(d.Task.State)
	})
	d1, _ := s.RunDetail(tasks[0].TaskId)
	if d1.Task.Exclusivity != ExclusivityExternal || probeCalls.Load() != 1 {
		t.Fatalf("expected async probe result recorded at finish: excl=%q calls=%d", d1.Task.Exclusivity, probeCalls.Load())
	}

	// External client disconnects before the next run starts: new run must NOT inherit stale External.
	extConnected.Store(false)
	tasks2, apiErr := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfgPath}, AllowSingleBundle: ptr(true)})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	wait(t, func() bool {
		d, _ := s.RunDetail(tasks2[0].TaskId)
		return terminal(d.Task.State)
	})
	d2, _ := s.RunDetail(tasks2[0].TaskId)
	if d2.Task.Exclusivity != ExclusivityExclusive || probeCalls.Load() != 2 {
		t.Fatalf("expected fresh ExclusivityExclusive on second run without cross-run contamination: excl=%q calls=%d", d2.Task.Exclusivity, probeCalls.Load())
	}
}

func TestPersistedCLIProbeCacheEliminatesColdStartSubprocesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script wrapper requires unix")
	}
	tmp := t.TempDir()
	callLog := filepath.Join(tmp, "cli-calls.log")
	fakeCLI := filepath.Join(tmp, "inferyard")
	schemaPath := filepath.Join("..", "..", "..", "cli", "schemas", "serve_plan.schema.json")
	absSchema, err := filepath.Abs(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %s
if [ "$1" = "worker" ]; then
  exit 2
fi
if [ "$1" = "--version" ]; then
  echo "inferyard 9.9.9 source=release"
  exit 0
fi
if [ "$1" = "--schema" ] && [ "$2" = "serve_plan" ]; then
  cat %s
  exit 0
fi
exit 1
`, strconv.Quote(callLog), strconv.Quote(absSchema))
	mustWriteFile(t, fakeCLI, []byte(script), 0o755)

	settingsPath := filepath.Join(tmp, "settings.json")
	settingsRaw, _ := json.Marshal(UserSettings{InferyardPath: &fakeCLI})
	mustWriteFile(t, settingsPath, settingsRaw, 0o600)

	s1, err := New(context.Background(), Options{SettingsPath: settingsPath, HostStatePath: filepath.Join(tmp, "host.json")})
	if err != nil {
		t.Fatal(err)
	}
	if st := s1.Settings(); st.Effective.InferyardStatus != "ok" {
		t.Fatalf("expected s1 CLI status ok, got %+v", st.Effective)
	}
	if !s1.ServeSupported(context.Background()) {
		t.Fatal("expected s1 ServeSupported=true")
	}
	_ = s1.Shutdown(context.Background())

	rawCallsBefore, _ := os.ReadFile(callLog)
	linesBefore := len(strings.Split(strings.TrimSpace(string(rawCallsBefore)), "\n"))

	s2, err := New(context.Background(), Options{SettingsPath: settingsPath, HostStatePath: filepath.Join(tmp, "host2.json")})
	if err != nil {
		t.Fatal(err)
	}
	if st := s2.Settings(); st.Effective.InferyardStatus != "ok" || str(st.Effective.InferyardVersion) != "9.9.9" {
		t.Fatalf("expected cached CLI probe ok 9.9.9, got %+v", st.Effective)
	}
	if !s2.ServeSupported(context.Background()) {
		t.Fatal("expected cached ServeSupported=true")
	}
	_ = s2.Shutdown(context.Background())

	rawCallsAfter, _ := os.ReadFile(callLog)
	afterText := strings.TrimSpace(string(rawCallsAfter))
	var versionOrSchemaAfter int
	for i, line := range strings.Split(afterText, "\n") {
		if i >= linesBefore && (strings.HasPrefix(line, "--version") || strings.HasPrefix(line, "--schema")) {
			versionOrSchemaAfter++
		}
	}
	if versionOrSchemaAfter != 0 {
		t.Fatalf("expected 0 --version/--schema calls on warm persisted cache restart, got %d (log=%q)", versionOrSchemaAfter, afterText)
	}
}
