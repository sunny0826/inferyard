package e2e

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func fakeGGUFNamed(displayName string, ctxLen uint32) []byte {
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	kvs := []struct {
		key  string
		kind uint32
		str  string
		num  uint32
	}{
		{"general.name", 8, displayName, 0},
		{"general.architecture", 8, "llama", 0},
		{"general.file_type", 4, "", 0},
		{"llama.context_length", 4, "", ctxLen},
		{"tokenizer.chat_template", 8, "{{ messages }}", 0},
	}
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kvs)))
	for _, kv := range kvs {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kv.key)))
		buf.WriteString(kv.key)
		_ = binary.Write(&buf, binary.LittleEndian, kv.kind)
		if kv.kind == 8 {
			_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kv.str)))
			buf.WriteString(kv.str)
		} else {
			_ = binary.Write(&buf, binary.LittleEndian, kv.num)
		}
	}
	return buf.Bytes()
}

func setupLocalNodeFakeWorkspace(t *testing.T, modelFiles []string) (*Env, *core.Service, string, []string) {
	t.Helper()
	cli := ResolveCLI(t)
	env := NewEnv(t, cli)
	ctx := context.Background()

	if out, err := env.Command(cli, "init", "--out", env.Workspace).CombinedOutput(); err != nil {
		t.Fatalf("inferyard init failed: %v\n%s", err, string(out))
	}
	if err := os.MkdirAll(env.Models, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, fname := range modelFiles {
		name := strings.TrimSuffix(fname, filepath.Ext(fname))
		if err := os.WriteFile(filepath.Join(env.Models, fname), fakeGGUFNamed(name, 65536), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName = "llama-server.exe"
	}
	engBin := filepath.Join(env.Workspace, "engines", "fake-llama", exeName)
	stageFakeEngineBinary(t, engBin, "node")

	svc, err := core.New(ctx, env.Options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = svc.ShutdownWithOptions(shutCtx, true)
	})

	mustJSON := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	if _, apiErr := svc.UpdateSettings(map[string]json.RawMessage{
		"inferyard_path": mustJSON(cli),
		"workspace_root": mustJSON(env.Workspace),
	}); apiErr != nil {
		t.Fatalf("UpdateSettings: %+v", apiErr)
	}
	if _, apiErr := svc.InitAndRegisterLocalEngine(ctx, core.InitLocalEngineRequest{
		Family:     "llama-cpp",
		Executable: engBin,
	}); apiErr != nil {
		t.Fatalf("InitAndRegisterLocalEngine: %+v", apiErr)
	}
	_ = svc.RefreshAssets()

	var engineName string
	discovered := make([]string, len(modelFiles))
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		reg := svc.Registry()
		if !reg.Refreshing {
			// Prefer the authoritative local_installation entry: a receipt-less bare binary
			// in the same directory must never sort ahead of the registered installation.
			for _, eng := range reg.Engines {
				if eng.Kind == "local_installation" {
					engineName = eng.Name
					break
				}
			}
			if engineName == "" && len(reg.Engines) > 0 {
				engineName = reg.Engines[0].Name
			}
			matched := 0
			for i, fname := range modelFiles {
				for _, m := range reg.Models {
					if m.Available && (m.Name == fname || filepath.Base(m.Path) == fname) {
						discovered[i] = m.Name
						matched++
						break
					}
				}
			}
			if engineName != "" && matched == len(modelFiles) {
				for i, eng := range reg.Engines {
					if eng.Kind != "local_installation" {
						continue
					}
					for j := 0; j < i; j++ {
						if reg.Engines[j].Kind == "legacy_binary" {
							t.Fatalf("bare binary %q sorted ahead of local_installation %q: %+v", reg.Engines[j].Name, eng.Name, reg.Engines)
						}
					}
				}
				return env, svc, engineName, discovered
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("assets not discovered in time: reg=%+v", svc.Registry())
	return nil, nil, "", nil
}

func waitSweepTerminal(t *testing.T, svc *core.Service, sweepID string, timeout time.Duration) core.SweepRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		rec, apiErr := svc.LoadSweep(sweepID)
		if apiErr != nil {
			t.Fatalf("LoadSweep(%s): %+v", sweepID, apiErr)
		}
		if rec.State != core.SweepStateRunning {
			return rec
		}
		time.Sleep(150 * time.Millisecond)
	}
	rec, _ := svc.LoadSweep(sweepID)
	t.Fatalf("sweep %s timed out in state=%s items=%+v", sweepID, rec.State, rec.Items)
	return core.SweepRecord{}
}

// INV-SWEEP-01: Parameter grid exclusion, real execution, recommendation, preset save,
// crash recovery via ContinueSweep without re-running completed items, and 2-round combo funnel.
func TestSweepRealLifecycleComboAndCrashResume(t *testing.T) {
	allowParallel(t)
	t.Run("GridAndCrashResume", func(t *testing.T) {
		allowParallel(t)
		runSweepGridAndCrashResume(t)
	})
	t.Run("ComboFunnel", func(t *testing.T) {
		allowParallel(t)
		runSweepComboFunnel(t)
	})
}

func runSweepGridAndCrashResume(t *testing.T) {
	env, svc, engineName, models := setupLocalNodeFakeWorkspace(t, []string{"Fake-Alpha.gguf"})
	ctx := context.Background()

	// 1. Parameter grid: FlashAttn [on, off] x KVCacheType [f16, q8_0] -> 3 runnable + 1 invalid_combo.
	gridReq := core.SweepStartRequest{
		Base: core.StandaloneStartRequest{
			Model:       models[0],
			Engine:      engineName,
			ContextSize: 4096,
		},
		Axes: []core.SweepAxis{
			{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}},
			{Field: core.RunParamKVCacheType, Values: []string{"f16", "q8_0"}},
		},
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 10,
	}
	plan, apiErr := svc.PlanSweep(core.SweepPlanRequest{Base: gridReq.Base, Axes: gridReq.Axes})
	if apiErr != nil {
		t.Fatalf("PlanSweep: %+v", apiErr)
	}
	if len(plan.Items) != 4 {
		t.Fatalf("expected 4 planned items, got %d", len(plan.Items))
	}

	started, apiErr := svc.StartSweep(ctx, gridReq)
	if apiErr != nil {
		t.Fatalf("StartSweep grid: %+v", apiErr)
	}
	final := waitSweepTerminal(t, svc, started.ID, 3*time.Minute)
	if final.State != core.SweepStateCompleted {
		t.Fatalf("grid sweep state = %s, want completed; items=%+v", final.State, final.Items)
	}
	doneCount, excludedInvalid := 0, 0
	for _, it := range final.Items {
		if it.Values[core.RunParamFlashAttn] == "off" && it.Values[core.RunParamKVCacheType] == "q8_0" {
			if it.Status != core.SweepItemExcluded || it.Reason != core.SweepExcludeInvalidCombo {
				t.Fatalf("expected off+q8_0 excluded as invalid_combo, got %+v", it)
			}
			excludedInvalid++
			continue
		}
		if it.Status != core.SweepItemDone || it.RunID == "" || it.ReportPath == "" || it.Metrics == nil {
			t.Fatalf("expected runnable item done with metrics & report, got %+v", it)
		}
		if _, err := os.Stat(filepath.Join(it.ReportPath, "studio.json")); err != nil {
			t.Fatalf("missing studio.json for item %d: %v", it.Index, err)
		}
		doneCount++
	}
	if doneCount != 3 || excludedInvalid != 1 {
		t.Fatalf("grid counts: done=%d excludedInvalid=%d", doneCount, excludedInvalid)
	}
	if final.Recommendation == nil || final.Recommendation.Index == nil {
		t.Fatalf("expected sweep recommendation, got %+v", final.Recommendation)
	}

	// Save winner as named preset and verify duplicate overwrite protection.
	winner := final.Items[*final.Recommendation.Index]
	preset := core.ServicePreset{
		PresetName:  "sweep-winner",
		Model:       winner.Request.Model,
		Engine:      winner.Request.Engine,
		ContextSize: winner.Request.ContextSize,
		ExtraArgs:   winner.Request.ExtraArgs,
	}
	if err := svc.SaveNodeServicePresetChecked(core.LocalNodeID, preset, false); err != nil {
		t.Fatalf("SaveNodeServicePresetChecked initial: %v", err)
	}
	if err := svc.SaveNodeServicePresetChecked(core.LocalNodeID, preset, false); err == nil {
		t.Fatal("expected duplicate preset save without allowOverwrite to fail")
	}

	// 2. Crash recovery: simulate interrupted sweep (item 0 done, item 1 pending) on fresh core.Service.
	resumed := final
	resumed.ID = "sweep-crash-resume-e2e"
	resumed.State = core.SweepStateInterrupted
	resumed.Recommendation = nil
	origItem0RunID := resumed.Items[0].RunID
	resumed.Items[1].Status = core.SweepItemPending
	resumed.Items[1].RunID = ""
	resumed.Items[1].RunPath = ""
	resumed.Items[1].ReportPath = ""
	resumed.Items[1].Metrics = nil
	resumed.Items[1].TaskID = ""
	resumed.Items[1].StartedAt = ""
	resumed.Items[1].FinishedAt = ""
	resumeDir := filepath.Join(env.Workspace, "sweeps", resumed.ID)
	if err := os.MkdirAll(resumeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(resumeDir, "sweep.json"), resumed)

	// Shut down first service instance before restarting fresh core.Service for crash recovery.
	shut1, cancel1 := context.WithTimeout(ctx, 15*time.Second)
	_ = svc.Shutdown(shut1)
	cancel1()

	svc2, err := core.New(ctx, env.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = svc2.ShutdownWithOptions(shutCtx, true)
	}()
	_ = svc2.RefreshAssets()
	waitAssetsReady(t, svc2)

	if _, apiErr := svc2.ContinueSweep(ctx, resumed.ID, false); apiErr != nil {
		t.Fatalf("ContinueSweep: %+v", apiErr)
	}
	afterResume := waitSweepTerminal(t, svc2, resumed.ID, 3*time.Minute)
	if afterResume.State != core.SweepStateCompleted {
		t.Fatalf("resumed sweep state = %s, want completed; items=%+v", afterResume.State, afterResume.Items)
	}
	if afterResume.Items[0].RunID != origItem0RunID {
		t.Fatalf("ContinueSweep re-ran already-done item 0: got %q, want %q", afterResume.Items[0].RunID, origItem0RunID)
	}
	if afterResume.Items[1].Status != core.SweepItemDone || afterResume.Items[1].RunID == "" {
		t.Fatalf("ContinueSweep did not complete pending item 1: %+v", afterResume.Items[1])
	}
}

func runSweepComboFunnel(t *testing.T) {
	_, svc, engineName, models := setupLocalNodeFakeWorkspace(t, []string{"Fake-Alpha.gguf", "Fake-Beta.gguf"})
	ctx := context.Background()

	// Two-round Combo funnel: 1 engine x 2 models -> promote top-1 -> round-2 FlashAttn [on, off].
	comboStart, apiErr := svc.StartSweep(ctx, core.SweepStartRequest{
		Combo: &core.SweepComboRequest{
			Engines:     []string{engineName},
			Models:      models,
			ContextSize: 4096,
			PromoteK:    1,
			Round2Axes: []core.SweepFamilyAxes{
				{
					Family: "llama-cpp",
					Axes:   []core.SweepAxis{{Field: core.RunParamFlashAttn, Values: []string{"on", "off"}}},
				},
			},
		},
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 10,
	})
	if apiErr != nil {
		t.Fatalf("StartSweep combo: %+v", apiErr)
	}
	comboFinal := waitSweepTerminal(t, svc, comboStart.ID, 3*time.Minute)
	if comboFinal.State != core.SweepStateCompleted {
		t.Fatalf("combo sweep state = %s, want completed; items=%+v", comboFinal.State, comboFinal.Items)
	}
	if comboFinal.Combo == nil || len(comboFinal.Combo.Promoted) != 1 {
		t.Fatalf("expected top-1 promotion in combo sweep, got %+v", comboFinal.Combo)
	}
	r1Done, r2Done := 0, 0
	for _, it := range comboFinal.Items {
		if it.Status != core.SweepItemDone {
			t.Fatalf("expected all combo items done, got %+v", it)
		}
		if it.Round == 1 {
			r1Done++
		} else if it.Round == 2 && it.Parent != nil {
			r2Done++
		}
	}
	if r1Done != 2 || r2Done != 2 {
		t.Fatalf("unexpected combo round counts: r1=%d r2=%d", r1Done, r2Done)
	}
	if comboFinal.Recommendation == nil || comboFinal.Recommendation.Index == nil {
		t.Fatalf("expected combo recommendation, got %+v", comboFinal.Recommendation)
	}
}

func waitAssetsReady(t *testing.T, svc *core.Service) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		reg := svc.Registry()
		if !reg.Refreshing && len(reg.Engines) > 0 && len(reg.Models) > 0 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("registry did not populate: %+v", svc.Registry())
}

// INV-SWEEP-01 (remote): Real loopback Go Hub <-> Python NodeAgent remote sweep execution & synced report.
func TestRemoteNodeSweepLifecycle(t *testing.T) {
	allowParallel(t)
	cliPath := ResolveCLI(t)
	env := NewEnv(t, cliPath)
	ctx := context.Background()

	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	hubDir := filepath.Join(root, "hub")
	stateDir := filepath.Join(root, "agent-state")
	agentHostDir := filepath.Join(root, "agent-host")
	if err := os.MkdirAll(agentHostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentHostDir, "sitecustomize.py"), cliBootstrap, 0o600); err != nil {
		t.Fatal(err)
	}

	hub, err := remote.NewHub(remote.HubConfig{
		DataDir:        hubDir,
		ListenAddr:     "127.0.0.1:0",
		UDPJoinAddr:    "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1"},
		CLIVersion:     core.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(ctx); err != nil {
		t.Fatal(err)
	}
	env.Options.RemoteHub = hub
	svc, err := core.New(ctx, env.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = svc.Shutdown(shutCtx)
	}()

	mustJSON := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	if _, apiErr := svc.UpdateSettings(map[string]json.RawMessage{
		"inferyard_path": mustJSON(cliPath),
		"workspace_root": mustJSON(env.Workspace),
	}); apiErr != nil {
		t.Fatalf("UpdateSettings: %+v", apiErr)
	}

	nodeID := pairLoopbackNode(t, env, svc, hub, cliPath, stateDir)
	agentCmd, cancelAgent, agentOut := startLoopbackNodeAgent(t, cliPath, stateDir, hub.Addr(), agentHostDir)
	defer func() {
		cancelAgent()
		_ = agentCmd.Wait()
	}()
	waitNodeOnline(t, svc, nodeID, agentOut)

	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName = "llama-server.exe"
	}
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wsDir := filepath.Join(stateDir, "workspace")
	modelPath := filepath.Join(wsDir, "models", "Remote-Sweep.gguf")
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, fakeGGUFNamed(DisplayName, 65536), 0o600); err != nil {
		t.Fatal(err)
	}
	engDir := filepath.Join(wsDir, "engines", "llama-cpp-b9000")
	engExe := filepath.Join(engDir, exeName)
	copyExecutableFile(t, testBin, engExe)
	writeJSONFile(t, filepath.Join(engDir, "engine-prepare.json"), map[string]any{
		"family":         "llama-cpp",
		"engine_release": "b9000",
		"engine":         engExe,
		"source_url":     "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.tar.gz",
	})
	if _, apiErr := svc.RefreshNodeAssets(ctx, nodeID); apiErr != nil {
		t.Fatalf("RefreshNodeAssets: %+v\nagent:\n%s", apiErr, agentOut.String())
	}

	started, apiErr := svc.StartSweep(ctx, core.SweepStartRequest{
		NodeID: nodeID,
		Base: core.StandaloneStartRequest{
			Model:       DisplayName,
			Engine:      "llama-cpp · b9000",
			ContextSize: 4096,
		},
		Axes: []core.SweepAxis{
			{Field: core.RunParamFlashAttn, Values: []string{"on"}},
		},
		ReasoningMode: core.ReasoningModeOff,
		SpeedFloorTPS: 10,
	})
	if apiErr != nil {
		t.Fatalf("StartSweep remote: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	final := waitSweepTerminal(t, svc, started.ID, 3*time.Minute)
	if final.State != core.SweepStateCompleted || len(final.Items) != 1 || final.Items[0].Status != core.SweepItemDone {
		t.Fatalf("remote sweep unexpected result: state=%s items=%+v\nagent:\n%s", final.State, final.Items, agentOut.String())
	}
	if final.Recommendation == nil || final.Recommendation.Index == nil {
		t.Fatalf("expected remote sweep recommendation, got %+v", final.Recommendation)
	}
	synced := waitAutoSyncedRemoteReport(t, svc, nodeID, agentOut)
	if !synced.IsRemote || !synced.VerifiedFromRaw {
		t.Fatalf("expected VerifiedFromRaw remote report after remote sweep, got %+v", synced)
	}
}
