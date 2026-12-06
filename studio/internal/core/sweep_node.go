package core

import (
	"cmp"
	"context"
	goruntime "runtime"
	"slices"
	"strings"
	"time"
)

type sweepCallerKey struct{}

func withSweepCaller(ctx context.Context, sweepID string) context.Context {
	return context.WithValue(ctx, sweepCallerKey{}, sweepID)
}

func (s *Service) nodeSweepGuard(ctx context.Context, nodeID string) *ApiError {
	caller, _ := ctx.Value(sweepCallerKey{}).(string)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeSweep != "" && s.activeSweepNode == nodeID && caller != s.activeSweep {
		return Conflict("sweep_active")
	}
	return nil
}

func isLocalNode(nodeID string) bool { return nodeID == "" || nodeID == LocalNodeID }

func sweepEngineRunnable(family, platform string) bool {
	switch cmp.Or(family, "llama-cpp") {
	case "llama-cpp", "polystrata":
		return platform == "" || slices.Contains([]string{"darwin/arm64", "linux/amd64", "windows/amd64"}, platform)
	}
	return platform == "" || platform == "darwin/arm64"
}

func excludeUnrunnable(items []SweepPlanItem, platform string, familyOf func(SweepPlanItem) string) {
	for i := range items {
		if items[i].Status == SweepItemPending && !sweepEngineRunnable(familyOf(items[i]), platform) {
			items[i].Status, items[i].Reason = SweepItemExcluded, SweepExcludePlatform
		}
	}
}

func remoteSweepBusy(snap NodeSnapshot) ([]string, bool) {
	var busy []string
	for _, svc := range snap.Services {
		if isActiveServiceState(svc.State) {
			busy = append(busy, serviceLabel(svc))
		}
	}
	runs := slices.ContainsFunc(snap.Jobs, func(j RemoteNodeJob) bool { return !terminal(j.Task.State) })
	slices.Sort(busy)
	return slices.Compact(busy), runs
}

func (s *Service) sweepNodeBusy(nodeID string) ([]string, *ApiError) {
	if isLocalNode(nodeID) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.sweepBusyServicesLocked(), nil
	}
	snap, apiErr := s.onlineNode(nodeID)
	if apiErr != nil {
		return nil, apiErr
	}
	busy, _ := remoteSweepBusy(snap)
	return busy, nil
}

func (s *Service) onlineNode(nodeID string) (NodeSnapshot, *ApiError) {
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return NodeSnapshot{}, apiErr
	}
	if !snap.Online {
		return snap, Err("node_offline")
	}
	return snap, nil
}

type sweepPlanSource struct {
	platform string
	engines  []EngineAsset
	models   []ModelAsset
	budget   func(StandaloneStartRequest) ServiceMemoryBudget
}

func (src sweepPlanSource) engine(name string) (EngineAsset, bool) {
	i := slices.IndexFunc(src.engines, func(e EngineAsset) bool { return e.Name == name })
	if i < 0 || name == "" {
		return EngineAsset{}, false
	}
	return src.engines[i], true
}

func (src sweepPlanSource) model(name string) (ModelAsset, bool) {
	i := slices.IndexFunc(src.models, func(m ModelAsset) bool { return m.Name == name })
	if i < 0 || name == "" {
		return ModelAsset{}, false
	}
	return src.models[i], true
}

func (s *Service) sweepPlanSourceFor(nodeID string) (sweepPlanSource, *ApiError) {
	if isLocalNode(nodeID) {
		reg := s.registry()
		src := sweepPlanSource{platform: goruntime.GOOS + "/" + goruntime.GOARCH, budget: func(r StandaloneStartRequest) ServiceMemoryBudget {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.checkServiceMemoryBudgetWithArgsLocked(r.Model, r.Engine, r.ContextSize, r.GPULayers, r.ExtraArgs, reg)
		}}
		for _, e := range reg.engines {
			asset := e.publicEngine()
			asset.Family = s.resolveEngineFamilyFast(&e)
			src.engines = append(src.engines, asset)
		}
		for _, m := range reg.models {
			src.models = append(src.models, m.publicModel())
		}
		return src, nil
	}
	snap, apiErr := s.onlineNode(nodeID)
	if apiErr != nil {
		return sweepPlanSource{}, apiErr
	}
	reg, _, _ := projectNodeRegistry(snap)
	src := sweepPlanSource{platform: snap.Record.Platform, engines: reg.Engines, models: reg.Models}
	src.budget = func(r StandaloneStartRequest) ServiceMemoryBudget {
		return nodeSweepBudget(snap.DeviceSnapshot.Snapshot, snap.Services, src, r)
	}
	return src, nil
}

func nodeSweepBudget(device []byte, services []EngineState, src sweepPlanSource, r StandaloneStartRequest) ServiceMemoryBudget {
	m, okModel := src.model(r.Model)
	e, _ := src.engine(r.Engine)
	cpuOnly := isCPUOnlyGPULayers(r.GPULayers) || ComputeBackendClass(e.Backend) == "cpu"
	hw := parseHardwareMemoryBudget(device, cpuOnly)
	poolAvail := func(hw hardwareMemoryInfo) float64 {
		var freed float64
		for _, svc := range services {
			if (hw.Unified || hw.UsingHostPool) && isActiveServiceState(svc.State) && serviceUsesMemoryPool(hw, svc.GPULayers) {
				gb, _, _ := ServiceMemoryUsage(svc)
				freed += gb
			}
		}
		return effectiveAvailableMemoryGB(hw, freed, 0)
	}
	avail := poolAvail(hw)
	if hw.Known && !hw.Unified && !hw.UsingHostPool && r.GPULayers == nil && isLlamaFamily(e.Family) && !pinsGPULayers(r.ExtraArgs) {
		if host := parseHardwareMemoryBudget(device, true); host.Known {
			avail = roundMemoryGB(avail + poolAvail(host))
		}
	}
	out := ServiceMemoryBudget{TotalGB: hw.TotalGB, AvailableGB: avail, RemainingGB: roundMemoryGB(avail), Enough: true}
	if !okModel || !hw.Known {
		return out
	}
	size := m.EffectiveMemoryBytes()
	if size == nil || *size <= 0 {
		return out
	}
	_, _, est, ok := EstimateModelWeightsAndKVGB(*size, r.ContextSize, ExtraArgsKVFactor(cmp.Or(e.Family, "llama-cpp"), r.ExtraArgs))
	out.EstimatedGB, out.Known, out.Enough = est, ok, !ok || est <= avail+1e-6
	return out
}

const sweepRecentDeviceMaxAge = 10 * time.Second

func buildSweepHardware(hw []byte, capturedAt, osName, arch string, engineNames []string, versions map[string]string) SweepHardware {
	out := SweepHardware{Hardware: hw, CapturedAt: capturedAt, OS: osName, Arch: arch}
	if len(engineNames) == 1 {
		out.EngineVersion = versions[engineNames[0]]
	} else {
		out.EngineVersions = versions
	}
	return out
}

func sweepLocalEngineVersions(reg registryData, engineNames []string) (map[string]string, bool) {
	if len(engineNames) == 0 {
		return nil, false
	}
	versions := make(map[string]string, len(engineNames))
	for _, name := range engineNames {
		engine, ok := findRegistryEntry(reg.engines, name)
		if !ok {
			return nil, false
		}
		versions[name] = engine.engine.Version
	}
	return versions, true
}

func sweepRemoteEngineVersions(snap NodeSnapshot, engineNames []string) (map[string]string, bool) {
	if len(engineNames) == 0 {
		return nil, false
	}
	reg, _, _ := projectNodeRegistry(snap)
	versions := make(map[string]string, len(engineNames))
	for _, name := range engineNames {
		i := slices.IndexFunc(reg.Engines, func(e EngineAsset) bool { return e.Name == name })
		if i < 0 {
			return nil, false
		}
		versions[name] = reg.Engines[i].Version
	}
	return versions, true
}

func recentDeviceSweepHardware(dev DeviceResponse, osName, arch string, engineNames []string, versions map[string]string) (SweepHardware, bool) {
	if dev.Refreshing || dev.LastError != nil || dev.CapturedAt == nil {
		return SweepHardware{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, *dev.CapturedAt)
	if err != nil || time.Since(at) > sweepRecentDeviceMaxAge {
		return SweepHardware{}, false
	}
	hw := extractHardware(dev.Snapshot)
	if hw == nil {
		return SweepHardware{}, false
	}
	return buildSweepHardware(hw, *dev.CapturedAt, osName, arch, engineNames, versions), true
}

func (s *Service) captureSweepHardwareRecentOn(ctx context.Context, nodeID string, engineNames []string) (SweepHardware, *ApiError) {
	if ctx.Err() != nil {
		return SweepHardware{}, sweepContextError(ctx)
	}
	if isLocalNode(nodeID) {
		versions, ok := sweepLocalEngineVersions(s.registry(), engineNames)
		if !ok {
			return SweepHardware{}, Err("not_found")
		}
		s.mu.Lock()
		noBusy := len(s.sweepBusyServicesLocked()) == 0
		s.mu.Unlock()
		if noBusy {
			if out, ok := recentDeviceSweepHardware(s.Device(), goruntime.GOOS, goruntime.GOARCH, engineNames, versions); ok {
				return out, nil
			}
		}
	} else if snap, apiErr := s.onlineNode(nodeID); apiErr == nil {
		if busy, _ := remoteSweepBusy(snap); len(busy) == 0 {
			if versions, ok := sweepRemoteEngineVersions(snap, engineNames); ok {
				osName, arch, _ := strings.Cut(snap.Record.Platform, "/")
				if out, ok := recentDeviceSweepHardware(snap.DeviceSnapshot, osName, arch, engineNames, versions); ok {
					return out, nil
				}
			}
		}
	}
	return s.captureSweepHardwareOn(ctx, nodeID, engineNames, time.Now())
}

func (s *Service) captureSweepHardwareOn(ctx context.Context, nodeID string, engineNames []string, after time.Time) (SweepHardware, *ApiError) {
	if isLocalNode(nodeID) {
		return s.captureSweepHardware(ctx, engineNames, after)
	}
	if ctx.Err() != nil {
		return SweepHardware{}, sweepContextError(ctx)
	}
	device, apiErr := s.RefreshNodeDevice(ctx, nodeID)
	for isRefreshInProgress(apiErr) {
		if !sleepContext(ctx, 200*time.Millisecond) {
			return SweepHardware{}, sweepContextError(ctx)
		}
		device, apiErr = s.RefreshNodeDevice(ctx, nodeID)
	}
	if apiErr != nil {
		return SweepHardware{}, apiErr
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return SweepHardware{}, apiErr
	}
	hw := extractHardware(device.Snapshot)
	if hw == nil || device.CapturedAt == nil {
		return SweepHardware{}, Err("device_check_unavailable")
	}
	if at, err := time.Parse(time.RFC3339Nano, *device.CapturedAt); err != nil || at.Before(after.Add(-time.Second)) {
		return SweepHardware{}, Err("device_check_unavailable")
	}
	versions, ok := sweepRemoteEngineVersions(snap, engineNames)
	if !ok {
		return SweepHardware{}, Err("not_found")
	}
	osName, arch, _ := strings.Cut(snap.Record.Platform, "/")
	return buildSweepHardware(hw, *device.CapturedAt, osName, arch, engineNames, versions), nil
}

func pinsGPULayers(args []string) bool {
	spans := collectRunParamSpans(args, []runParamSpec{gpuLayerSpec})[gpuLayerSpec.key]
	for i := len(spans) - 1; i >= 0; i-- {
		if spans[i].valid {
			return !strings.EqualFold(spans[i].val, "auto")
		}
	}
	return false
}
