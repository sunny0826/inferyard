package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noopExec(context.Context, string, ...string) (inferyard.Execution, error) {
	return inferyard.Execution{}, nil
}

func TestRegistryScanIncompleteSeparatesUnknownFromEmpty(t *testing.T) {
	s := testService(t, noopExec)
	local := func(assets AssetsState) bool {
		s.mu.Lock()
		s.assets, s.device = assets, DeviceResponse{}
		s.mu.Unlock()
		return s.buildRegistryFromData(s.registry()).ScanIncomplete
	}
	if !local(AssetsState{}) || !local(AssetsState{AssetsError: Err("cli_outdated")}) || local(AssetsState{Parsed: &inferyard.AssetScan{}}) {
		t.Fatal("local ScanIncomplete state mismatch")
	}
	cached := json.RawMessage(`{"definition":"asset-scan.v1","models":[],"engines":[],"model_requests_sent":0}`)
	_, err := inferyard.ParseAssetScan(cached)
	must(t, err)
	if !ProjectNodeRegistry(NodeSnapshot{}).ScanIncomplete ||
		ProjectNodeRegistry(NodeSnapshot{AssetsSnapshot: AssetsState{Parsed: &inferyard.AssetScan{}}}).ScanIncomplete ||
		ProjectNodeRegistry(NodeSnapshot{AssetsSnapshot: AssetsState{Snapshot: cached}}).ScanIncomplete ||
		!ProjectNodeRegistry(NodeSnapshot{AssetsSnapshot: AssetsState{Snapshot: cached, AssetsError: Err("remote_rpc_failed")}}).ScanIncomplete {
		t.Fatal("remote ScanIncomplete state mismatch")
	}
}

func TestRegistryDownloadBackfillSkipsSecondarySplitGGUFShards(t *testing.T) {
	s, ws := testService(t, noopExec), t.TempDir()
	configureTestService(s, ws, "")
	outDir := filepath.Join(ws, "models", "qwen4-35b-a3b-ud-q6kxl")
	shard1 := filepath.Join(outDir, "Qwen4-35B-A3B-UD-Q6_K_XL-00001-of-00002.gguf")
	mustWriteFile(t, shard1, []byte("12345"), 0o644)
	mustWriteFile(t, filepath.Join(outDir, "Qwen4-35B-A3B-UD-Q6_K_XL-00002-of-00002.gguf"), []byte("6789012"), 0o644)
	canonShard1, err := canonical(shard1)
	must(t, err)

	s.mu.Lock()
	s.downloads = []*downloadEntry{{Task: DownloadTask{TaskId: "dl-1", Kind: "model", State: "done", OutDir: outDir}}}
	s.assets = AssetsState{Parsed: &inferyard.AssetScan{Models: []inferyard.ScannedModel{{Path: canonShard1, Format: "gguf", SizeBytes: ptr(int64(12)), Available: true}}}}
	s.mu.Unlock()
	if reg := s.Registry(); len(reg.Models) != 1 || reg.Models[0].Path != canonShard1 {
		t.Fatalf("scanned + backfill models = %+v, want %q", reg.Models, canonShard1)
	}

	s.mu.Lock()
	s.assets = AssetsState{}
	s.mu.Unlock()
	if reg := s.Registry(); len(reg.Models) != 1 || reg.Models[0].Path != canonShard1 || reg.Models[0].SizeBytes == nil || *reg.Models[0].SizeBytes != 12 {
		t.Fatalf("backfill-only models = %+v, want %q size=12", reg.Models, canonShard1)
	}
}

func TestRegistryDropsBareBinaryAlreadyCoveredByInstallation(t *testing.T) {
	s, ws := testService(t, noopExec), t.TempDir()
	engBin := filepath.Join(ws, "engines", "fake-llama", "llama-server")
	mustWriteFile(t, engBin, []byte("#!/bin/sh\n"), 0o755)
	instPath := filepath.Join(ws, "engine-installations", "llama-cpp-fake-llama.json")
	mustWriteJSON(t, instPath, map[string]any{"family": "llama-cpp", "version": "b9000", "executable": engBin}, 0o644)
	canonBin, err := canonical(engBin)
	must(t, err)

	if got := dropInstalledBareBinaries([]registryEntry{{path: canonBin, source: "engines"}}, []string{instPath}); len(got) != 0 {
		t.Fatalf("bare binary duplicating installation survived: %+v", got)
	}
	if caseAlias := strings.ToUpper(canonBin); func() bool { _, e := os.Stat(caseAlias); return e == nil }() {
		if got := dropInstalledBareBinaries([]registryEntry{{path: caseAlias}}, []string{instPath}); len(got) != 0 {
			t.Fatalf("case-aliased bare binary survived: %+v", got)
		}
	}
	if got := dropInstalledBareBinaries([]registryEntry{{path: canonBin, source: "engines", receipt: canonBin + "/runtime-receipt.json"}}, []string{instPath}); len(got) != 1 {
		t.Fatalf("receipted binary was dropped: %+v", got)
	}

	other := filepath.Join(ws, "engines", "other", "llama-server")
	mustWriteFile(t, other, []byte("#!/bin/sh\n"), 0o755)
	canonOther, err := canonical(other)
	must(t, err)
	if got := dropInstalledBareBinaries([]registryEntry{{path: canonOther}}, []string{instPath}); len(got) != 1 {
		t.Fatalf("unrelated binary was dropped: %+v", got)
	}
	canonInst, err := canonical(instPath)
	must(t, err)
	if entries := installationEntries([]string{instPath}); len(entries) != 1 || entries[0].installation != canonInst || entries[0].modified.IsZero() {
		t.Fatalf("installation entry = %+v", entries)
	}

	must(t, os.RemoveAll(filepath.Dir(other)))
	s.setRegistryRoots(func(string) []string { return []string{filepath.Join(ws, "engines")} })
	configureTestService(s, ws, "", instPath)
	s.mu.Lock()
	s.assets = AssetsState{Parsed: &inferyard.AssetScan{}}
	s.mu.Unlock()
	if reg := s.Registry(); len(reg.Engines) != 1 || reg.Engines[0].Kind != "local_installation" {
		t.Fatalf("engines = %+v, want single local_installation", reg.Engines)
	}
}

func TestSweepPlannersUseVerifiedEngineCheckVersionForQwen4(t *testing.T) {
	s, ws := testService(t, noopExec), t.TempDir()
	engBin := filepath.Join(ws, "engines", "custom", "llama-server")
	modelPath := filepath.Join(ws, "models", "qwen4", "Qwen4-35B-A3B-Q4_K_M.gguf")
	mustWriteFile(t, engBin, []byte("#!/bin/sh\n"), 0o755)
	mustWriteFile(t, modelPath, []byte("gguf"), 0o644)
	canonBin, err := canonical(engBin)
	must(t, err)
	canonModel, err := canonical(modelPath)
	must(t, err)

	s.setRegistryRoots(func(string) []string { return []string{filepath.Join(ws, "engines")} })
	configureTestService(s, ws, "")
	s.mu.Lock()
	s.assets = AssetsState{Parsed: &inferyard.AssetScan{Models: []inferyard.ScannedModel{{
		Path: canonModel, Format: "gguf", SizeBytes: ptr(int64(4)), Architecture: ptr("qwen4exp"), Available: true,
	}}}}
	s.mu.Unlock()
	setCheckRelease := func(rel string) {
		s.checkMu.Lock()
		s.checks[canonBin] = engineCheckEntry{verified: true, result: EngineEligibility{State: EngineCheckEligible, Family: "llama-cpp", Release: rel}}
		s.checkMu.Unlock()
	}
	setCheckRelease("b12973-59b716523")

	reg := s.Registry()
	if len(reg.Engines) != 1 || len(reg.Models) != 1 {
		t.Fatalf("unexpected registry: %+v", reg)
	}
	engName, modelName := reg.Engines[0].Name, reg.Models[0].Name
	gridReq := SweepPlanRequest{
		Base: StandaloneStartRequest{Model: modelName, Engine: engName, ContextSize: 8192},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}},
	}
	comboReq := SweepComboRequest{
		Engines: []string{engName}, Models: []string{modelName}, ContextSize: 8192, PromoteK: 1,
		Round2Axes: []SweepFamilyAxes{{Family: "llama-cpp", Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}}},
	}

	if plan, err := s.PlanSweepOn(LocalNodeID, gridReq); err != nil || len(plan.Items) != 1 || plan.Items[0].Status != SweepItemPending {
		t.Fatalf("PlanSweepOn = %+v err=%v", plan, err)
	}
	if combo, err := s.PlanSweepCombosOn(LocalNodeID, comboReq); err != nil || len(combo.Items) != 1 || combo.Items[0].Status != SweepItemPending {
		t.Fatalf("PlanSweepCombosOn = %+v err=%v", combo, err)
	}

	setCheckRelease("prism-b12232-f702476")
	if plan, err := s.PlanSweepOn(LocalNodeID, gridReq); err != nil || len(plan.Items) != 1 || plan.Items[0].Reason != SweepExcludeIncompatible {
		t.Fatalf("PlanSweepOn (negative) = %+v err=%v", plan, err)
	}
	if _, err := s.PlanSweepCombosOn(LocalNodeID, comboReq); err == nil || err.Code != "sweep_nothing_to_run" {
		t.Fatalf("PlanSweepCombosOn (negative) err = %v", err)
	}
}
