package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/inferyard"
)

const sweepDeviceOK = `{"command":"device-check","status":"inspected","completeness":"complete","limitations":[],"details":{"kind":"device_preflight.v1","hardware":{"apple_silicon":true,"memory_total_bytes":1024},"models":[],"recommendation":{},"platform_capabilities":{}}}`

type sweepStoreEnv struct {
	s          *Service
	ws, engine string
	deviceRuns *atomic.Int32
}

func newSweepStoreEnv(t *testing.T, deviceOut string, deviceCode int, deviceDelay time.Duration) sweepStoreEnv {
	t.Helper()
	ws := t.TempDir()
	engineBin := filepath.Join(ws, "engines", "llama", "llama-server")
	mustWriteFile(t, engineBin, []byte("#!/bin/sh\n"), 0o755)
	receipt, _ := json.Marshal(managedEngineReceipt{Definition: managedEngineDefinition, Family: "llama-cpp", Version: "b9999", InstallMode: "archive"})
	mustWriteFile(t, filepath.Join(filepath.Dir(engineBin), managedEngineReceiptName), receipt, 0o644)
	runs := &atomic.Int32{}
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := version(args); ok {
			return v, nil
		}
		if len(args) >= 2 && args[0] == "assets" && args[1] == "scan" {
			payload, _ := json.Marshal(map[string]any{"command": "assets scan", "status": "scanned", "completeness": "complete", "limitations": []string{},
				"details": inferyard.AssetScan{Definition: inferyard.AssetScanDefinition, Models: []inferyard.ScannedModel{},
					Engines: []inferyard.ScannedEngine{{Path: engineBin, ModifiedNs: 1, Family: "llama-cpp", Version: "b9999"}}}})
			return inferyard.Execution{Stdout: payload}, nil
		}
		if len(args) > 0 && args[0] == "device-check" {
			runs.Add(1)
			time.Sleep(deviceDelay)
			return inferyard.Execution{ExitCode: deviceCode, Stdout: []byte(deviceOut)}, nil
		}
		return inferyard.Execution{ExitCode: 1}, nil
	})
	s.mu.Lock()
	s.settings.WorkspaceRoot = &ws
	s.mu.Unlock()
	return sweepStoreEnv{s: s, ws: ws, deviceRuns: runs}
}

func (e *sweepStoreEnv) loadEngine(t *testing.T) {
	t.Helper()
	e.s.RefreshAssets()
	wait(t, func() bool { return len(e.s.Registry().Engines) == 1 && !e.s.Registry().Refreshing })
	e.engine = e.s.Registry().Engines[0].Name
}

func sweepFixture(id, created string) SweepRecord {
	return SweepRecord{ID: id, State: SweepStateCompleted, CreatedAt: created, Family: "llama-cpp", Bundle: SweepBundle,
		Base:     StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 8192},
		Hardware: SweepHardware{Hardware: json.RawMessage(`{"apple_silicon":true}`), CapturedAt: created, OS: "darwin", Arch: "arm64"},
		Items:    []SweepItem{{SweepPlanItem: SweepPlanItem{Index: 0, Status: SweepItemPending, Request: StandaloneStartRequest{Model: "m", Engine: "e", ContextSize: 8192}}}}}
}

func TestSweepRecordRoundTripAndList(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	s := env.s
	layers := 24
	older := sweepFixture("a1", "2026-11-30T01:00:00.1Z")
	older.Base.GPULayers = &layers
	older.Hardware.EngineVersion = "b1"
	older.Items = []SweepItem{{SweepPlanItem: SweepPlanItem{Index: 0, Status: SweepItemDone, Values: map[RunParamField]string{RunParamKVCacheType: "f16"}, Request: older.Base},
		Round: 2, RunID: "run-1", Command: []string{"/bin/llama-server", "-c", "8192"},
		Metrics: &ReportCompareMetrics{Passed: ptr(int64(97)), DecodeTokensPerSecond: ptr(48.2)}, Exclusivity: "exclusive"}}
	newer := sweepFixture("b2", "2026-11-30T01:00:00.11Z")
	for _, rec := range []*SweepRecord{&older, &newer} {
		if apiErr := s.saveSweep(rec); apiErr != nil {
			t.Fatal(apiErr)
		}
	}
	got, apiErr := s.LoadSweep("a1")
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	item := got.Items[0]
	if got.SchemaVersion != sweepSchemaVersion || got.UpdatedAt == "" || *got.Base.GPULayers != 24 || got.Hardware.EngineVersion != "b1" ||
		*item.Metrics.Passed != 97 || item.Metrics.Rate != nil || item.Values[RunParamKVCacheType] != "f16" || item.RunID != "run-1" || item.Round != 2 {
		t.Fatalf("round trip lost data: %+v", got)
	}
	root := filepath.Join(env.ws, "sweeps")
	writeRaw := func(id, body string) {
		mustWriteFile(t, filepath.Join(root, id, "sweep.json"), []byte(body), 0o644)
	}
	writeRaw("broken", "{")
	writeRaw("bare", `{"schema_version":1,"id":"bare"}`)
	list, apiErr := s.ListSweeps()
	if apiErr != nil || len(list) != 2 || list[0].ID != "b2" || list[1].ID != "a1" {
		t.Fatalf("list %+v err %v", list, apiErr)
	}
	for _, id := range []string{"broken", "bare"} {
		if _, apiErr := s.LoadSweep(id); apiErr == nil || apiErr.Code != "sweep_corrupt" {
			t.Errorf("%s: %v", id, apiErr)
		}
	}
	for _, id := range []string{"", ".", "..", "../x", "a/b", "A1"} {
		if _, apiErr := s.LoadSweep(id); apiErr == nil || apiErr.Code != "invalid_input" {
			t.Errorf("id %q: %v", id, apiErr)
		}
		bad := sweepFixture(id, "2026-11-30T01:00:00Z")
		if apiErr := s.saveSweep(&bad); apiErr == nil {
			t.Errorf("saved id %q", id)
		}
	}
	if _, apiErr := s.LoadSweep("missing"); apiErr == nil || apiErr.Code != "not_found" {
		t.Fatalf("missing: %v", apiErr)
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
	if err := os.Symlink(outside, filepath.Join(env.ws, "sweeps")); err != nil {
		t.Skip("symlink unsupported:", err)
	}
	rec := sweepFixture("x1", "2026-11-30T01:00:00Z")
	if apiErr := env.s.saveSweep(&rec); apiErr == nil {
		t.Fatal("saved through symlink outside workspace")
	}
	if _, apiErr := env.s.ListSweeps(); apiErr == nil {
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
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if !strings.Contains(string(hw.Hardware), `"memory_total_bytes":1024`) || hw.CapturedAt == "" || hw.OS == "" || hw.Arch == "" ||
		hw.EngineVersion != "b9999" {
		t.Fatalf("hardware %+v registry %+v", hw, env.s.Registry().Engines[0])
	}
	if _, apiErr := env.s.captureSweepHardware(ctx, []string{"missing-engine"}, time.Now()); apiErr == nil || apiErr.Code != "not_found" {
		t.Fatalf("missing engine: %v", apiErr)
	}
	failing := newSweepStoreEnv(t, `{"command":"device-check","status":"failed"}`, 3, 0)
	failing.loadEngine(t)
	if _, apiErr := failing.s.captureSweepHardware(ctx, []string{failing.engine}, time.Now()); apiErr == nil {
		t.Fatal("failed device check produced a snapshot")
	}
}

func TestCaptureSweepHardwareWaitsAndHonorsContext(t *testing.T) {
	slow := newSweepStoreEnv(t, sweepDeviceOK, 0, 300*time.Millisecond)
	slow.loadEngine(t)
	if apiErr := slow.s.RefreshDevice(); apiErr != nil {
		t.Fatal(apiErr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stoppedAt := time.Now()
	hw, apiErr := slow.s.captureSweepHardware(ctx, []string{slow.engine}, stoppedAt)
	if apiErr != nil {
		t.Fatalf("in-progress refresh not awaited: %v", apiErr)
	}
	if at, _ := time.Parse(time.RFC3339Nano, hw.CapturedAt); at.Before(stoppedAt) || slow.deviceRuns.Load() != 2 {
		t.Fatalf("reused a check from before the stop: captured %s runs %d", hw.CapturedAt, slow.deviceRuns.Load())
	}
	short, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	if _, apiErr := slow.s.captureSweepHardware(short, []string{slow.engine}, time.Now()); apiErr == nil || apiErr.Code != "device_check_timeout" {
		t.Fatalf("timeout: %v", apiErr)
	}
	before := slow.deviceRuns.Load()
	done, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	for _, engine := range []string{slow.engine, "missing-engine"} {
		if _, apiErr := slow.s.captureSweepHardware(done, []string{engine}, time.Now()); apiErr == nil || apiErr.Code != "cancelled" {
			t.Fatalf("cancelled %s: %v", engine, apiErr)
		}
	}
	time.Sleep(400 * time.Millisecond)
	if slow.deviceRuns.Load() > before+1 {
		t.Fatalf("cancelled capture started a device check")
	}
}

func TestLoadSweepKeepsCompletedBatchThatReleasedItsLockMidRead(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	s := env.s
	running := sweepFixture("race", "2026-11-30T01:00:00Z")
	running.State = SweepStateRunning
	if apiErr := s.saveSweep(&running); apiErr != nil {
		t.Fatal(apiErr)
	}
	s.mu.Lock()
	s.activeSweep, s.activeSweepNode = running.ID, LocalNodeID
	s.mu.Unlock()

	interleave := func() {
		done := running
		done.State = SweepStateCompleted
		if apiErr := s.saveSweep(&done); apiErr != nil {
			t.Error(apiErr)
		}
		s.releaseSweep(running.ID)
	}

	got, apiErr := s.loadSweepInterleaved(running.ID, true, interleave)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if got.State != SweepStateCompleted {
		t.Fatalf("state = %s, want completed: a batch that finished mid-read must not be rewritten to interrupted", got.State)
	}

	orphan := sweepFixture("orphan", "2026-11-30T01:00:00Z")
	orphan.State = SweepStateRunning
	if apiErr := s.saveSweep(&orphan); apiErr != nil {
		t.Fatal(apiErr)
	}
	if got, apiErr := s.LoadSweep(orphan.ID); apiErr != nil || got.State != SweepStateInterrupted {
		t.Fatalf("orphan state = %s err %v, want interrupted", got.State, apiErr)
	}
}

func TestSaveSweepValidatesBeforeWriting(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	rec := sweepFixture("a", "2026-11-30T01:00:00Z")
	if apiErr := env.s.saveSweep(&rec); apiErr != nil {
		t.Fatal(apiErr)
	}
	broken := rec
	broken.Items = nil
	if apiErr := env.s.saveSweep(&broken); apiErr == nil || apiErr.Code != "invalid_input" {
		t.Fatalf("empty items saved: %v", apiErr)
	}
	badHW := rec
	badHW.Hardware.Hardware = json.RawMessage("{bad")
	if apiErr := env.s.saveSweep(&badHW); apiErr == nil || apiErr.Code != "invalid_input" {
		t.Fatalf("invalid hardware saved: %v", apiErr)
	}
	if _, apiErr := env.s.LoadSweep("a"); apiErr != nil {
		t.Fatalf("valid record overwritten: %v", apiErr)
	}
	secret := []string{"--api-key", "test-secret"}
	leakyBase := sweepFixture("a", rec.CreatedAt)
	leakyBase.Base.ExtraArgs = secret
	leakyItem := sweepFixture("a", rec.CreatedAt)
	leakyItem.Items[0].Request.ExtraArgs = secret
	leakyParams := sweepFixture("a", rec.CreatedAt)
	leakyParams.Items[0].Params.ExtraArgs = secret
	leakyCommand := sweepFixture("a", rec.CreatedAt)
	leakyCommand.Items[0].Command = append([]string{"llama-server"}, secret...)
	for _, leaky := range []SweepRecord{leakyBase, leakyItem, leakyParams, leakyCommand} {
		if apiErr := env.s.saveSweep(&leaky); apiErr == nil {
			t.Fatal("credential args saved")
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(env.ws, "sweeps", "a", "sweep.json")); strings.Contains(string(raw), "test-secret") {
		t.Fatal("credential written to disk")
	}
	if apiErr := env.s.saveSweep(nil); apiErr == nil {
		t.Fatal("nil saved")
	}
	path := filepath.Join(env.ws, "sweeps", "a", "sweep.json")
	raw, _ := os.ReadFile(path)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	doc["items"] = []any{nil}
	raw, _ = json.Marshal(doc)
	mustWriteFile(t, path, raw, 0o644)
	if _, apiErr := env.s.LoadSweep("a"); apiErr == nil || apiErr.Code != "sweep_corrupt" {
		t.Fatalf("null item loaded: %v", apiErr)
	}
}

func TestSweepStoreRejectsSymlinksInsideWorkspace(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	other := filepath.Join(env.ws, "other")
	mustMkdir(t, other, filepath.Join(env.ws, "sweeps"))
	if err := os.Symlink(other, filepath.Join(env.ws, "sweeps", "linked")); err != nil {
		t.Skip("symlink unsupported:", err)
	}
	requireSymlink(t, filepath.Join(env.ws, "nowhere"), filepath.Join(env.ws, "sweeps", "dangling"))
	for _, id := range []string{"linked", "dangling"} {
		rec := sweepFixture(id, "2026-11-30T01:00:00Z")
		if apiErr := env.s.saveSweep(&rec); apiErr == nil {
			t.Errorf("%s saved through symlink", id)
		}
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Fatalf("wrote into symlink target: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(env.ws, "nowhere")); !os.IsNotExist(err) {
		t.Fatal("dangling target created")
	}
	inside := newSweepStoreEnv(t, "", 1, 0)
	mustMkdir(t, filepath.Join(inside.ws, "elsewhere"))
	requireSymlink(t, filepath.Join(inside.ws, "elsewhere"), filepath.Join(inside.ws, "sweeps"))
	rec := sweepFixture("z", "2026-11-30T01:00:00Z")
	if apiErr := inside.s.saveSweep(&rec); apiErr == nil {
		t.Fatal("saved through sweeps symlink inside workspace")
	}
}

func TestSaveAndLoadSweepConcurrent(t *testing.T) {
	env := newSweepStoreEnv(t, "", 1, 0)
	const id = "345d0fdd32004bc4a9b8157aa82bf060"
	base := sweepFixture(id, "2026-11-30T01:00:00Z")
	if apiErr := env.s.saveSweep(&base); apiErr != nil {
		t.Fatal(apiErr)
	}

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
				got, apiErr := env.s.LoadSweep(id)
				if apiErr != nil {
					t.Errorf("concurrent LoadSweep: %+v", apiErr)
					return
				}
				if got.ID != id {
					t.Errorf("unexpected ID %q", got.ID)
					return
				}
				if _, skipped, listErr := env.s.ListSweepsStatus(); listErr != nil || skipped != 0 {
					t.Errorf("concurrent ListSweepsStatus: skipped=%d err=%+v", skipped, listErr)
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
		if apiErr := env.s.saveSweep(&next); apiErr != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("saveSweep(%d): %+v", i, apiErr)
		}
	}
	close(stop)
	wg.Wait()
}
