package core

import (
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPrepareSweepAvoidsDoubleDeviceCheckAndReusesRecentSnapshot(t *testing.T) {
	const gib = int64(1 << 30)
	hw, _ := json.Marshal(map[string]any{
		"kind":     "device_preflight.v1",
		"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": 32 * gib, "memory_available_bytes": 28 * gib},
		"models":   []any{}, "recommendation": map[string]any{}, "platform_capabilities": map[string]any{},
	})
	ws := t.TempDir()
	modelFile := filepath.Join(ws, "models", "m.gguf")
	engineBin := filepath.Join(ws, "engines", "llama", "llama-server")
	mustWriteFile(t, modelFile, []byte("GGUF"), 0o600)
	mustWriteFile(t, engineBin, []byte("#!/bin/sh\n"), 0o755)
	mustWriteJSON(t, filepath.Join(filepath.Dir(engineBin), managedEngineReceiptName), managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "llama-cpp", Version: "b9999", InstallMode: "archive",
	}, 0o644)

	var deviceCalls atomic.Int32
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		if len(args) >= 2 && args[0] == "assets" && args[1] == "scan" {
			return mockAssetScanExec(
				[]inferyard.ScannedModel{{Path: modelFile, Name: "m.gguf", Format: "gguf", SizeBytes: ptr(4 * gib), Architecture: ptr("llama"), ContextLength: ptr(int64(32768)), Available: true}},
				[]inferyard.ScannedEngine{{Path: engineBin, ModifiedNs: 1, Family: "llama-cpp", Version: "b9999"}},
			), nil
		}
		if len(args) > 0 && args[0] == "device-check" {
			deviceCalls.Add(1)
			return cliJSONExec(0, "device-check", "inspected", "complete", nil, json.RawMessage(hw)), nil
		}
		return inferyard.Execution{ExitCode: 1}, nil
	})
	configureTestService(s, ws, "")
	s.RefreshAssets()
	wait(t, func() bool {
		return !s.Registry().Refreshing && len(s.Registry().Engines) == 1 && len(s.Registry().Models) == 1
	})
	engine := s.Registry().Engines[0].Name
	s.sweepTarget = newFakeSweepTarget()

	for i, threads := range []string{"4", "8"} {
		rec, apiErr := s.StartSweep(context.Background(), SweepStartRequest{
			Base: StandaloneStartRequest{Model: "m.gguf", Engine: engine, ContextSize: 4096},
			Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{threads}}},
		})
		mustAPI(t, apiErr)
		s.waitSweepDone()
		if got := deviceCalls.Load(); got != 1 {
			t.Fatalf("sweep #%d (id=%s): expected 1 total device-check, got %d", i+1, rec.ID, got)
		}
	}
}

func TestAsyncExclusivityNonBlockingAndNoCrossRunContamination(t *testing.T) {
	origProbe := probePortFunc
	defer func() { probePortFunc = origProbe }()

	var probeCalls atomic.Int32
	var extConnected atomic.Bool
	extConnected.Store(true)
	probePortFunc = func(_ context.Context, port int, _ []int) ExternalConnProbe {
		if probeCalls.Add(1) == 1 {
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
	s.settings.WorkspaceRoot = &ws
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	mustWriteJSON(t, filepath.Join(filepath.Dir(cfgPath), "a.json"), map[string]string{"bundle_id": "a"}, 0o600)
	mustWriteFile(t, cfgPath, []byte(fmt.Sprintf("[output]\nroot = %q\n[bundle]\npath = \"a.json\"\n[endpoint]\nurl = \"http://127.0.0.1:49123\"\nserver_pid = 1\nprocess_start_ticks = 1\n", filepath.Join(ws, "results"))), 0o600)

	launchAt := time.Now()
	tasks, apiErr := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfgPath}, AllowSingleBundle: ptr(true)})
	mustAPI(t, apiErr)
	wait(t, func() bool { return execStartedAt.Load() != 0 })
	if delay := time.Unix(0, execStartedAt.Load()).Sub(launchAt); delay >= 80*time.Millisecond {
		t.Fatalf("expected s.exec to start without waiting for 120ms exclusivity probe, took %v", delay)
	}
	wait(t, func() bool { d, _ := s.RunDetail(tasks[0].TaskId); return terminal(d.Task.State) })
	if d1, _ := s.RunDetail(tasks[0].TaskId); d1.Task.Exclusivity != ExclusivityExternal || probeCalls.Load() != 1 {
		t.Fatalf("expected async probe result recorded at finish: excl=%q calls=%d", d1.Task.Exclusivity, probeCalls.Load())
	}

	extConnected.Store(false)
	tasks2, apiErr := s.StartRuns(StartRunsRequest{ConfigPaths: []string{cfgPath}, AllowSingleBundle: ptr(true)})
	mustAPI(t, apiErr)
	wait(t, func() bool { d, _ := s.RunDetail(tasks2[0].TaskId); return terminal(d.Task.State) })
	if d2, _ := s.RunDetail(tasks2[0].TaskId); d2.Task.Exclusivity != ExclusivityExclusive || probeCalls.Load() != 2 {
		t.Fatalf("expected fresh ExclusivityExclusive on second run: excl=%q calls=%d", d2.Task.Exclusivity, probeCalls.Load())
	}
}

func TestPersistedCLIProbeCacheEliminatesColdStartSubprocesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script wrapper requires unix")
	}
	tmp := t.TempDir()
	callLog, fakeCLI := filepath.Join(tmp, "cli-calls.log"), filepath.Join(tmp, "inferyard")
	absSchema, err := filepath.Abs(filepath.Join("..", "..", "..", "cli", "schemas", "serve_plan.schema.json"))
	must(t, err)
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %s\nif [ \"$1\" = \"worker\" ]; then exit 2; fi\nif [ \"$1\" = \"--version\" ]; then echo \"inferyard 9.9.9 source=release\"; exit 0; fi\nif [ \"$1\" = \"--schema\" ] && [ \"$2\" = \"serve_plan\" ]; then cat %s; exit 0; fi\nexit 1\n",
		strconv.Quote(callLog), strconv.Quote(absSchema))
	mustWriteFile(t, fakeCLI, []byte(script), 0o755)
	settingsPath := filepath.Join(tmp, "settings.json")
	mustWriteJSON(t, settingsPath, UserSettings{InferyardPath: &fakeCLI}, 0o600)

	s1 := newTestService(t, Options{SettingsPath: settingsPath, HostStatePath: filepath.Join(tmp, "host.json")})
	if st := s1.Settings(); st.Effective.InferyardStatus != "ok" || !s1.ServeSupported(context.Background()) {
		t.Fatalf("expected s1 CLI ok and ServeSupported=true, got %+v", st.Effective)
	}
	_ = s1.Shutdown(context.Background())

	rawBefore, _ := os.ReadFile(callLog)
	linesBefore := len(strings.Split(strings.TrimSpace(string(rawBefore)), "\n"))

	s2 := newTestService(t, Options{SettingsPath: settingsPath, HostStatePath: filepath.Join(tmp, "host2.json")})
	if st := s2.Settings(); st.Effective.InferyardStatus != "ok" || str(st.Effective.InferyardVersion) != "9.9.9" || !s2.ServeSupported(context.Background()) {
		t.Fatalf("expected cached CLI probe ok 9.9.9 and ServeSupported=true, got %+v", st.Effective)
	}
	_ = s2.Shutdown(context.Background())

	rawAfter, _ := os.ReadFile(callLog)
	afterText := strings.TrimSpace(string(rawAfter))
	for i, line := range strings.Split(afterText, "\n") {
		if i >= linesBefore && (strings.HasPrefix(line, "--version") || strings.HasPrefix(line, "--schema")) {
			t.Fatalf("unexpected subprocess probe %q on warm persisted cache restart (log=%q)", line, afterText)
		}
	}
}
