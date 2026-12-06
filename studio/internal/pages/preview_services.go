//go:build ui_debug && !release

package pages

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func seedPreviewRecentServices(model, engine string) []core.ServicePreset {
	return []core.ServicePreset{
		{Model: model, Engine: engine, Port: 8080, ContextSize: 32768, GPULayers: previewValue(-1), LastStartedAt: "2026-11-24T10:15:00Z"},
		{Model: "Preview-Small.gguf", Engine: engine, Port: 0, ContextSize: 8192, LastStartedAt: "2026-11-23T08:00:00Z"},
	}
}

func previewServiceExitedScene(s *viewState) {
	s.selected = "services"
	s.syncExitedNotices([]core.ServiceExitNotice{{
		ID: "preview-exit-1", ServiceID: core.ServiceIDFor(s.model, s.engine), Model: s.model, Engine: s.engine,
		Port: 8080, ContextSize: 32768, GPULayers: previewValue(-1), LogPath: "/preview/logs/standalone.log",
		DetectedAt: "2026-11-25T05:42:10Z", ExitCode: previewValue(137), WhileAway: true, Hint: core.ExitHintOOM,
		LogTail: []string{
			"llama_new_context_with_model: kv_size = 32768",
			"ggml_metal_buffer_init: failed to allocate buffer (out of memory)",
			"process terminated with signal SIGKILL",
		},
	}})
}

func previewMultiServicesScene(s *viewState) {
	s.selected = "services"
	svc1 := core.EngineState{
		ServiceID: core.ServiceIDFor(s.model, s.engine), State: "running", Origin: core.EngineOriginStandalone, Adopted: true,
		Family: "llama-cpp", Adapter: "prism_llama_server_v1", Executable: "llama-server", EngineName: s.engine,
		ModelName: s.model, Model: s.model, ModelKind: "gguf", Port: 8080, RequestedPort: 8080, LANAccess: true,
		EstimatedMemoryGB: 5.9, RuntimeMemoryGB: previewValue(6.1), ContextSize: 32768, StartedAt: "2026-11-25T04:00:00Z",
		Pid: 42001, Endpoint: "http://0.0.0.0:8080", LogPath: "/preview/logs/standalone-1.log",
	}
	svc2 := core.EngineState{
		ServiceID: core.ServiceIDFor("Preview-Small.gguf", s.engine), State: "running", Origin: core.EngineOriginStandalone,
		Family: "llama-cpp", Adapter: "prism_llama_server_v1", Executable: "llama-server", EngineName: s.engine,
		ModelName: "Preview-Small.gguf", Model: "Preview-Small.gguf", ModelKind: "gguf", Port: 48858,
		EstimatedMemoryGB: 2.6, ContextSize: 8192, StartedAt: "2026-11-25T04:10:00Z",
		Pid: 42002, Endpoint: "http://127.0.0.1:48858", LogPath: "/preview/logs/standalone-2.log",
	}
	s.managedServices, s.engineState, s.discoveryLoaded = []core.EngineState{svc1, svc2}, svc1, true
	s.memorySummary = s.currentMemorySummary()
	s.discovery = inferyard.ServiceDiscovery{Status: "complete", Services: []inferyard.DiscoveredService{{
		PID: 51802, ProcessName: "ollama",
		Endpoints: []inferyard.DiscoveredEndpoint{{URL: "http://127.0.0.1:11434", Models: []string{"qwen3:8b-q4_K_M", "nomic-embed-text"}}},
	}}}
}

func previewOrphanedServiceScene(s *viewState) {
	s.selected = "services"
	orphan := core.EngineState{
		ServiceID: core.ServiceIDFor(s.model, s.engine), State: "orphaned", Origin: core.EngineOriginStandalone,
		Family: "llama-cpp", Adapter: "prism_llama_server_v1", Executable: "llama-server", EngineName: s.engine,
		ModelName: s.model, Model: s.model, ModelKind: "gguf", Port: 8080, RequestedPort: 8080,
		EstimatedMemoryGB: 5.9, ContextSize: 32768, StartedAt: "2026-11-25T03:20:00Z", Pid: 41990,
		Endpoint: "http://127.0.0.1:8080", LogPath: "/preview/logs/orphan-service.log",
		Error: &core.ApiError{Code: "service_identity_unreadable", Message: l10n.TR("engine.notice.orphan_unconfirmed")},
	}
	s.managedServices, s.engineState = []core.EngineState{orphan}, orphan
	s.memorySummary = s.currentMemorySummary()
}

func previewServiceParamsDrawerScene(s *viewState) {
	s.selected = "services"
	llamaEng, mlxEng, vllmEng, polyEng := "llama.cpp · PrismML Metal", "mlx-lm · 0.32.2", "vLLM · 0.8.5", "PolyStrata · v0.2.20"
	srcLocal := l10n.TR("preview.source.local_manifest")
	s.registry.Engines = []core.EngineAsset{
		{Name: llamaEng, Family: "llama-cpp", Distribution: "PrismML", Source: l10n.TR("preview.source.engine_dir"), Path: "/preview/engines/llama-server", Deletable: true},
		{Name: mlxEng, Family: "mlx-lm", Kind: "local_installation", Source: srcLocal, Path: "/preview/mlx-lm.json"},
		{Name: vllmEng, Family: "vllm", Kind: "local_installation", Source: srcLocal, Path: "/preview/vllm.json"},
		{Name: polyEng, Family: "polystrata", Kind: "local_installation", Source: srcLocal, Path: "/preview/polystrata.json"},
	}
	s.checks = core.EngineCheckOverview{Supported: true, Engines: map[string]core.EngineEligibility{
		llamaEng: {State: core.EngineCheckEligible, Family: "llama-cpp", Version: "prism-b12232"},
		mlxEng:   {State: core.EngineCheckEligible, Family: "mlx-lm", Version: "0.32.2"},
		vllmEng:  {State: core.EngineCheckEligible, Family: "vllm", Version: "0.8.5"},
		polyEng:  {State: core.EngineCheckEligible, Family: "polystrata", Version: "v0.2.20"},
	}}
	s.registry.Models = []core.ModelAsset{
		{Name: "Qwen3-14B-Q4_K_M.gguf", Format: "gguf", Available: true, Architecture: "gemma3_unsupported_poly", SizeBytes: previewValue(int64(9126805504)), ContextLength: previewValue(int64(131072)), Path: "/preview/models/Qwen3-14B-Q4_K_M.gguf", Deletable: true},
		{Name: "DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Format: "gguf", Available: true, Architecture: "gemma3_unsupported_poly", SizeBytes: previewValue(int64(20615843020)), ContextLength: previewValue(int64(131072)), Path: "/preview/models/DeepSeek-R1-Distill-32B-Q4_K_M.gguf", Deletable: true},
		{Name: "Qwen3-14B-MLX-4bit", Format: "directory", Available: true, Architecture: "qwen3", SizeBytes: previewValue(int64(8375186227)), ContextLength: previewValue(int64(131072)), Path: "/preview/models/Qwen3-14B-MLX-4bit", Deletable: true},
	}
	s.recentServices = []core.ServicePreset{
		{Model: "Qwen3-14B-Q4_K_M.gguf", Engine: llamaEng, ContextSize: 16384, GPULayers: previewValue(-1), ExtraArgs: []string{"-fa", "on"}, LastStartedAt: "2026-11-28T10:00:00Z"},
		{PresetName: l10n.TR("preview.preset.long_ctx_q8"), Model: "Qwen3-14B-Q4_K_M.gguf", Engine: llamaEng, ContextSize: 65536, GPULayers: previewValue(-1), ExtraArgs: []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"}, LastStartedAt: "2026-11-28T09:30:00Z"},
		{PresetName: l10n.TR("preview.preset.parallel_4x"), Model: "Qwen3-14B-Q4_K_M.gguf", Engine: llamaEng, ContextSize: 32768, GPULayers: previewValue(-1), ExtraArgs: []string{"-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0", "-np", "4"}, LastStartedAt: "2026-11-28T09:00:00Z"},
	}
	s.engine, s.model = llamaEng, "Qwen3-14B-Q4_K_M.gguf"
	s.openServiceParamsDrawerForNew()
}

func (p *previewSession) savePreviewServicePreset(preset core.ServicePreset) {
	if preset.LastStartedAt == "" {
		preset.LastStartedAt = time.Now().UTC().Format(time.RFC3339)
	}
	p.state.upsertRecentServiceLocal(preset)
}

func (p *previewSession) previewNextAvailablePort(requested int, excludeServiceID string) (int, *core.ApiError) {
	used := map[int]bool{}
	for _, st := range p.state.managedServices {
		if engineLocked(st.State) && st.Port > 0 && st.ServiceID != excludeServiceID {
			used[st.Port] = true
		}
	}
	if requested > 0 {
		if used[requested] {
			return 0, &core.ApiError{Code: "engine_port_in_use", Message: l10n.TRf("core.engine.err.port_in_use_numbered", "port", strconv.Itoa(requested)), Details: map[string]any{"port": requested}}
		}
		return requested, nil
	}
	for port := 48857; port < 48957; port++ {
		if !used[port] {
			return port, nil
		}
	}
	return 48857, nil
}

func (p *previewSession) upsertPreviewManagedService(st core.EngineState) {
	s := p.state
	if idx := slices.IndexFunc(s.managedServices, func(x core.EngineState) bool { return x.ServiceID == st.ServiceID }); idx >= 0 {
		s.managedServices[idx] = st
	} else {
		s.managedServices = append(s.managedServices, st)
	}
	s.engineState = st
	s.memorySummary = core.ServiceMemoryBudget{}
	s.memorySummary = s.currentMemorySummary()
}

func (p *previewSession) stopPreviewServices(serviceID string, all bool, after func()) {
	s := p.state
	if s.running() != nil || (s.speed != nil && s.speed.current != nil && s.speed.current.active()) {
		s.failure = core.Err("run_active")
		return
	}
	if p.takeFailure() {
		s.failure = core.Err("engine_stop_failed")
		return
	}
	targetID := serviceID
	if !all && targetID == "" {
		targetID = s.engineState.ServiceID
	}
	group := "service"
	if !all && serviceID != "" {
		found := false
		for i := range s.managedServices {
			if s.managedServices[i].ServiceID == serviceID {
				s.managedServices[i].State, found = "stopping", true
				break
			}
		}
		if found {
			group = "service-stop-" + serviceID
			if s.engineState.ServiceID == serviceID {
				s.engineState.State = "stopping"
			}
		} else {
			p.cancelEvents("service")
			targetID, s.engineState.State = s.engineState.ServiceID, "stopping"
		}
	} else {
		p.cancelEvents("service")
		s.engineState.State = "stopping"
		for i := range s.managedServices {
			if all && engineLocked(s.managedServices[i].State) || (!all && targetID != "" && s.managedServices[i].ServiceID == targetID) {
				s.managedServices[i].State = "stopping"
			}
		}
	}
	p.after(group, 400*time.Millisecond, func() {
		var stopped core.EngineState
		if all {
			s.managedServices = nil
		} else if targetID != "" {
			s.managedServices = slices.DeleteFunc(s.managedServices, func(st core.EngineState) bool {
				if st.ServiceID == targetID {
					stopped = st
					return true
				}
				return false
			})
		}
		if len(s.managedServices) > 0 {
			s.engineState = s.managedServices[0]
		} else if stopped.ServiceID != "" {
			stopped.State = "stopped"
			s.engineState = stopped
		} else if s.engineState.Origin == core.EngineOriginStandalone {
			s.engineState = core.EngineState{
				State: "stopped", Origin: core.EngineOriginStandalone, Model: s.engineState.Model,
				ModelKind: s.engineState.ModelKind, Family: s.engineState.Family, Adapter: s.engineState.Adapter,
				ContextSize: s.engineState.ContextSize, Candidate: s.engineState.Candidate,
			}
		} else {
			s.engineState = core.EngineState{State: "stopped"}
		}
		s.memorySummary = core.ServiceMemoryBudget{}
		s.memorySummary = s.currentMemorySummary()
		if after != nil {
			after()
		}
	})
}

func (p *previewSession) testPreviewServiceEndpoint(op previewTestServiceEndpoint) {
	s, fail := p.state, p.takeFailure()
	p.after("service-test", 250*time.Millisecond, func() {
		if s.serviceUsage.testSeq != op.seq {
			return
		}
		s.serviceUsage.testing = false
		if fail {
			s.serviceUsage.testResult = &core.ServiceTestResult{OK: false, StatusCode: 503, LatencyMs: 312, Error: "service unavailable"}
			return
		}
		s.serviceUsage.testResult = &core.ServiceTestResult{OK: true, StatusCode: 200, LatencyMs: 128, Reply: "OK"}
	})
}

func (p *previewSession) previewEngineMetadata(state string, pid int64, local bool, candidate string) core.EngineState {
	s := p.state
	family, executable, modelKind, contextSize := "llama-cpp", "llama-server", "gguf", int64(32768)
	if e := s.localEngine(); e != nil {
		family = e.Family
		switch e.Family {
		case "polystrata":
			executable = "polystrata"
		case "mlx-lm":
			executable, modelKind = "python", "directory"
		case "vllm":
			executable, modelKind = "vllm", "directory"
		case "lmstudio":
			executable = "lms"
		}
	}
	if s.speed != nil && s.speed.current != nil && s.speed.current.context > 0 {
		contextSize = int64(s.speed.current.context)
	}
	return core.EngineState{
		State: state, Local: local, Family: family, Executable: executable, Model: s.model,
		ModelKind: modelKind, ContextSize: contextSize, Pid: pid, Endpoint: "http://127.0.0.1:48857", Candidate: candidate,
	}
}

func (p *previewSession) startService(bind bool, candidate string) {
	s := p.state
	if s.busy || s.running() != nil {
		return
	}
	fail := p.takeFailure()
	s.busy, s.engineState = bind, p.previewEngineMetadata("starting", 42, false, candidate)
	p.after("service", 800*time.Millisecond, func() {
		if bind {
			s.busy = false
		}
		if fail {
			s.engineState.State, s.engineState.Error = "failed", core.Err("engine_start_failed")
			s.failure = s.engineState.Error
			return
		}
		s.engineState.State = "running"
		if bind && s.progress != nil {
			s.progress.NextAction = "run"
			for i := range s.progress.Bundles {
				if b := &s.progress.Bundles[i]; b.Phase != "run_complete" && (b.NextAction == "bind" || b.BoundPath == nil) {
					b.Phase, b.NextAction, b.BoundPath = "run_missing", "run", previewValue(filepath.Join(s.workspace, "bound", b.Bundle))
				}
			}
			s.clearRecoveredBinding()
			s.failedBundle = ""
		}
	})
}

func (p *previewSession) startPreviewStandalone(op previewStandaloneStart) {
	s, fail := p.state, p.takeFailure()
	modelPath, modelKind, family, localEngine := op.model, "gguf", "llama-cpp", false
	for _, m := range s.registry.Models {
		if m.Name == op.model {
			if m.Path != "" {
				modelPath = m.Path
			}
			if m.Format != "" {
				modelKind = m.Format
			}
			break
		}
	}
	for _, e := range s.registry.Engines {
		if e.Name == op.engine {
			if e.Family != "" {
				family = e.Family
			}
			localEngine = e.Kind == "local_installation"
			break
		}
	}
	adapter, executable := "prism_llama_server_v1", "llama-server"
	if localEngine {
		adapter = "local_openai_v1"
	}
	if inferyard.IsStrataServerFamily(family) || family == "vllm" {
		executable = "python"
	}
	serviceID := core.ServiceIDFor(op.model, op.engine)
	p.after("service-"+serviceID, 300*time.Millisecond, func() {
		s.standalone.setPreparing(op.model, false)
		if fail {
			err := core.Err("engine_start_failed")
			s.standalone.setLastError(op.model, err)
			s.failure, s.failurePage = err, s.selected
			s.engineState = core.EngineState{
				ServiceID: serviceID, State: "failed", Local: localEngine, Origin: core.EngineOriginStandalone,
				Family: family, Adapter: adapter, Executable: executable, Model: modelPath, ModelKind: modelKind,
				ContextSize: op.contextSize, LogPath: "/preview/logs/standalone.log", Candidate: "preview-standalone", Error: err,
			}
			return
		}
		port, portErr := p.previewNextAvailablePort(op.port, serviceID)
		if portErr != nil {
			s.standalone.setLastError(op.model, portErr)
			s.failure, s.failurePage = portErr, s.selected
			return
		}
		s.standalone.setLastError(op.model, nil)
		endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
		if op.lanAccess {
			endpoint = fmt.Sprintf("http://0.0.0.0:%d", port)
		}
		budget := s.estimateLocalMemoryBudget(op.model, op.engine, op.contextSize, op.gpuLayers)
		s.syncExitedNotices(slices.DeleteFunc(slices.Clone(s.exitedNotices), func(n core.ServiceExitNotice) bool {
			return (serviceID != "" && n.ServiceID == serviceID) || (op.model != "" && op.engine != "" && n.Model == op.model && n.Engine == op.engine)
		}))
		st := core.EngineState{
			ServiceID: serviceID, State: "starting", Local: localEngine, Origin: core.EngineOriginStandalone,
			Family: family, Adapter: adapter, Executable: executable, EngineName: op.engine, ModelName: op.model,
			PresetName: op.presetName, Model: modelPath, ModelKind: modelKind, Port: port, RequestedPort: op.port,
			LANAccess: op.lanAccess, EstimatedMemoryGB: budget.EstimatedGB, ContextSize: op.contextSize,
			GPULayers: cloneIntPtrUI(op.gpuLayers), Threads: cloneIntPtrUI(op.threads), ExtraArgs: slices.Clone(op.extraArgs),
			StartedAt: time.Now().UTC().Format(time.RFC3339), Pid: 42001 + int64(len(s.managedServices)),
			Endpoint: endpoint, LogPath: "/preview/logs/standalone.log", Candidate: "preview-standalone",
		}
		p.upsertPreviewManagedService(st)
		s.markServiceExpanded(serviceID)
		s.enqueueStatusToast(l10n.TR("models.serve.toast.started"))
		p.savePreviewServicePreset(core.ServicePreset{
			PresetName: op.presetName, Model: op.model, Engine: op.engine, Port: op.port, LANAccess: op.lanAccess,
			ContextSize: op.contextSize, GPULayers: cloneIntPtrUI(op.gpuLayers), Threads: cloneIntPtrUI(op.threads), ExtraArgs: slices.Clone(op.extraArgs),
		})
		p.after("service-ready-"+serviceID, 500*time.Millisecond, func() {
			for i := range s.managedServices {
				if s.managedServices[i].ServiceID == serviceID {
					s.managedServices[i].State = "running"
				}
			}
			if s.engineState.ServiceID == serviceID {
				s.engineState.State = "running"
			}
		})
	})
}

var _ previewExclusivityMode = (*previewSession)(nil)

func seedPreviewModelEvidence(model string) map[string]core.ModelEvidenceSummary {
	best := core.EngineSpeedRecord{Engine: "llama.cpp", TokensPerSecond: 68.4, ReportRef: "preview-report", Exclusivity: core.ExclusivityExclusive, CreatedAt: "2026-11-25T02:00:00Z"}
	second := core.EngineSpeedRecord{Engine: "mlx-lm", TokensPerSecond: 54.2, ReportRef: "preview-report", Exclusivity: core.ExclusivityExclusive, CreatedAt: "2026-11-24T18:00:00Z"}
	return map[string]core.ModelEvidenceSummary{core.NormalizeModelEvidenceKey(model): {Model: model, Best: &best, ByEngine: []core.EngineSpeedRecord{best, second}}}
}

func seedPreviewEngineUpdates(engine string) map[string]core.EngineUpdateInfo {
	return map[string]core.EngineUpdateInfo{engine: {
		Engine: engine, Family: "llama-cpp", InstalledVersion: "prism-b10743-adfffbe", LatestVersion: "b11146",
		DownloadURL: "https://example.invalid/llama-b11146-bin-macos-arm64.tar.gz", Source: "remote", Action: core.EngineUpdateActionDownload, HasUpdate: true,
	}}
}

func (p *previewSession) checkEngineUpdates() {
	if p.state == nil {
		return
	}
	count := 0
	for _, upd := range p.state.engineUpdates {
		if upd.HasUpdate {
			count++
		}
	}
	if count > 0 {
		p.state.enqueueStatusToast(l10n.TRf("models.engine.toast.check_found", "count", count))
	} else {
		p.state.enqueueStatusToast(l10n.TR("models.engine.toast.check_up_to_date"))
	}
}

func (p *previewSession) startEngineUpdate(eng core.EngineAsset, upd core.EngineUpdateInfo) {
	if p.state == nil {
		return
	}
	task := core.DownloadTask{
		Kind: "engine_update", DisplayName: fmt.Sprintf("%s · %s", eng.Name, upd.LatestVersion),
		TaskId: fmt.Sprintf("preview-engine-update-%d", time.Now().UnixNano()), State: "done",
		OutName: eng.Name, SourceUrl: upd.DownloadURL, StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	p.state.downloads = append([]core.DownloadTask{task}, p.state.downloads...)
	if cur, ok := p.state.engineUpdates[eng.Name]; ok {
		cur.InstalledVersion, cur.HasUpdate, cur.Action = cur.LatestVersion, false, core.EngineUpdateActionNone
		p.state.engineUpdates[eng.Name] = cur
	}
	p.state.enqueueStatusToast(l10n.TRf("models.engine.toast.update_started_preview", "name", eng.Name))
	p.recordPreviewEvent("download.state", map[string]any{"task": task})
}

func seedPreviewReportExclusivities() map[string]string {
	return map[string]string{"preview-report": core.ExclusivityExclusive, "compare-report": core.ExclusivityExclusive, "long-report": core.ExclusivityExternal, "pelican-report": core.ExclusivityUnknown}
}

func (p *previewSession) probeServiceConnections(svc core.EngineState) core.ExternalConnProbe {
	if svc.LANAccess && svc.Port > 0 {
		return core.ExternalConnProbe{Status: core.ExclusivityExternal, Clients: []string{"Cherry Studio (PID 4182)"}, Count: 1, Port: svc.Port}
	}
	return core.ExternalConnProbe{Status: core.ExclusivityExclusive, Port: svc.Port}
}

func (p *previewSession) probeEndpointConnections(string) core.ExternalConnProbe {
	return core.ExternalConnProbe{Status: core.ExclusivityUnknown}
}

func (p *previewSession) reportExclusivity(ref string) string {
	if p.state != nil && p.state.reportExclusivities != nil && p.state.reportExclusivities[ref] != "" {
		return p.state.reportExclusivities[ref]
	}
	return core.ExclusivityUnknown
}
