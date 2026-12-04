package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
