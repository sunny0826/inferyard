package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type sweepHardwareKey struct {
	Memory int64
	GPUs   []string
}

// hardwareKeyOf keeps only the fields that change a sweep's outcome: GPU models, their VRAM and total memory.
func hardwareKeyOf(raw json.RawMessage) (sweepHardwareKey, bool) {
	var doc struct {
		MemoryTotalBytes int64 `json:"memory_total_bytes"`
		GPU              struct {
			Devices []struct {
				Name             string `json:"name"`
				MemoryTotalBytes int64  `json:"memory_total_bytes"`
			} `json:"devices"`
		} `json:"gpu"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return sweepHardwareKey{}, false
	}
	key := sweepHardwareKey{Memory: doc.MemoryTotalBytes}
	for _, d := range doc.GPU.Devices {
		key.GPUs = append(key.GPUs, fmt.Sprintf("%s|%d", strings.TrimSpace(d.Name), d.MemoryTotalBytes))
	}
	slices.Sort(key.GPUs)
	return key, true
}

// SweepHardwareStale reports whether the node's GPU, VRAM, memory or engine versions differ from the batch snapshot.
// An unknown current snapshot is not treated as a change.
func SweepHardwareStale(rec SweepRecord, currentDevice json.RawMessage, engineVersions map[string]string) bool {
	cur := extractHardware(currentDevice)
	if cur == nil {
		return false
	}
	then, okThen := hardwareKeyOf(rec.Hardware.Hardware)
	now, okNow := hardwareKeyOf(cur)
	if !okThen || !okNow {
		return false
	}
	if then.Memory != now.Memory || !slices.Equal(then.GPUs, now.GPUs) {
		return true
	}
	want := rec.Hardware.EngineVersions
	if v := rec.Hardware.EngineVersion; v != "" {
		want = map[string]string{rec.Base.Engine: v}
	}
	for name, v := range want {
		if got, ok := engineVersions[name]; !ok || got != v {
			return true
		}
	}
	return false
}

// SweepHardwareStale compares a batch with the node's latest known hardware and installed engines.
func (s *Service) SweepHardwareStale(rec SweepRecord) bool {
	var device json.RawMessage
	var engines []EngineAsset
	if isLocalNode(rec.NodeID) {
		device, engines = s.Device().Snapshot, s.Registry().Engines
	} else {
		snap, apiErr := s.Node(rec.NodeID)
		if apiErr != nil {
			return false
		}
		reg, _, _ := projectNodeRegistry(snap)
		device, engines = snap.DeviceSnapshot.Snapshot, reg.Engines
	}
	versions := map[string]string{}
	for _, e := range engines {
		versions[e.Name] = e.Version
	}
	return SweepHardwareStale(rec, device, versions)
}
