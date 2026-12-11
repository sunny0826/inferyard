package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSweepRealHardwareSmoke(t *testing.T) {
	if os.Getenv("INFERYARD_SWEEP_SMOKE") != "1" {
		t.Skip("set INFERYARD_SWEEP_SMOKE=1 to run real-hardware Config Sweep smoke test")
	}
	llamaBin := os.Getenv("INFERYARD_SWEEP_SMOKE_ENGINE")
	if llamaBin == "" {
		var err error
		llamaBin, err = exec.LookPath("llama-server")
		must(t, err)
	}
	mustExist(t, llamaBin)
	modelSrc := os.Getenv("INFERYARD_SWEEP_SMOKE_MODEL")
	if modelSrc == "" {
		home, _ := os.UserHomeDir()
		modelSrc = filepath.Join(home, ".inferyard", "models", "SmolLM2-135M-Instruct-Q4_K_M", "SmolLM2-135M-Instruct-Q4_K_M.gguf")
	}
	modelInfo, err := os.Stat(modelSrc)
	if err != nil || modelInfo.IsDir() || modelInfo.Size() > 2500<<20 {
		t.Fatalf("invalid smoke model %s: info=%+v err=%v", modelSrc, modelInfo, err)
	}
	rootDir := t.TempDir()
	cliBin := os.Getenv("INFERYARD_SWEEP_SMOKE_CLI")
	if cliBin == "" {
		if wd, err := os.Getwd(); err == nil {
			repoRoot := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
			built := filepath.Join(rootDir, "inferyard")
			cmd := exec.Command("go", "build", "-o", built, "./cmd/inferyard")
			cmd.Dir = repoRoot
			if out, buildErr := cmd.CombinedOutput(); buildErr == nil {
				cliBin = built
			} else {
				t.Logf("go build ./cmd/inferyard fallback failed: %v\n%s", buildErr, string(out))
			}
		}
	}
	if cliBin == "" {
		cliBin, err = exec.LookPath("inferyard")
		must(t, err)
	}

	ws := filepath.Join(rootDir, "ws")
	if out, err := exec.Command(cliBin, "init", "--out", ws, "--bundle", SweepBundle).CombinedOutput(); err != nil {
		t.Fatalf("inferyard init failed: %v\n%s", err, string(out))
	}
	settingsPath := filepath.Join(rootDir, "settings.json")
	mustWriteJSON(t, settingsPath, UserSettings{WorkspaceRoot: ptr(ws), ExtraModelsRoots: []string{filepath.Dir(modelSrc)}}, 0o600)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	svc := newTestService(t, Options{SettingsPath: settingsPath, HostStatePath: filepath.Join(rootDir, "host.json")})
	_, apiErr := svc.InitAndRegisterLocalEngine(ctx, InitLocalEngineRequest{Family: "llama-cpp", Executable: llamaBin})
	mustAPI(t, apiErr)

	svc.RefreshDevice()
	svc.RefreshAssets()
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		if reg := svc.Registry(); !reg.Refreshing && len(reg.Models) > 0 && len(reg.Engines) > 0 {
			break
		}
	}
	reg := svc.Registry()
	wantModelBase, modelName := filepath.Base(modelSrc), ""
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

	req := SweepStartRequest{
		Base:          StandaloneStartRequest{Model: modelName, Engine: engineName, ContextSize: 2048},
		Axes:          []SweepAxis{{Field: RunParamFlashAttn, Values: []string{"on", "off"}}, {Field: RunParamKVCacheType, Values: []string{"f16", "q8_0"}}},
		ReasoningMode: ReasoningModeOff, SpeedFloorTPS: 10,
	}
	plan, apiErr := svc.PlanSweep(SweepPlanRequest{Base: req.Base, Axes: req.Axes})
	mustAPI(t, apiErr)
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
	mustAPI(t, apiErr)
	var final SweepRecord
	for {
		rec, loadErr := svc.LoadSweep(started.ID)
		mustAPI(t, loadErr)
		if rec.State != SweepStateRunning {
			final = rec
			break
		}
		if ctx.Err() != nil {
			t.Fatalf("smoke sweep timed out: state=%s items=%+v", rec.State, rec.Items)
		}
		time.Sleep(time.Second)
	}
	if final.State != SweepStateCompleted {
		t.Fatalf("final sweep state = %s, want completed; items=%+v", final.State, final.Items)
	}

	seenDone, excludedMatched, bestIdx := map[string]bool{}, false, -1
	for i, it := range final.Items {
		fa, kv := it.Values[RunParamFlashAttn], it.Values[RunParamKVCacheType]
		switch it.Status {
		case SweepItemDone:
			cmdLine := strings.Join(it.Command, " ")
			if len(it.Command) == 0 || it.ReportPath == "" || it.Metrics == nil ||
				!strings.Contains(cmdLine, "-fa "+fa) || !strings.Contains(cmdLine, "-ctk "+kv) || !strings.Contains(cmdLine, "-ctv "+kv) {
				t.Fatalf("done item %d invalid: %+v", it.Index, it)
			}
			seenDone[fa+"|"+kv] = true
			if bestIdx < 0 || sweepSmokeBetter(it.Metrics, final.Items[bestIdx].Metrics) {
				bestIdx = i
			}
		case SweepItemExcluded:
			if fa != "off" || kv != "q8_0" || it.Reason != SweepExcludeInvalidCombo {
				t.Fatalf("excluded item %d mismatch: %+v", it.Index, it)
			}
			excludedMatched = true
		default:
			t.Fatalf("unexpected item %d status=%s err=%#v", it.Index, it.Status, it.Error)
		}
	}
	for _, k := range []string{"on|f16", "on|q8_0", "off|f16"} {
		if !seenDone[k] {
			t.Fatalf("missing completed combo %q in %+v", k, seenDone)
		}
	}
	if !excludedMatched || len(svc.ManagedServices()) != 0 {
		t.Fatalf("excluded=%v leaked services=%+v", excludedMatched, svc.ManagedServices())
	}

	win := final.Items[bestIdx].Request
	presetName := "best-" + final.ID[:8]
	must(t, svc.SaveNodeServicePresetChecked(LocalNodeID, ServicePreset{
		NodeID: LocalNodeID, PresetName: presetName, Model: win.Model, Engine: win.Engine,
		ContextSize: win.ContextSize, GPULayers: win.GPULayers, Threads: win.Threads, ExtraArgs: win.ExtraArgs,
	}, false))
	var readBack *ServicePreset
	for _, p := range svc.RecentNodeServices(LocalNodeID) {
		if p.PresetName == presetName {
			cp := p
			readBack = &cp
			break
		}
	}
	if readBack == nil || readBack.Model != win.Model || readBack.Engine != win.Engine || readBack.ContextSize != win.ContextSize || !slices.Equal(readBack.ExtraArgs, win.ExtraArgs) {
		t.Fatalf("read-back preset mismatch: got=%+v want=%+v", readBack, win)
	}
}

func sweepSmokeBetter(a, b *ReportCompareMetrics) bool {
	val := func(p *float64) float64 {
		if p == nil {
			return 0
		}
		return *p
	}
	var aR, bR, aT, bT float64
	if a != nil {
		aR, aT = val(a.Rate), val(a.OutputTokensPerSecond)
	}
	if b != nil {
		bR, bT = val(b.Rate), val(b.OutputTokensPerSecond)
	}
	if aR != bR {
		return aR > bR
	}
	return aT > bT
}
