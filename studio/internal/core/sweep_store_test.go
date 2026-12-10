package core

import (
	"context"
	"encoding/json"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const sweepDeviceOK = `{"command":"device-check","status":"inspected","completeness":"complete","limitations":[],"details":{"kind":"device_preflight.v1","hardware":{"apple_silicon":true,"memory_total_bytes":1024},"models":[],"recommendation":{},"platform_capabilities":{}}}`

type sweepStoreEnv struct {
	s          *Service
	ws, engine string
	deviceRuns *atomic.Int32
}

func mockDeviceCheckExecution(deviceOut string, deviceCode int) *platforms.DeviceCheckExecution {
	execRes := &platforms.DeviceCheckExecution{ExitCode: deviceCode}
	var env struct {
		Status       string         `json:"status"`
		Completeness string         `json:"completeness"`
		Limitations  []string       `json:"limitations"`
		Details      map[string]any `json:"details"`
	}
	dec := json.NewDecoder(strings.NewReader(deviceOut))
	dec.UseNumber()
	if dec.Decode(&env) == nil {
		execRes.Status, execRes.Completeness, execRes.Limitations, execRes.Details = env.Status, env.Completeness, env.Limitations, env.Details
	}
	return execRes
}

func newSweepStoreEnv(t *testing.T, deviceOut string, deviceCode int, deviceDelay time.Duration) sweepStoreEnv {
	t.Helper()
	ws := t.TempDir()
	engineBin := filepath.Join(ws, "engines", "llama", "llama-server")
	mustWriteFile(t, engineBin, []byte("#!/bin/sh\n"), 0o755)
	mustWriteJSON(t, filepath.Join(filepath.Dir(engineBin), managedEngineReceiptName), managedEngineReceipt{
		Definition: managedEngineDefinition, Family: "llama-cpp", Version: "b9999", InstallMode: "archive",
	}, 0o644)
	runs := &atomic.Int32{}
	restoreDevice := SetTestInspectDevice(func(ctx context.Context, _ platforms.InspectDeviceOptions) (*platforms.DeviceCheckExecution, error) {
		runs.Add(1)
		if deviceDelay > 0 {
			timer := time.NewTimer(deviceDelay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return mockDeviceCheckExecution(deviceOut, deviceCode), nil
	})
	t.Cleanup(restoreDevice)
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		if len(args) >= 2 && args[0] == "assets" && args[1] == "scan" {
			return mockAssetScanExec(nil, []inferyard.ScannedEngine{{Path: engineBin, ModifiedNs: 1, Family: "llama-cpp", Version: "b9999"}}), nil
		}
		return inferyard.Execution{ExitCode: 1}, nil
	})
	configureTestService(s, ws, "")
	return sweepStoreEnv{s: s, ws: ws, deviceRuns: runs}
}

func (e *sweepStoreEnv) loadEngine(t *testing.T) {
	t.Helper()
	e.s.RefreshAssets()
	wait(t, func() bool { return len(e.s.Registry().Engines) == 1 && !e.s.Registry().Refreshing })
	e.engine = e.s.Registry().Engines[0].Name
}

func sweepFixture(id, created string) SweepRecord {
	return SweepRecord{
		ID: id, State: SweepStateCompleted, CreatedAt: created, Family: "llama-cpp", Bundle: SweepBundle,
		Base:     StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 8192},
		Hardware: SweepHardware{Hardware: json.RawMessage(`{"apple_silicon":true}`), CapturedAt: created, OS: "darwin", Arch: "arm64"},
		Items:    []SweepItem{{SweepPlanItem: SweepPlanItem{Index: 0, Status: SweepItemPending, Request: StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 8192}}}},
	}
}

func appleHWJSON(totalGiB, availGiB int64) json.RawMessage {
	const gib = int64(1 << 30)
	raw, _ := json.Marshal(map[string]any{"hardware": map[string]any{"apple_silicon": true, "memory_total_bytes": totalGiB * gib, "memory_available_bytes": availGiB * gib}})
	return raw
}

func addTestRunningService(t *testing.T, s *Service, id string, entry *engineEntry) {
	t.Helper()
	if entry == nil {
		entry = &engineEntry{state: EngineState{ServiceID: id, State: "running"}, done: make(chan struct{})}
	}
	s.mu.Lock()
	if s.services == nil {
		s.services = map[string]*engineEntry{}
	}
	s.services[id] = entry
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.services, id)
		s.mu.Unlock()
	})
}

func TestSweepRecordRoundTripAndList(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	s := env.s
	older := sweepFixture("a1", "2026-11-30T01:00:00.1Z")
	older.Base.GPULayers = ptr(24)
	older.Hardware.EngineVersion = "b1"
	older.Items = []SweepItem{{
		SweepPlanItem: SweepPlanItem{Index: 0, Status: SweepItemDone, Values: map[RunParamField]string{RunParamKVCacheType: "f16"}, Request: older.Base},
		Round:         2, RunID: "run-1", Command: []string{"/bin/llama-server", "-c", "8192"},
		Metrics: &ReportCompareMetrics{Passed: ptr(int64(97)), DecodeTokensPerSecond: ptr(48.2)}, Exclusivity: "exclusive",
	}}
	newer := sweepFixture("b2", "2026-11-30T01:00:00.11Z")
	mustAPI(t, s.saveSweep(&older))
	mustAPI(t, s.saveSweep(&newer))

	got, apiErr := s.LoadSweep("a1")
	mustAPI(t, apiErr)
	item := got.Items[0]
	if got.SchemaVersion != sweepSchemaVersion || got.UpdatedAt == "" || *got.Base.GPULayers != 24 || got.Hardware.EngineVersion != "b1" ||
		*item.Metrics.Passed != 97 || item.Metrics.Rate != nil || item.Values[RunParamKVCacheType] != "f16" || item.RunID != "run-1" || item.Round != 2 {
		t.Fatalf("round trip lost data: %+v", got)
	}
	root := filepath.Join(env.ws, "sweeps")
	mustWriteFile(t, filepath.Join(root, "broken", "sweep.json"), []byte("{"), 0o644)
	mustWriteFile(t, filepath.Join(root, "bare", "sweep.json"), []byte(`{"schema_version":1,"id":"bare"}`), 0o644)
	if list, _, err := s.ListSweepsStatus(); err != nil || len(list) != 2 || list[0].ID != "b2" || list[1].ID != "a1" {
		t.Fatalf("list %+v err %v", list, err)
	}
	for _, id := range []string{"broken", "bare"} {
		if _, err := s.LoadSweep(id); err == nil || err.Code != "sweep_corrupt" {
			t.Errorf("%s: %v", id, err)
		}
	}
	for _, id := range []string{"", ".", "..", "../x", "a/b", "A1"} {
		if _, err := s.LoadSweep(id); err == nil || err.Code != "invalid_input" {
			t.Errorf("id %q: %v", id, err)
		}
		bad := sweepFixture(id, "2026-11-30T01:00:00Z")
		if err := s.saveSweep(&bad); err == nil {
			t.Errorf("saved id %q", id)
		}
	}
	if _, err := s.LoadSweep("missing"); err == nil || err.Code != "not_found" {
		t.Fatalf("missing: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, "a1"))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temp file left: %s", e.Name())
		}
	}
}

func TestSweepStoreRejectsSymlinkedSweepsDir(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	outside := t.TempDir()
	requireSymlink(t, outside, filepath.Join(env.ws, "sweeps"))
	rec := sweepFixture("x1", "2026-11-30T01:00:00Z")
	if env.s.saveSweep(&rec) == nil {
		t.Fatal("saved through symlink outside workspace")
	}
	if _, _, err := env.s.ListSweepsStatus(); err == nil {
		t.Fatal("listed symlinked directory")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote outside workspace: %v", entries)
	}
}

func TestCaptureSweepHardwareFreezesFreshSnapshot(t *testing.T) {
	env := newSweepStoreEnv(t, sweepDeviceOK, 0, 0)
	env.loadEngine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hw, apiErr := env.s.captureSweepHardware(ctx, []string{env.engine}, time.Now())
	mustAPI(t, apiErr)
	if !strings.Contains(string(hw.Hardware), `"memory_total_bytes":1024`) || hw.CapturedAt == "" || hw.OS == "" || hw.Arch == "" || hw.EngineVersion != "b9999" {
		t.Fatalf("hardware %+v registry %+v", hw, env.s.Registry().Engines[0])
	}
	if _, err := env.s.captureSweepHardware(ctx, []string{"missing-engine"}, time.Now()); err == nil || err.Code != "not_found" {
		t.Fatalf("missing engine: %v", err)
	}
	failing := newSweepStoreEnv(t, `{"command":"device-check","status":"failed"}`, 3, 0)
	failing.loadEngine(t)
	if _, err := failing.s.captureSweepHardware(ctx, []string{failing.engine}, time.Now()); err == nil {
		t.Fatal("failed device check produced a snapshot")
	}
}

func TestCaptureSweepHardwareWaitsAndHonorsContext(t *testing.T) {
	slow := newSweepStoreEnv(t, sweepDeviceOK, 0, 300*time.Millisecond)
	slow.loadEngine(t)
	mustAPI(t, slow.s.RefreshDevice())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stoppedAt := time.Now()
	hw, apiErr := slow.s.captureSweepHardware(ctx, []string{slow.engine}, stoppedAt)
	mustAPI(t, apiErr)
	if at, _ := time.Parse(time.RFC3339Nano, hw.CapturedAt); at.Before(stoppedAt) || slow.deviceRuns.Load() != 2 {
		t.Fatalf("reused a check from before the stop: captured %s runs %d", hw.CapturedAt, slow.deviceRuns.Load())
	}
	short, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	if _, err := slow.s.captureSweepHardware(short, []string{slow.engine}, time.Now()); err == nil || err.Code != "device_check_timeout" {
		t.Fatalf("timeout: %v", err)
	}
	before := slow.deviceRuns.Load()
	done, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	for _, engine := range []string{slow.engine, "missing-engine"} {
		if _, err := slow.s.captureSweepHardware(done, []string{engine}, time.Now()); err == nil || err.Code != "cancelled" {
			t.Fatalf("cancelled %s: %v", engine, err)
		}
	}
	time.Sleep(400 * time.Millisecond)
	if slow.deviceRuns.Load() > before+1 {
		t.Fatal("cancelled capture started a device check")
	}
}

func TestLoadSweepKeepsCompletedBatchThatReleasedItsLockMidRead(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	s := env.s
	running := sweepFixture("race", "2026-11-30T01:00:00Z")
	running.State = SweepStateRunning
	mustAPI(t, s.saveSweep(&running))
	s.mu.Lock()
	s.activeSweep, s.activeSweepNode = running.ID, LocalNodeID
	s.mu.Unlock()

	got, apiErr := s.loadSweepInterleaved(running.ID, true, func() {
		done := running
		done.State = SweepStateCompleted
		if err := s.saveSweep(&done); err != nil {
			t.Error(err)
		}
		s.releaseSweep(running.ID)
	})
	if apiErr != nil || got.State != SweepStateCompleted {
		t.Fatalf("state = %s err=%v, want completed", got.State, apiErr)
	}
	orphan := sweepFixture("orphan", "2026-11-30T01:00:00Z")
	orphan.State = SweepStateRunning
	mustAPI(t, s.saveSweep(&orphan))
	if got, err := s.LoadSweep(orphan.ID); err != nil || got.State != SweepStateInterrupted {
		t.Fatalf("orphan state = %s err %v, want interrupted", got.State, err)
	}
}

func TestSaveSweepValidatesBeforeWriting(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	rec := sweepFixture("a", "2026-11-30T01:00:00Z")
	mustAPI(t, env.s.saveSweep(&rec))
	for _, mutate := range []func(*SweepRecord){
		func(r *SweepRecord) { r.Items = nil },
		func(r *SweepRecord) { r.Hardware.Hardware = json.RawMessage("{bad") },
	} {
		bad := sweepFixture("a", rec.CreatedAt)
		mutate(&bad)
		if err := env.s.saveSweep(&bad); err == nil || err.Code != "invalid_input" {
			t.Fatalf("expected invalid_input, got %v", err)
		}
	}
	_, err := env.s.LoadSweep("a")
	mustAPI(t, err)
	secret := []string{"--api-key", "test-secret"}
	for _, mutate := range []func(*SweepRecord){
		func(r *SweepRecord) { r.Base.ExtraArgs = secret },
		func(r *SweepRecord) { r.Items[0].Request.ExtraArgs = secret },
		func(r *SweepRecord) { r.Items[0].Params.ExtraArgs = secret },
		func(r *SweepRecord) { r.Items[0].Command = append([]string{"llama-server"}, secret...) },
	} {
		leaky := sweepFixture("a", rec.CreatedAt)
		mutate(&leaky)
		if env.s.saveSweep(&leaky) == nil {
			t.Fatal("credential args saved")
		}
	}
	path := filepath.Join(env.ws, "sweeps", "a", "sweep.json")
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "test-secret") {
		t.Fatal("credential written to disk")
	}
	if env.s.saveSweep(nil) == nil {
		t.Fatal("nil saved")
	}
	raw, _ := os.ReadFile(path)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	doc["items"] = []any{nil}
	mustWriteJSON(t, path, doc, 0o644)
	if _, err := env.s.LoadSweep("a"); err == nil || err.Code != "sweep_corrupt" {
		t.Fatalf("null item loaded: %v", err)
	}
}

func TestSweepStoreRejectsSymlinksInsideWorkspace(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	other := filepath.Join(env.ws, "other")
	mustMkdir(t, other, filepath.Join(env.ws, "sweeps"))
	requireSymlink(t, other, filepath.Join(env.ws, "sweeps", "linked"))
	requireSymlink(t, filepath.Join(env.ws, "nowhere"), filepath.Join(env.ws, "sweeps", "dangling"))
	for _, id := range []string{"linked", "dangling"} {
		rec := sweepFixture(id, "2026-11-30T01:00:00Z")
		if env.s.saveSweep(&rec) == nil {
			t.Errorf("%s saved through symlink", id)
		}
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatalf("wrote into symlink target: %v", entries)
	}
	mustNotExist(t, filepath.Join(env.ws, "nowhere"))
	inside := newSweepStoreEnv(t, "", 1, 0)
	mustMkdir(t, filepath.Join(inside.ws, "elsewhere"))
	requireSymlink(t, filepath.Join(inside.ws, "elsewhere"), filepath.Join(inside.ws, "sweeps"))
	rec := sweepFixture("z", "2026-11-30T01:00:00Z")
	if inside.s.saveSweep(&rec) == nil {
		t.Fatal("saved through sweeps symlink inside workspace")
	}
}

func TestSaveAndLoadSweepConcurrent(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	const id = "345d0fdd32004bc4a9b8157aa82bf060"
	base := sweepFixture(id, "2026-11-30T01:00:00Z")
	mustAPI(t, env.s.saveSweep(&base))

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if got, err := env.s.LoadSweep(id); err != nil || got.ID != id {
					t.Errorf("concurrent LoadSweep: id=%q err=%+v", got.ID, err)
					return
				}
				if _, skipped, err := env.s.ListSweepsStatus(); err != nil || skipped != 0 {
					t.Errorf("concurrent ListSweepsStatus: skipped=%d err=%+v", skipped, err)
					return
				}
			}
		}()
	}
	for i := range 120 {
		next := base
		if i%2 == 0 {
			next.State = SweepStateRunning
		} else {
			next.State = SweepStateCompleted
		}
		if err := env.s.saveSweep(&next); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("saveSweep(%d): %+v", i, err)
		}
	}
	close(stop)
	wg.Wait()
}
