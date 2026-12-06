package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	bytesPerGiB                     = 1024.0 * 1024.0 * 1024.0
	defaultRuntimeMemSampleInterval = 4 * time.Second
	runtimeMemCommandTimeout        = 2 * time.Second
	kibPerGiB                       = 1024.0 * 1024.0
)

var sampleProcessTreeRSSFunc = defaultSampleProcessTreeRSSGB

type ServiceMemoryBudget struct {
	TotalGB     float64 `json:"total_gb"`
	AvailableGB float64 `json:"available_gb"`
	UsedGB      float64 `json:"used_gb"`
	EstimatedGB float64 `json:"estimated_gb"`
	RemainingGB float64 `json:"remaining_gb"`
	Enough      bool    `json:"enough"`
	Known       bool    `json:"known"`
}

type hardwareMemoryInfo struct {
	TotalGB, AvailableGB, CapGB, SnapshotFreeGB float64
	HasSnapshotFree, Unified, UsingHostPool     bool
	Known                                       bool
}

func roundMemoryGB(v float64) float64 {
	if v <= 0 {
		return 0
	}
	return math.Round(v*100) / 100
}

func isCPUOnlyGPULayers(gpuLayers *int) bool { return gpuLayers != nil && *gpuLayers == 0 }

func serviceUsesMemoryPool(hw hardwareMemoryInfo, svcGPULayers *int) bool {
	return hw.Unified || isCPUOnlyGPULayers(svcGPULayers) == hw.UsingHostPool
}

func parseMemoryTimestamp(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts, true
	}
	ts, err := time.Parse(time.RFC3339, trimmed)
	return ts, err == nil
}

func serviceReflectedInSnapshot(startedAt string, capturedAt *string) bool {
	if capturedAt == nil {
		return false
	}
	capTime, okCap := parseMemoryTimestamp(*capturedAt)
	startTime, okStart := parseMemoryTimestamp(startedAt)
	return okCap && okStart && !startTime.After(capTime)
}

func parseHardwareMemoryBudget(snapshot json.RawMessage, forceHostMemory bool) hardwareMemoryInfo {
	trimmed := bytes.TrimSpace(snapshot)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return hardwareMemoryInfo{}
	}
	var doc struct {
		Hardware struct {
			AppleSilicon         bool   `json:"apple_silicon"`
			MemoryTotalBytes     *int64 `json:"memory_total_bytes"`
			MemoryAvailableBytes *int64 `json:"memory_available_bytes"`
			GPU                  struct {
				Devices []struct {
					MemoryKind       string `json:"memory_kind"`
					MemoryTotalBytes *int64 `json:"memory_total_bytes"`
					MemoryFreeBytes  *int64 `json:"memory_free_bytes"`
				} `json:"devices"`
			} `json:"gpu"`
		} `json:"hardware"`
	}
	if json.Unmarshal(trimmed, &doc) != nil {
		return hardwareMemoryInfo{}
	}

	var discreteVRAMBytes, discreteFreeBytes int64
	hasDiscreteFree := false
	if !doc.Hardware.AppleSilicon {
		for _, dev := range doc.Hardware.GPU.Devices {
			if dev.MemoryKind == "shared_host" {
				continue
			}
			if dev.MemoryTotalBytes != nil && *dev.MemoryTotalBytes > 0 {
				discreteVRAMBytes += *dev.MemoryTotalBytes
			}
			if dev.MemoryFreeBytes != nil && *dev.MemoryFreeBytes >= 0 {
				discreteFreeBytes += *dev.MemoryFreeBytes
				hasDiscreteFree = true
			}
		}
	}
	build := func(totalBytes, freeBytes int64, hasFree bool, capRatio float64, unified, hostPool bool) hardwareMemoryInfo {
		total := float64(totalBytes) / bytesPerGiB
		capGB := total * capRatio
		avail, snapFree := capGB, 0.0
		if hasFree {
			snapFree = float64(freeBytes) / bytesPerGiB
			avail = min(avail, snapFree)
		}
		return hardwareMemoryInfo{
			TotalGB: roundMemoryGB(total), AvailableGB: roundMemoryGB(avail), CapGB: roundMemoryGB(capGB),
			SnapshotFreeGB: roundMemoryGB(snapFree), HasSnapshotFree: hasFree, Unified: unified, UsingHostPool: hostPool, Known: true,
		}
	}
	hasDiscreteGPU := !doc.Hardware.AppleSilicon && discreteVRAMBytes > 0
	if hasDiscreteGPU && !forceHostMemory {
		return build(discreteVRAMBytes, discreteFreeBytes, hasDiscreteFree, 0.90, false, false)
	}
	if doc.Hardware.MemoryTotalBytes != nil && *doc.Hardware.MemoryTotalBytes > 0 {
		var freeBytes int64
		hasFree := doc.Hardware.MemoryAvailableBytes != nil && *doc.Hardware.MemoryAvailableBytes >= 0
		if hasFree {
			freeBytes = *doc.Hardware.MemoryAvailableBytes
		}
		return build(*doc.Hardware.MemoryTotalBytes, freeBytes, hasFree, 0.75, !hasDiscreteGPU, true)
	}
	if doc.Hardware.MemoryAvailableBytes != nil && *doc.Hardware.MemoryAvailableBytes > 0 {
		return build(*doc.Hardware.MemoryAvailableBytes, *doc.Hardware.MemoryAvailableBytes, true, 1.0, !hasDiscreteGPU, true)
	}
	return hardwareMemoryInfo{}
}

func EstimateModelWeightsAndKVGB(sizeBytes, contextSize int64, kvFactor float64) (weightsGB, kvGB, totalGB float64, ok bool) {
	if sizeBytes <= 0 {
		return 0, 0, 0, false
	}
	modelGB := float64(sizeBytes) / bytesPerGiB
	if contextSize <= 0 {
		contextSize = 4096
	}
	if kvFactor <= 0 {
		kvFactor = 1.0
	}
	weights := roundMemoryGB(modelGB * 1.15)
	kv := roundMemoryGB((float64(contextSize) / 8192.0) * max(modelGB*0.08, 0.25) * kvFactor)
	return weights, kv, roundMemoryGB(max(0.1, weights+kv)), true
}

func ExtraArgsKVFactor(family string, extraArgs []string) float64 {
	readFlag := func(names ...string) string {
		val := ""
		for i := 0; i < len(extraArgs); i++ {
			tok := extraArgs[i]
			for _, n := range names {
				if tok == n && i+1 < len(extraArgs) {
					val = extraArgs[i+1]
					i++
					break
				}
				if after, ok := strings.CutPrefix(tok, n+"="); ok {
					val = after
					break
				}
			}
		}
		return strings.TrimSpace(val)
	}
	switch strings.TrimSpace(family) {
	case "", "llama-cpp":
		factorFor := func(t string) float64 {
			switch strings.ToLower(t) {
			case "q8_0":
				return 0.55
			case "q4_0", "q4_1", "iq4_nl":
				return 0.32
			default:
				return 1.0
			}
		}
		factor := (factorFor(readFlag("-ctk", "--cache-type-k")) + factorFor(readFlag("-ctv", "--cache-type-v"))) / 2.0
		if np, err := strconv.Atoi(readFlag("-np", "--parallel")); err == nil && np > 1 {
			factor *= 1.0 + min(float64(np-1), 7.0)*0.22
		}
		return factor
	case "vllm":
		if slices.Contains(vllmFP8CacheDtypes, strings.ToLower(readFlag("--kv-cache-dtype"))) {
			return 0.55
		}
	}
	return 1.0
}

func estimateModelMemoryGB(sizeBytes, contextSize int64) (float64, bool) {
	_, _, total, ok := EstimateModelWeightsAndKVGB(sizeBytes, contextSize, 1.0)
	return total, ok
}

func (m ModelAsset) EffectiveMemoryBytes() *int64 {
	if m.ResidentBytes != nil && *m.ResidentBytes > 0 {
		return m.ResidentBytes
	}
	return m.SizeBytes
}

func modelSizeBytesFromRegistry(reg registryData, model string) (int64, bool) {
	target := strings.TrimSpace(model)
	if target == "" {
		return 0, false
	}
	normTarget := normalizedPath(target)
	for _, entry := range reg.models {
		if entry.model.Name == target || entry.path == target || (normTarget != "" && normalizedPath(entry.path) == normTarget) {
			if memBytes := entry.model.EffectiveMemoryBytes(); memBytes != nil && *memBytes > 0 {
				return *memBytes, true
			}
			return 0, false
		}
	}
	return 0, false
}

func effectiveAvailableMemoryGB(hw hardwareMemoryInfo, reflectedUsedGB, excludedReflectedGB float64) float64 {
	if !hw.Known {
		return 0
	}
	avail := hw.CapGB
	if hw.HasSnapshotFree {
		avail = min(avail, hw.SnapshotFreeGB+reflectedUsedGB+excludedReflectedGB)
	}
	return roundMemoryGB(avail)
}

func (s *Service) activeServicesMemoryForPoolLocked(reg registryData, hw hardwareMemoryInfo, excludeServiceID string, capturedAt *string) (usedGB, reflectedUsedGB, excludedReflectedGB float64) {
	seen := map[*engineEntry]bool{}
	entryUsage := func(e *engineEntry) float64 {
		if e.state.EstimatedMemoryGB > 0 {
			return e.state.EstimatedMemoryGB
		}
		if sizeBytes, ok := modelSizeBytesFromRegistry(reg, cmp.Or(e.state.ModelName, e.state.Model)); ok {
			if est, ok := estimateModelMemoryGB(sizeBytes, e.state.ContextSize); ok {
				return est
			}
		}
		return 0
	}
	accumulate := func(e *engineEntry) {
		if e == nil || seen[e] {
			return
		}
		seen[e] = true
		if (e.state.State != "starting" && e.state.State != "running") || (hw.Known && !serviceUsesMemoryPool(hw, e.state.GPULayers)) {
			return
		}
		usage := entryUsage(e)
		if usage <= 0 {
			return
		}
		reflected := serviceReflectedInSnapshot(e.state.StartedAt, capturedAt)
		if excludeServiceID != "" && e.state.ServiceID == excludeServiceID {
			if reflected {
				excludedReflectedGB += usage
			}
			return
		}
		usedGB += usage
		if reflected {
			reflectedUsedGB += usage
		}
	}
	for _, e := range s.services {
		accumulate(e)
	}
	accumulate(s.engine)
	for id, prep := range s.preparingServices {
		if (excludeServiceID != "" && id == excludeServiceID) || (hw.Known && !serviceUsesMemoryPool(hw, prep.gpuLayers)) {
			continue
		}
		if e := s.services[id]; e != nil && (e.state.State == "starting" || e.state.State == "running") {
			continue
		}
		if prep.estimatedMemoryGB > 0 {
			usedGB += prep.estimatedMemoryGB
		}
	}
	return roundMemoryGB(usedGB), roundMemoryGB(reflectedUsedGB), roundMemoryGB(excludedReflectedGB)
}

func (s *Service) CheckServiceMemoryBudget(model, engine string, contextSize int64) ServiceMemoryBudget {
	reg := s.registry()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkServiceMemoryBudgetWithArgsLocked(model, engine, contextSize, nil, nil, reg)
}

func (s *Service) CheckServiceMemoryBudgetForRequest(req StandaloneStartRequest) ServiceMemoryBudget {
	reg := s.registry()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkServiceMemoryBudgetWithArgsLocked(req.Model, req.Engine, req.ContextSize, req.GPULayers, req.ExtraArgs, reg)
}

func engineFamilyFromRegistry(reg registryData, engine string) string {
	target := strings.TrimSpace(engine)
	for _, e := range reg.engines {
		if e.engine.Name == target || e.path == target {
			return e.family
		}
	}
	return "llama-cpp"
}

func (s *Service) checkServiceMemoryBudgetWithArgsLocked(model, engine string, contextSize int64, gpuLayers *int, extraArgs []string, reg registryData) ServiceMemoryBudget {
	model, engine = strings.TrimSpace(model), strings.TrimSpace(engine)
	excludeID := ""
	if model != "" && engine != "" {
		excludeID = ServiceIDFor(model, engine)
	}
	hw := parseHardwareMemoryBudget(s.device.Snapshot, isCPUOnlyGPULayers(gpuLayers))
	used, reflectedUsed, excludedReflected := s.activeServicesMemoryForPoolLocked(reg, hw, excludeID, s.device.CapturedAt)
	availGB := effectiveAvailableMemoryGB(hw, reflectedUsed, excludedReflected)
	var est float64
	var estKnown bool
	if sizeBytes, ok := modelSizeBytesFromRegistry(reg, model); ok {
		_, _, est, estKnown = EstimateModelWeightsAndKVGB(sizeBytes, contextSize, ExtraArgsKVFactor(engineFamilyFromRegistry(reg, engine), extraArgs))
	}
	remaining := roundMemoryGB(max(0, availGB-used))
	known := hw.Known && estKnown
	return ServiceMemoryBudget{
		TotalGB: hw.TotalGB, AvailableGB: availGB, UsedGB: used, EstimatedGB: est,
		RemainingGB: remaining, Enough: !known || est <= remaining+1e-6, Known: known,
	}
}

func ServiceMemoryUsage(state EngineState) (gb float64, measured bool, known bool) {
	if state.RuntimeMemoryGB != nil && *state.RuntimeMemoryGB > 0 {
		return roundMemoryGB(*state.RuntimeMemoryGB), true, true
	}
	if state.EstimatedMemoryGB > 0 {
		return roundMemoryGB(state.EstimatedMemoryGB), false, true
	}
	return 0, false, false
}

func (s *Service) CurrentServiceMemorySummary() ServiceMemoryBudget {
	reg := s.registry()
	s.mu.Lock()
	hw := parseHardwareMemoryBudget(s.device.Snapshot, false)
	used, reflectedUsed, _ := s.activeServicesMemoryForPoolLocked(reg, hw, "", s.device.CapturedAt)
	s.mu.Unlock()
	if !hw.Known {
		return ServiceMemoryBudget{UsedGB: used, Enough: true}
	}
	availGB := effectiveAvailableMemoryGB(hw, reflectedUsed, 0)
	remaining := roundMemoryGB(max(0, availGB-used))
	return ServiceMemoryBudget{TotalGB: hw.TotalGB, AvailableGB: availGB, UsedGB: used, RemainingGB: remaining, Enough: remaining > 0, Known: true}
}

func sampleProcessTreeRSSGB(pids []int) *float64 { return sampleProcessTreeRSSFunc(pids) }

func defaultSampleProcessTreeRSSGB(pids []int) *float64 {
	if runtime.GOOS == "windows" {
		return nil
	}
	clean := uniquePositivePIDs(pids)
	if len(clean) == 0 {
		return nil
	}
	if gb, ok := sampleProcessTreeRSSNativeGB(clean); ok {
		return gb
	}
	parts := make([]string, len(clean))
	for i, pid := range clean {
		parts[i] = strconv.Itoa(pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeMemCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strings.Join(parts, ","))
	var out boundedProcessOutput
	cmd.Stdout = &out
	_ = cmd.Run()
	if ctx.Err() != nil {
		return nil
	}
	return parsePSRSSOutputGB(out.Bytes())
}

func parsePSRSSOutputGB(output []byte) *float64 {
	var totalKB int64
	for _, line := range strings.Split(string(output), "\n") {
		if kb, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64); err == nil && kb > 0 {
			totalKB += kb
		}
	}
	if totalKB <= 0 {
		return nil
	}
	rounded := max(math.Round((float64(totalKB)/kibPerGiB)*100)/100, 0.01)
	return &rounded
}

func uniquePositivePIDs(pids []int) []int {
	if len(pids) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(pids))
	out := make([]int, 0, len(pids))
	for _, pid := range pids {
		if pid > 0 && !seen[pid] {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out
}

func entryProcessPIDsLocked(e *engineEntry) []int {
	if e == nil {
		return nil
	}
	if len(e.pidSnapshot) > 0 {
		return e.pidSnapshot
	}
	if e.state.Pid > 0 {
		return []int{int(e.state.Pid)}
	}
	return nil
}

func (s *Service) maybeSampleRuntimeMemory(e *engineEntry, lastSample *time.Time, force bool) {
	if e == nil || (!force && lastSample != nil && !lastSample.IsZero() && time.Since(*lastSample) < cmp.Or(s.runtimeMemInterval, defaultRuntimeMemSampleInterval)) {
		return
	}
	s.mu.Lock()
	running, pids := e.state.State == "running", entryProcessPIDsLocked(e)
	s.mu.Unlock()
	if !running || len(pids) == 0 {
		return
	}
	sampled := sampleProcessTreeRSSGB(pids)
	if lastSample != nil {
		*lastSample = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.state.State != "running" || equalFloatPtr(e.state.RuntimeMemoryGB, sampled) {
		return
	}
	e.state.RuntimeMemoryGB = sampled
	s.Bus.Publish("services.memory", map[string]any{"services": s.managedServicesLocked(), "engine": clone(e.state)})
}

func equalFloatPtr(a, b *float64) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }
