package core

import (
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"sort"
)

type nodeStoreFile struct {
	Version          int          `json:"version"`
	Nodes            []NodeRecord `json:"nodes"`
	LocalDisplayName string       `json:"local_display_name,omitempty"`
}

func loadNodeStore(path string) (map[string]NodeRecord, string, error) {
	out := map[string]NodeRecord{}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return out, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var stored nodeStoreFile
	if json.Unmarshal(raw, &stored) != nil {
		var records []NodeRecord
		if json.Unmarshal(raw, &records) != nil {
			return out, "", nil
		}
		stored = nodeStoreFile{Nodes: records}
	}
	for _, record := range stored.Nodes {
		if !validNodeID(record.NodeID) || record.Transport != NodeTransportMTLS && record.Transport != NodeTransportSSH {
			continue
		}
		if record.DisplayName == "" {
			record.DisplayName = record.Hostname
		}
		out[record.NodeID] = record
	}
	return out, stored.LocalDisplayName, nil
}

func restoreNodeRuntime(record NodeRecord) *RemoteNodeRuntime {
	runtime := &RemoteNodeRuntime{
		NodeID: record.NodeID, CLIUpgrade: CLIUpgradeState{State: CLIUpgradeIdle},
		DeviceSnapshot: DeviceResponse{
			Snapshot: record.CachedDeviceSnapshot, CapturedAt: record.CachedDeviceCapturedAt,
		},
		AssetsSnapshot: AssetsState{
			Snapshot: record.CachedAssetsSnapshot, CapturedAt: record.CachedAssetsCapturedAt,
		},
	}
	if len(record.CachedAssetsSnapshot) != 0 {
		if parsed, err := inferyard.ParseAssetScan(record.CachedAssetsSnapshot); err == nil {
			runtime.AssetsSnapshot.Parsed = &parsed
		}
	}
	return runtime
}

func (m *NodeManager) persistLocked() error {
	records := make([]NodeRecord, 0, len(m.records))
	for _, record := range m.records {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].NodeID < records[j].NodeID })
	raw, err := json.MarshalIndent(nodeStoreFile{
		Version: 1, Nodes: records, LocalDisplayName: m.localDisplayName,
	}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(m.storePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "nodes-*.json")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, m.storePath)
}
