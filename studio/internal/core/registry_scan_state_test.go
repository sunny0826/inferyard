package core

import (
	"context"
	"encoding/json"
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
