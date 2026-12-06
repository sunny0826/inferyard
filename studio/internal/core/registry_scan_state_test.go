package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/studio/internal/inferyard"
)

func TestRegistryScanIncompleteSeparatesUnknownFromEmpty(t *testing.T) {
	s := testService(t, func(context.Context, string, ...string) (inferyard.Execution, error) {
		return inferyard.Execution{}, nil
	})
	local := func(assets AssetsState, device DeviceResponse) bool {
		s.mu.Lock()
		s.assets, s.device = assets, device
		s.mu.Unlock()
		return s.buildRegistryFromData(s.registry()).ScanIncomplete
	}
	if !local(AssetsState{}, DeviceResponse{}) {
		t.Fatal("local registry before any scan must be incomplete")
	}
	if !local(AssetsState{AssetsError: Err("cli_outdated")}, DeviceResponse{}) {
		t.Fatal("local registry during cli_outdated without a snapshot must be incomplete")
	}
	if local(AssetsState{Parsed: &inferyard.AssetScan{}}, DeviceResponse{}) {
		t.Fatal("successful empty local scan must be complete")
	}

	if !ProjectNodeRegistry(NodeSnapshot{}).ScanIncomplete {
		t.Fatal("remote node without a scan must be incomplete")
	}
	if ProjectNodeRegistry(NodeSnapshot{AssetsSnapshot: AssetsState{Parsed: &inferyard.AssetScan{}}}).ScanIncomplete {
		t.Fatal("remote node with an empty scan must be complete")
	}
	cached := json.RawMessage(`{"definition":"asset-scan.v1","models":[],"engines":[],"model_requests_sent":0}`)
	if _, err := inferyard.ParseAssetScan(cached); err != nil {
		t.Fatalf("fixture snapshot must parse: %v", err)
	}
	if ProjectNodeRegistry(NodeSnapshot{AssetsSnapshot: AssetsState{Snapshot: cached}}).ScanIncomplete {
		t.Fatal("remote node with a cached successful scan must be complete")
	}
	if !ProjectNodeRegistry(NodeSnapshot{AssetsSnapshot: AssetsState{Snapshot: cached, AssetsError: Err("remote_rpc_failed")}}).ScanIncomplete {
		t.Fatal("remote node whose latest refresh failed must be incomplete")
	}
}

func TestRegistryDownloadBackfillSkipsSecondarySplitGGUFShards(t *testing.T) {
	s := testService(t, func(context.Context, string, ...string) (inferyard.Execution, error) {
		return inferyard.Execution{}, nil
	})
	ws := t.TempDir()
	s.mu.Lock()
	s.settings.WorkspaceRoot = ptr(ws)
	s.mu.Unlock()
	modelsRoot := filepath.Join(ws, "models")
	outDir := filepath.Join(modelsRoot, "qwen4-35b-a3b-ud-q6kxl")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shard1 := filepath.Join(outDir, "Qwen4-35B-A3B-UD-Q6_K_XL-00001-of-00002.gguf")
	shard2 := filepath.Join(outDir, "Qwen4-35B-A3B-UD-Q6_K_XL-00002-of-00002.gguf")
	if err := os.WriteFile(shard1, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shard2, []byte("6789012"), 0o644); err != nil {
		t.Fatal(err)
	}
	canonShard1, err := canonical(shard1)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.downloads = []*downloadEntry{{
		Task: DownloadTask{TaskId: "dl-1", Kind: "model", State: "done", OutDir: outDir},
	}}
	// Case 1: asset_scan already merged both shards under shard 1.
	totalSize := int64(12)
	s.assets = AssetsState{
		Parsed: &inferyard.AssetScan{
			Models: []inferyard.ScannedModel{{
				Path:      canonShard1,
				Format:    "gguf",
				SizeBytes: &totalSize,
				Available: true,
			}},
		},
	}
	s.mu.Unlock()

	reg := s.Registry()
	if len(reg.Models) != 1 || reg.Models[0].Path != canonShard1 {
		t.Fatalf("scanned + download backfill models = %+v, want only shard 1 %q", reg.Models, canonShard1)
	}

	// Case 2: download backfill before asset_scan refreshes.
	s.mu.Lock()
	s.assets = AssetsState{}
	s.mu.Unlock()

	reg = s.Registry()
	if len(reg.Models) != 1 || reg.Models[0].Path != canonShard1 {
		t.Fatalf("backfill-only models = %+v, want only shard 1 %q", reg.Models, canonShard1)
	}
	if reg.Models[0].SizeBytes == nil || *reg.Models[0].SizeBytes != 12 {
		t.Fatalf("backfill-only shard size = %v, want 12", reg.Models[0].SizeBytes)
	}
}

func TestRegistryDropsBareBinaryAlreadyCoveredByInstallation(t *testing.T) {
	s := testService(t, func(context.Context, string, ...string) (inferyard.Execution, error) {
		return inferyard.Execution{}, nil
	})
	ws := t.TempDir()
	engDir := filepath.Join(ws, "engines", "fake-llama")
	if err := os.MkdirAll(engDir, 0o755); err != nil {
		t.Fatal(err)
	}
	engBin := filepath.Join(engDir, "llama-server")
	if err := os.WriteFile(engBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	instPath := filepath.Join(ws, "engine-installations", "llama-cpp-fake-llama.json")
	if err := os.MkdirAll(filepath.Dir(instPath), 0o755); err != nil {
		t.Fatal(err)
	}
	decl, _ := json.Marshal(map[string]any{
		"family": "llama-cpp", "version": "b9000", "executable": engBin,
	})
	if err := os.WriteFile(instPath, decl, 0o644); err != nil {
		t.Fatal(err)
	}
	canonBin, err := canonical(engBin)
	if err != nil {
		t.Fatal(err)
	}

	// The bare binary alone is a receipt-less scan entry.
	bare := []registryEntry{{path: canonBin, source: "engines"}}
	if got := dropInstalledBareBinaries(bare, []string{instPath}); len(got) != 0 {
		t.Fatalf("bare binary duplicating an installation survived: %+v", got)
	}
	caseAlias := strings.ToUpper(canonBin)
	if _, err := os.Stat(caseAlias); err == nil {
		if got := dropInstalledBareBinaries([]registryEntry{{path: caseAlias}}, []string{instPath}); len(got) != 0 {
			t.Fatalf("case-aliased bare binary duplicating an installation survived: %+v", got)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	// A binary with a managed receipt, or one no installation declares, is kept.
	receipted := []registryEntry{{path: canonBin, source: "engines", receipt: canonBin + "/runtime-receipt.json"}}
	if got := dropInstalledBareBinaries(receipted, []string{instPath}); len(got) != 1 {
		t.Fatalf("receipted binary was dropped: %+v", got)
	}
	other := filepath.Join(ws, "engines", "other", "llama-server")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	canonOther, err := canonical(other)
	if err != nil {
		t.Fatal(err)
	}
	if got := dropInstalledBareBinaries([]registryEntry{{path: canonOther}}, []string{instPath}); len(got) != 1 {
		t.Fatalf("unrelated binary was dropped: %+v", got)
	}

	// installation entries carry an observed modification time so they sort with scanned binaries.
	entries := installationEntries([]string{instPath})
	canonInst, err := canonical(instPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].installation != canonInst || entries[0].modified.IsZero() {
		t.Fatalf("installation entry = %+v, want canonical path with observed modified time", entries)
	}

	// End to end: the registry keeps only the authoritative local_installation entry.
	if err := os.RemoveAll(filepath.Dir(other)); err != nil {
		t.Fatal(err)
	}
	s.registryRoots = func(string) []string { return []string{filepath.Join(ws, "engines")} }
	s.mu.Lock()
	s.settings.WorkspaceRoot = ptr(ws)
	s.settings.EngineInstallations = []string{instPath}
	s.assets = AssetsState{Parsed: &inferyard.AssetScan{}}
	s.mu.Unlock()

	reg := s.Registry()
	if len(reg.Engines) != 1 {
		t.Fatalf("engines = %+v, want only the local_installation entry", reg.Engines)
	}
	if reg.Engines[0].Kind != "local_installation" {
		t.Fatalf("engine kind = %q, want local_installation", reg.Engines[0].Kind)
	}
}

func TestSweepPlannersUseVerifiedEngineCheckVersionForQwen4(t *testing.T) {
	s := testService(t, func(context.Context, string, ...string) (inferyard.Execution, error) {
		return inferyard.Execution{}, nil
	})
	ws := t.TempDir()
	engDir := filepath.Join(ws, "engines", "custom")
	modelDir := filepath.Join(ws, "models", "qwen4")
	if err := os.MkdirAll(engDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	engBin := filepath.Join(engDir, "llama-server")
	if err := os.WriteFile(engBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(modelDir, "Qwen4-35B-A3B-Q4_K_M.gguf")
	if err := os.WriteFile(modelPath, []byte("gguf"), 0o644); err != nil {
		t.Fatal(err)
	}
	canonBin, err := canonical(engBin)
	if err != nil {
		t.Fatal(err)
	}
	canonModel, err := canonical(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	size := int64(4)
	arch := "qwen4exp"
	s.registryRoots = func(string) []string { return []string{filepath.Join(ws, "engines")} }
	s.mu.Lock()
	s.settings.WorkspaceRoot = ptr(ws)
	s.assets = AssetsState{
		Parsed: &inferyard.AssetScan{
			Models: []inferyard.ScannedModel{{
				Path:         canonModel,
				Format:       "gguf",
				SizeBytes:    &size,
				Architecture: &arch,
				Available:    true,
			}},
		},
	}
	s.mu.Unlock()
	s.checkMu.Lock()
	s.checks[canonBin] = engineCheckEntry{
		verified: true,
		result:   EngineEligibility{State: EngineCheckEligible, Family: "llama-cpp", Release: "b12973-59b716523"},
	}
	s.checkMu.Unlock()

	reg := s.Registry()
	if len(reg.Engines) != 1 || len(reg.Models) != 1 {
		t.Fatalf("unexpected registry: engines=%+v models=%+v", reg.Engines, reg.Models)
	}
	engName, modelName := reg.Engines[0].Name, reg.Models[0].Name

	plan, apiErr := s.PlanSweepOn(LocalNodeID, SweepPlanRequest{
		Base: StandaloneStartRequest{Model: modelName, Engine: engName, ContextSize: 8192},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}},
	})
	if apiErr != nil {
		t.Fatalf("PlanSweepOn failed: %v", apiErr)
	}
	if len(plan.Items) != 1 || plan.Items[0].Status != SweepItemPending {
		t.Fatalf("PlanSweepOn items = %+v, want 1 pending item", plan.Items)
	}

	comboReq := SweepComboRequest{
		Engines:     []string{engName},
		Models:      []string{modelName},
		ContextSize: 8192,
		PromoteK:    1,
		Round2Axes:  []SweepFamilyAxes{{Family: "llama-cpp", Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}}}},
	}
	comboPlan, apiErr := s.PlanSweepCombosOn(LocalNodeID, comboReq)
	if apiErr != nil {
		t.Fatalf("PlanSweepCombosOn failed: %v", apiErr)
	}
	if len(comboPlan.Items) != 1 || comboPlan.Items[0].Status != SweepItemPending {
		t.Fatalf("PlanSweepCombosOn items = %+v, want 1 pending item", comboPlan.Items)
	}

	// Negative control: verified older PrismML release must be excluded by both planners.
	s.checkMu.Lock()
	s.checks[canonBin] = engineCheckEntry{
		verified: true,
		result:   EngineEligibility{State: EngineCheckEligible, Family: "llama-cpp", Release: "prism-b12232-f702476"},
	}
	s.checkMu.Unlock()

	plan, apiErr = s.PlanSweepOn(LocalNodeID, SweepPlanRequest{
		Base: StandaloneStartRequest{Model: modelName, Engine: engName, ContextSize: 8192},
		Axes: []SweepAxis{{Field: RunParamThreads, Values: []string{"4"}}},
	})
	if apiErr != nil {
		t.Fatalf("PlanSweepOn (negative) failed: %v", apiErr)
	}
	if len(plan.Items) != 1 || plan.Items[0].Reason != SweepExcludeIncompatible {
		t.Fatalf("PlanSweepOn (negative) items = %+v, want format_incompatible", plan.Items)
	}
	if _, apiErr := s.PlanSweepCombosOn(LocalNodeID, comboReq); apiErr == nil || apiErr.Code != "sweep_nothing_to_run" {
		t.Fatalf("PlanSweepCombosOn (negative) err = %v, want sweep_nothing_to_run", apiErr)
	}
}
