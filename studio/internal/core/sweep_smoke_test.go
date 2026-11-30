package core

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestSweepRealHardwareSmoke runs a real 2x2 llama.cpp Config Sweep grid on a <=2B GGUF model
// when explicitly enabled via INFERYARD_SWEEP_SMOKE=1.
func TestSweepRealHardwareSmoke(t *testing.T) {
	if os.Getenv("INFERYARD_SWEEP_SMOKE") != "1" {
		t.Skip("set INFERYARD_SWEEP_SMOKE=1 to run real-hardware Config Sweep smoke test")
	}
	llamaBin := os.Getenv("INFERYARD_SWEEP_SMOKE_ENGINE")
	if llamaBin == "" {
		var err error
		llamaBin, err = exec.LookPath("llama-server")
		if err != nil {
			t.Fatalf("llama-server not found: %v", err)
		}
	}
	if _, err := os.Stat(llamaBin); err != nil {
		t.Fatalf("smoke engine unavailable at %s: %v", llamaBin, err)
	}
	modelSrc := os.Getenv("INFERYARD_SWEEP_SMOKE_MODEL")
	if modelSrc == "" {
		home, _ := os.UserHomeDir()
		modelSrc = filepath.Join(home, ".inferyard", "models", "SmolLM2-135M-Instruct-Q4_K_M", "SmolLM2-135M-Instruct-Q4_K_M.gguf")
	}
	modelInfo, err := os.Stat(modelSrc)
	if err != nil || modelInfo.IsDir() {
		t.Fatalf("smoke model unavailable at %s: %v", modelSrc, err)
	}
	if modelInfo.Size() > 2500<<20 {
		t.Fatalf("smoke model %s exceeds <=2B GGUF size bound: %d bytes", modelSrc, modelInfo.Size())
	}
	cliBin := os.Getenv("INFERYARD_SWEEP_SMOKE_CLI")
	if cliBin == "" {
		if wd, err := os.Getwd(); err == nil {
			candidate := filepath.Clean(filepath.Join(wd, "..", "..", "..", "cli", ".venv", "bin", "inferyard"))
			if _, err := os.Stat(candidate); err == nil {
				cliBin = candidate
			}
		}
	}
	if cliBin == "" {
		var err error
		cliBin, err = exec.LookPath("inferyard")
		if err != nil {
			t.Fatalf("inferyard CLI not found: %v", err)
		}
	}

	rootDir := t.TempDir()
	ws := filepath.Join(rootDir, "ws")
	if out, err := exec.Command(cliBin, "init", "--out", ws, "--bundle", SweepBundle).CombinedOutput(); err != nil {
		t.Fatalf("inferyard init failed: %v\n%s", err, string(out))
	}
	settingsPath := filepath.Join(rootDir, "settings.json")
	settingsRaw, _ := json.Marshal(UserSettings{
		WorkspaceRoot:    ptr(ws),
		InferyardPath:    ptr(cliBin),
		ExtraModelsRoots: []string{filepath.Dir(modelSrc)},
	})
	if err := os.WriteFile(settingsPath, settingsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	svc, err := New(ctx, Options{
		SettingsPath:  settingsPath,
		HostStatePath: filepath.Join(rootDir, "host.json"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	if _, apiErr := svc.InitAndRegisterLocalEngine(ctx, InitLocalEngineRequest{
		Family:     "llama-cpp",
		Executable: llamaBin,
	}); apiErr != nil {
		t.Fatalf("InitAndRegisterLocalEngine failed: %#v", apiErr)
	}

	svc.RefreshDevice()
	svc.RefreshAssets()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		reg := svc.Registry()
		if !reg.Refreshing && len(reg.Models) > 0 && len(reg.Engines) > 0 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	reg := svc.Registry()
	wantModelBase := filepath.Base(modelSrc)
	modelName := ""
	for _, m := range reg.Models {
		if m.Available && (m.Name == wantModelBase || filepath.Base(m.Path) == wantModelBase) {
			modelName = m.Name
			break
		}
	}
	if modelName == "" || len(reg.Engines) == 0 {
		t.Fatalf("expected smoke model %q and engine in registry: models=%+v engines=%+v", wantModelBase, reg.Models, reg.Engines)
	}
	engineName := reg.Engines[0].Name
	t.Logf("smoke target: engine=%q model=%q cli=%q", engineName, modelName, cliBin)

	// 2x2 grid: Flash Attention [on, off] x KV Cache Type [f16, q8_0] -> 3 runnable + 1 invalid_combo excluded.
	req := SweepStartRequest{
		Base: StandaloneStartRequest{
			Model:       modelName,
			Engine:      engineName,
			ContextSize: 2048,
		},
		Axes: []SweepAxis{
			{Field: RunParamFlashAttn, Values: []string{"on", "off"}},
			{Field: RunParamKVCacheType, Values: []string{"f16", "q8_0"}},
		},
		ReasoningMode: ReasoningModeOff,
		SpeedFloorTPS: 10,
	}
	plan, apiErr := svc.PlanSweep(SweepPlanRequest{Base: req.Base, Axes: req.Axes})
	if apiErr != nil {
		t.Fatalf("PlanSweep failed: %+v", apiErr)
	}
	planPending, planExcluded := 0, 0
	for _, it := range plan.Items {
		if it.Status == SweepItemPending {
			planPending++
		} else if it.Status == SweepItemExcluded {
			planExcluded++
		}
	}
	if len(plan.Items) != 4 || planPending != 3 || planExcluded != 1 {
		t.Fatalf("unexpected 2x2 plan: total=%d pending=%d excluded=%d items=%+v", len(plan.Items), planPending, planExcluded, plan.Items)
	}

	started, apiErr := svc.StartSweep(ctx, req)
	if apiErr != nil {
		t.Fatalf("StartSweep failed: %+v", apiErr)
	}
	t.Logf("started sweep %s (%d items)", started.ID, len(started.Items))

	var final SweepRecord
	for {
		rec, loadErr := svc.LoadSweep(started.ID)
		if loadErr != nil {
			t.Fatalf("LoadSweep(%s): %+v", started.ID, loadErr)
		}
		if rec.State != SweepStateRunning {
			final = rec
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("smoke sweep timed out: state=%s items=%+v", rec.State, rec.Items)
		}
		time.Sleep(1 * time.Second)
	}

	if final.State != SweepStateCompleted {
		t.Fatalf("final sweep state = %s, want completed; items=%+v", final.State, final.Items)
	}
	seenDone := map[string]bool{}
	excludedMatched := false
	bestIdx := -1
	for i, it := range final.Items {
		t.Logf("item %d status=%s values=%v reason=%s run=%s report=%s metrics=%+v cmd=%v err=%#v",
			it.Index, it.Status, it.Values, it.Reason, it.RunID, it.ReportPath, it.Metrics, it.Command, it.Error)
		fa := it.Values[RunParamFlashAttn]
		kv := it.Values[RunParamKVCacheType]
		key := fa + "|" + kv
		switch it.Status {
		case SweepItemDone:
			if len(it.Command) == 0 || it.ReportPath == "" || it.Metrics == nil {
				t.Fatalf("done item %d missing evidence: cmd=%v report=%q metrics=%+v", it.Index, it.Command, it.ReportPath, it.Metrics)
			}
			cmdLine := strings.Join(it.Command, " ")
			if !strings.Contains(cmdLine, "-fa "+fa) || !strings.Contains(cmdLine, "-ctk "+kv) || !strings.Contains(cmdLine, "-ctv "+kv) {
				t.Fatalf("done item %d command %q did not apply axis values fa=%s kv=%s", it.Index, cmdLine, fa, kv)
			}
			seenDone[key] = true
			if bestIdx < 0 || sweepSmokeBetter(it.Metrics, final.Items[bestIdx].Metrics) {
				bestIdx = i
			}
		case SweepItemExcluded:
			if fa != "off" || kv != "q8_0" || it.Reason != SweepExcludeInvalidCombo {
				t.Fatalf("excluded item %d mismatch: fa=%q kv=%q reason=%q", it.Index, fa, kv, it.Reason)
			}
			excludedMatched = true
		default:
			t.Fatalf("unexpected item %d status=%s err=%#v log=%v", it.Index, it.Status, it.Error, it.LogTail)
		}
	}
	for _, wantKey := range []string{"on|f16", "on|q8_0", "off|f16"} {
		if !seenDone[wantKey] {
			t.Fatalf("missing completed combo %q in %+v", wantKey, seenDone)
		}
	}
	if !excludedMatched {
		t.Fatal("missing excluded off|q8_0 combo")
	}
	if len(svc.ManagedServices()) != 0 {
		t.Fatalf("managed services leaked after sweep: %+v", svc.ManagedServices())
	}

	// Save the best completed row as a named preset and read it back field-by-field.
	win := final.Items[bestIdx].Request
	presetName := "best-" + final.ID[:8]
	preset := ServicePreset{
		NodeID:      LocalNodeID,
		PresetName:  presetName,
		Model:       win.Model,
		Engine:      win.Engine,
		ContextSize: win.ContextSize,
		GPULayers:   win.GPULayers,
		Threads:     win.Threads,
		ExtraArgs:   win.ExtraArgs,
	}
	if err := svc.SaveNodeServicePresetChecked(LocalNodeID, preset, false); err != nil {
		t.Fatalf("SaveNodeServicePresetChecked failed: %v", err)
	}
	var readBack *ServicePreset
	for _, p := range svc.RecentNodeServices(LocalNodeID) {
		if p.PresetName == presetName {
			cp := p
			readBack = &cp
			break
		}
	}
	if readBack == nil {
		t.Fatalf("saved preset %q not found on read-back", presetName)
	}
	if readBack.Model != win.Model || readBack.Engine != win.Engine || readBack.ContextSize != win.ContextSize || !slices.Equal(readBack.ExtraArgs, win.ExtraArgs) {
		t.Fatalf("read-back preset mismatch: got=%+v want=%+v", *readBack, win)
	}
}

func sweepSmokeBetter(a, b *ReportCompareMetrics) bool {
	var aRate, bRate float64
	if a != nil && a.Rate != nil {
		aRate = *a.Rate
	}
	if b != nil && b.Rate != nil {
		bRate = *b.Rate
	}
	if aRate != bRate {
		return aRate > bRate
	}
	var aTPS, bTPS float64
	if a != nil && a.OutputTokensPerSecond != nil {
		aTPS = *a.OutputTokensPerSecond
	}
	if b != nil && b.OutputTokensPerSecond != nil {
		bTPS = *b.OutputTokensPerSecond
	}
	return aTPS > bTPS
}
