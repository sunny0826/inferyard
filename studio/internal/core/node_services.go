package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"strings"
)

// RecentNodeServices returns remembered service launch presets scoped to nodeID.
func (s *Service) RecentNodeServices(nodeID string) []ServicePreset {
	want := normalizePresetNodeID(nodeID)
	s.presetsMu.Lock()
	all := readServicePresetsFile(s.presetsPath())
	s.presetsMu.Unlock()
	out := make([]ServicePreset, 0, len(all))
	for _, p := range all {
		if normalizePresetNodeID(p.NodeID) == want {
			p.NodeID = want
			out = append(out, p)
		}
	}
	return out
}

// NodeServicePresetFor looks up the most recent preset for (nodeID, model, engine).
func (s *Service) NodeServicePresetFor(nodeID, model, engine string) (ServicePreset, bool) {
	model = strings.TrimSpace(model)
	engine = strings.TrimSpace(engine)
	if model == "" || engine == "" {
		return ServicePreset{}, false
	}
	for _, p := range s.RecentNodeServices(nodeID) {
		if p.Model == model && p.Engine == engine {
			return p, true
		}
	}
	return ServicePreset{}, false
}

// NodeServicePresetsFor returns all remembered presets (default and named) for (nodeID, model, engine).
func (s *Service) NodeServicePresetsFor(nodeID, model, engine string) []ServicePreset {
	model = strings.TrimSpace(model)
	engine = strings.TrimSpace(engine)
	if model == "" || engine == "" {
		return nil
	}
	var out []ServicePreset
	for _, p := range s.RecentNodeServices(nodeID) {
		if p.Model == model && p.Engine == engine {
			out = append(out, p)
		}
	}
	return out
}

// SaveNodeServicePreset persists launch parameters scoped to nodeID.
func (s *Service) SaveNodeServicePreset(nodeID string, preset ServicePreset) error {
	preset.NodeID = normalizePresetNodeID(nodeID)
	return s.SaveServicePreset(preset)
}

// SaveNodeServicePresetChecked persists launch parameters scoped to nodeID, enforcing overwrite confirmation.
func (s *Service) SaveNodeServicePresetChecked(nodeID string, preset ServicePreset, allowOverwrite bool) error {
	preset.NodeID = normalizePresetNodeID(nodeID)
	return s.SaveServicePresetChecked(preset, allowOverwrite)
}

// DeleteNodeServicePreset removes a remembered launch preset scoped to nodeID if present.
func (s *Service) DeleteNodeServicePreset(nodeID, model, engine, presetName string) error {
	_, err := s.deleteNodeServicePresets(nodeID, []ServicePresetKey{{
		Model:      model,
		Engine:     engine,
		PresetName: presetName,
	}})
	return err
}

// DeleteNodeServicePresets removes matching remembered presets scoped to nodeID in one atomic write.
func (s *Service) DeleteNodeServicePresets(nodeID string, keys []ServicePresetKey) (int, error) {
	return s.deleteNodeServicePresets(nodeID, keys)
}

func resolveRemoteServiceAssets(snap NodeSnapshot, req StandaloneStartRequest) (modelPath, modelName, enginePath, engineName, family, installation, receipt string, apiErr *ApiError) {
	reg, entries, _ := projectNodeRegistry(snap)
	wantModel := strings.TrimSpace(req.Model)
	wantEngine := strings.TrimSpace(req.Engine)
	for _, m := range reg.Models {
		if m.Available && m.Name == wantModel {
			modelPath, modelName = m.Path, m.Name
			break
		}
	}
	if modelPath == "" {
		for _, m := range reg.Models {
			if m.Path == wantModel {
				if !m.Available {
					return "", "", "", "", "", "", "", Err("model_unavailable")
				}
				modelPath, modelName = m.Path, m.Name
				break
			}
		}
	}
	if modelPath == "" {
		if !validOpaqueRemotePath(wantModel) {
			return "", "", "", "", "", "", "", Err("invalid_input")
		}
		modelPath = wantModel
		modelName = remotePathBase(wantModel)
	}

	for _, e := range entries {
		if e.engine.Name == wantEngine || e.path == wantEngine {
			enginePath = e.path
			engineName = e.engine.Name
			family = e.family
			installation = e.installation
			if strings.HasSuffix(strings.ToLower(strings.TrimSpace(e.receipt)), "runtime-receipt.json") {
				receipt = strings.TrimSpace(e.receipt)
			}
			break
		}
	}
	if enginePath == "" {
		if !validOpaqueRemotePath(wantEngine) {
			return "", "", "", "", "", "", "", Err("invalid_input")
		}
		enginePath = wantEngine
		engineName = remotePathBase(wantEngine)
	}
	return modelPath, modelName, enginePath, engineName, family, installation, receipt, nil
}

// StartTargetService launches a standalone model service on local or a paired remote node.
func (s *Service) StartTargetService(ctx context.Context, nodeID string, req StandaloneStartRequest) (EngineState, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		return s.StartStandalone(ctx, req)
	}
	return s.startRemoteService(ctx, nodeID, req, true)
}

// startRemoteService launches a service on a paired node; a sweep passes savePreset=false so batches never touch presets.
func (s *Service) startRemoteService(ctx context.Context, nodeID string, req StandaloneStartRequest, savePreset bool) (EngineState, *ApiError) {
	if s.nodes == nil || !validNodeID(nodeID) {
		return EngineState{}, Err("invalid_request")
	}
	if apiErr := s.nodeSweepGuard(ctx, nodeID); apiErr != nil {
		return EngineState{}, apiErr
	}
	if apiErr := validateStandaloneStartRequest(req); apiErr != nil {
		return EngineState{}, apiErr
	}
	snap, apiErr := s.Node(nodeID)
	if apiErr != nil {
		return EngineState{}, apiErr
	}
	modelPath, modelName, enginePath, engineName, family, installation, receipt, apiErr := resolveRemoteServiceAssets(snap, req)
	if apiErr != nil {
		return EngineState{}, apiErr
	}
	cleanedArgs, _ := sanitizeExtraArgs(req.ExtraArgs)
	params := map[string]any{
		"model":        modelPath,
		"model_name":   modelName,
		"engine":       enginePath,
		"engine_name":  engineName,
		"context_size": req.ContextSize,
		"lan_access":   req.LANAccess,
	}
	if family != "" {
		params["engine_family"] = family
	}
	if installation != "" {
		params["installation"] = installation
	}
	if receipt != "" {
		params["runtime_receipt"] = receipt
	}
	if req.Port > 0 {
		params["port"] = req.Port
	}
	if req.GPULayers != nil {
		params["gpu_layers"] = *req.GPULayers
	}
	if req.Threads != nil {
		params["threads"] = *req.Threads
	}
	if len(cleanedArgs) > 0 {
		params["extra_args"] = cleanedArgs
	}

	var raw json.RawMessage
	if err := s.nodes.call(ctx, nodeID, remote.MethodServiceStart, params, &raw); err != nil {
		return EngineState{}, err
	}
	var service EngineState
	if len(raw) > 0 {
		var err error
		if service, err = decodeRemoteService(raw); err != nil {
			return EngineState{}, Err("remote_rpc_failed")
		}
	}
	if service.ServiceID == "" {
		service.ServiceID = ServiceIDFor(modelName, engineName)
	}
	if service.ModelName == "" {
		service.ModelName = modelName
	}
	if service.EngineName == "" {
		service.EngineName = engineName
	}
	service.PresetName = strings.TrimSpace(req.PresetName)
	if service.RequestedPort == 0 && req.Port > 0 {
		service.RequestedPort = req.Port
	}
	if service.State == "" {
		service.State = "starting"
	}
	if runtime := s.nodes.runtime(nodeID); runtime != nil {
		runtime.mu.Lock()
		upsertRemoteService(runtime, service)
		kept := runtime.ExitNotices[:0]
		for _, n := range runtime.ExitNotices {
			if n.ServiceID == service.ServiceID || (n.Model == modelName && n.Engine == engineName) {
				continue
			}
			kept = append(kept, n)
		}
		runtime.ExitNotices = kept
		runtime.mu.Unlock()
	}
	s.Bus.Publish("node.service.updated", map[string]any{"node_id": nodeID, "service": service})
	if !savePreset {
		return service, nil
	}

	_ = s.SaveNodeServicePreset(nodeID, ServicePreset{
		PresetName:    strings.TrimSpace(req.PresetName),
		Model:         modelName,
		Engine:        engineName,
		Port:          req.Port,
		LANAccess:     req.LANAccess,
		ContextSize:   req.ContextSize,
		GPULayers:     cloneIntPtr(req.GPULayers),
		Threads:       cloneIntPtr(req.Threads),
		ExtraArgs:     cleanedArgs,
		LastStartedAt: now(),
	})
	return service, nil
}

// StopTargetService stops a managed service on local or a paired remote node.
func (s *Service) StopTargetService(ctx context.Context, nodeID, serviceID string) (EngineState, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		if strings.TrimSpace(serviceID) == "" {
			return s.StopEngine()
		}
		return s.StopManagedService(serviceID)
	}
	return s.StopNodeService(ctx, nodeID, serviceID)
}

// StopTargetServiceAndWait stops a service and waits for completion on local or remote.
func (s *Service) StopTargetServiceAndWait(ctx context.Context, nodeID, serviceID string) *ApiError {
	if nodeID == "" || nodeID == LocalNodeID {
		if strings.TrimSpace(serviceID) == "" {
			return s.StopPrimaryEngineAndWait(ctx)
		}
		return s.StopManagedServiceAndWait(ctx, serviceID)
	}
	_, err := s.StopNodeService(ctx, nodeID, serviceID)
	return err
}

// TargetServiceLogs fetches trailing service log text on local or a paired remote node.
func (s *Service) TargetServiceLogs(ctx context.Context, nodeID, serviceID string, maxLines int) (string, *ApiError) {
	if nodeID == "" || nodeID == LocalNodeID {
		lines, err := s.ServiceLogTail(serviceID, maxLines)
		if err != nil {
			return "", err
		}
		return strings.Join(lines, "\n"), nil
	}
	return s.GetNodeServiceLogs(ctx, nodeID, serviceID, maxLines)
}

// DismissTargetExitedServiceNotice dismisses one or all exited service notices on local or remote.
func (s *Service) DismissTargetExitedServiceNotice(nodeID, noticeID string) error {
	if nodeID == "" || nodeID == LocalNodeID {
		if strings.TrimSpace(noticeID) != "" {
			return s.DismissExitedServiceNoticeByID(noticeID)
		}
		return s.DismissExitedServiceNotice()
	}
	if s.nodes == nil || !validNodeID(nodeID) {
		return Err("not_found")
	}
	runtime := s.nodes.runtime(nodeID)
	if runtime == nil {
		return Err("not_found")
	}
	runtime.mu.Lock()
	if strings.TrimSpace(noticeID) == "" {
		runtime.ExitNotices = nil
	} else {
		kept := runtime.ExitNotices[:0]
		for _, n := range runtime.ExitNotices {
			if n.ID != noticeID {
				kept = append(kept, n)
			}
		}
		runtime.ExitNotices = kept
	}
	runtime.mu.Unlock()
	s.Bus.Publish("node.updated", map[string]any{"node_id": nodeID})
	return nil
}
