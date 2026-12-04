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

// withSweepCaller marks node calls made by the active sweep so the node guard lets them through.
func withSweepCaller(ctx context.Context, sweepID string) context.Context {
	return context.WithValue(ctx, sweepCallerKey{}, sweepID)
}

// nodeSweepGuard rejects node starts, stops and runs while another caller's sweep holds that node.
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

// sweepEngineRunnable mirrors the CLI candidate rule: llama.cpp and PolyStrata run on macOS arm64, Linux x64
// and Windows x64; every other engine family is benchmarked only on macOS arm64.
func sweepEngineRunnable(family, platform string) bool {
	switch cmp.Or(family, "llama-cpp") {
	case "llama-cpp", "polystrata":
		return platform == "" || slices.Contains([]string{"darwin/arm64", "linux/amd64", "windows/amd64"}, platform)
	}
	return platform == "" || platform == "darwin/arm64"
}

// excludeUnrunnable marks pending items whose engine the CLI cannot benchmark on the node's platform.
func excludeUnrunnable(items []SweepPlanItem, platform string, familyOf func(SweepPlanItem) string) {
	for i := range items {
		if items[i].Status == SweepItemPending && !sweepEngineRunnable(familyOf(items[i]), platform) {
			items[i].Status, items[i].Reason = SweepItemExcluded, SweepExcludePlatform
		}
	}
}

// remoteSweepBusy lists services and reports whether runs would share a remote node with a sweep.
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

// sweepNodeBusy returns the services a sweep on nodeID would share the node with.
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

// sweepPlanSource is what planning needs from a node: its assets and a memory check for one request.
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

// nodeSweepBudget estimates one request against a remote node running the sweep alone: memory held by the
// services the batch will stop first is added back for unified and host pools. Nodes report a service's RSS
// plus VRAM as one number, so on a discrete GPU pool nothing is added back rather than overstating free VRAM.
// CPU engines budget host RAM; llama.cpp GPU engines with unset layers fit VRAM and spill the rest to RAM.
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

func (s *Service) captureSweepHardwareRecentOn(ctx context.Context, nodeID string, engineNames []string) (SweepHardware, *ApiError) {
	if ctx.Err() != nil {
		return SweepHardware{}, sweepContextError(ctx)
	}
	if isLocalNode(nodeID) {
		versions := map[string]string{}
		reg := s.registry()
		for _, name := range engineNames {
			engine, ok := findRegistryEntry(reg.engines, name)
			if !ok {
				return SweepHardware{}, Err("not_found")
			}
			versions[name] = engine.engine.Version
		}
		if len(versions) == 0 {
			return SweepHardware{}, Err("not_found")
		}
		s.mu.Lock()
		noBusy := len(s.sweepBusyServicesLocked()) == 0
		s.mu.Unlock()
		if noBusy {
			device := s.Device()
			if !device.Refreshing && device.LastError == nil && device.CapturedAt != nil {
				if at, err := time.Parse(time.RFC3339Nano, *device.CapturedAt); err == nil && time.Since(at) <= sweepRecentDeviceMaxAge {
					if hw := extractHardware(device.Snapshot); hw != nil {
						out := SweepHardware{Hardware: hw, CapturedAt: *device.CapturedAt, OS: goruntime.GOOS, Arch: goruntime.GOARCH}
						if len(engineNames) == 1 {
							out.EngineVersion = versions[engineNames[0]]
						} else {
							out.EngineVersions = versions
						}
						return out, nil
					}
				}
			}
		}
	} else if snap, apiErr := s.onlineNode(nodeID); apiErr == nil {
		busy, _ := remoteSweepBusy(snap)
		dev := snap.DeviceSnapshot
		if len(busy) == 0 && !dev.Refreshing && dev.LastError == nil && dev.CapturedAt != nil {
			if at, err := time.Parse(time.RFC3339Nano, *dev.CapturedAt); err == nil && time.Since(at) <= sweepRecentDeviceMaxAge {
				if hw := extractHardware(dev.Snapshot); hw != nil {
					reg, _, _ := projectNodeRegistry(snap)
					versions := map[string]string{}
					allFound := len(engineNames) > 0
					for _, name := range engineNames {
						i := slices.IndexFunc(reg.Engines, func(e EngineAsset) bool { return e.Name == name })
						if i < 0 {
							allFound = false
							break
						}
						versions[name] = reg.Engines[i].Version
					}
					if allFound {
						osName, arch, _ := strings.Cut(snap.Record.Platform, "/")
						out := SweepHardware{Hardware: hw, CapturedAt: *dev.CapturedAt, OS: osName, Arch: arch}
						if len(engineNames) == 1 {
							out.EngineVersion = versions[engineNames[0]]
						} else {
							out.EngineVersions = versions
						}
						return out, nil
					}
				}
			}
		}
	}
	return s.captureSweepHardwareOn(ctx, nodeID, engineNames, time.Now())
}

// captureSweepHardwareOn freezes a fresh hardware snapshot of the target node taken at or after `after`.
func (s *Service) captureSweepHardwareOn(ctx context.Context, nodeID string, engineNames []string, after time.Time) (SweepHardware, *ApiError) {
	if isLocalNode(nodeID) {
		return s.captureSweepHardware(ctx, engineNames, after)
	}
	if ctx.Err() != nil {
		return SweepHardware{}, sweepContextError(ctx)
	}
	device, apiErr := s.RefreshNodeDevice(ctx, nodeID)
	for isRefreshInProgress(apiErr) {
		select {
		case <-ctx.Done():
			return SweepHardware{}, sweepContextError(ctx)
		case <-time.After(200 * time.Millisecond):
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
	reg, _, _ := projectNodeRegistry(snap)
	versions := map[string]string{}
	for _, name := range engineNames {
		i := slices.IndexFunc(reg.Engines, func(e EngineAsset) bool { return e.Name == name })
		if i < 0 {
			return SweepHardware{}, Err("not_found")
		}
		versions[name] = reg.Engines[i].Version
	}
	osName, arch, _ := strings.Cut(snap.Record.Platform, "/")
	out := SweepHardware{Hardware: hw, CapturedAt: *device.CapturedAt, OS: osName, Arch: arch}
	if len(engineNames) == 1 {
		out.EngineVersion = versions[engineNames[0]]
	} else {
		out.EngineVersions = versions
	}
	return out, nil
}

// pinsGPULayers reports whether the effective (last) -ngl in extra args is a fixed value such as "all",
// which disables llama.cpp's VRAM fit.
func pinsGPULayers(args []string) bool {
	spans := collectRunParamSpans(args, []runParamSpec{gpuLayerSpec})[gpuLayerSpec.key]
	for i := len(spans) - 1; i >= 0; i-- {
		if spans[i].valid {
			return !strings.EqualFold(spans[i].val, "auto")
		}
	}
	return false
}
