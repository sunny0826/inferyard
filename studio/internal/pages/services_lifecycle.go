package pages

import (
	"context"
	"fmt"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"net"
	"net/url"
	"strings"
	"time"
)

func (s *viewState) markStandalonePreparing(req core.StandaloneStartRequest) {
	s.standalone.drawerOpen = false
	s.serviceParams.open = false
	s.standalone.setPreparing(req.Model, true)
	s.standalone.lastModel = req.Model
	if s.standalone.lastParams == nil {
		s.standalone.lastParams = map[string]standaloneAttempt{}
	}
	s.standalone.lastParams[req.Model] = standaloneAttempt{engine: req.Engine, context: req.ContextSize}
	s.standalone.setLastError(req.Model, nil)
}

func (s *viewState) launchOrRestartService(req core.StandaloneStartRequest, restartServiceID string) {
	originPage := s.selected
	if s.remoteView() {
		nodeID := s.activeNodeID()
		if restartServiceID != "" {
			s.markStandalonePreparing(req)
			s.stopRemoteServiceOnPageThen(originPage, nodeID, restartServiceID, func() {
				s.launchRemoteStandaloneRequestOnPage(originPage, nodeID, req)
			})
			return
		}
		if existing, ok := s.findRunningServiceByModelEngine(req.Model, req.Engine); ok {
			s.markStandalonePreparing(req)
			s.stopRemoteServiceOnPageThen(originPage, nodeID, existing.ServiceID, func() {
				s.launchRemoteStandaloneRequestOnPage(originPage, nodeID, req)
			})
			return
		}
		s.launchRemoteStandaloneRequestOnPage(originPage, nodeID, req)
		return
	}
	kvFactor := core.ExtraArgsKVFactor(s.serviceParamsEngineFamily(req.Engine), req.ExtraArgs)
	budget, _, _ := s.estimateLocalMemoryBudgetWithFactor(req.Model, req.Engine, req.ContextSize, req.GPULayers, kvFactor)
	if budget.Known && !budget.Enough {
		s.failure = &core.ApiError{
			Code: "insufficient_memory",
			Message: l10n.TRf("core.engine.err.insufficient_memory",
				"required", fmt.Sprintf("%.1f", budget.EstimatedGB),
				"remaining", fmt.Sprintf("%.1f", budget.RemainingGB),
			),
		}
		s.failurePage = originPage
		return
	}
	if restartServiceID != "" {
		s.markStandalonePreparing(req)
		s.stopManagedServiceOnPageThen(originPage, restartServiceID, func() {
			s.launchLocalStandaloneRequestOnPage(originPage, req)
		})
		return
	}
	if existing, ok := s.findRunningServiceByModelEngine(req.Model, req.Engine); ok {
		s.markStandalonePreparing(req)
		s.stopManagedServiceOnPageThen(originPage, existing.ServiceID, func() {
			s.launchLocalStandaloneRequestOnPage(originPage, req)
		})
		return
	}
	s.launchLocalStandaloneRequestOnPage(originPage, req)
}

func (s *viewState) launchStandaloneRequest(req core.StandaloneStartRequest) {
	s.launchStandaloneRequestOnPage(s.selected, req)
}

func (s *viewState) launchStandaloneRequestOnPage(originPage string, req core.StandaloneStartRequest) {
	if s.remoteView() {
		s.launchRemoteStandaloneRequestOnPage(originPage, s.activeNodeID(), req)
		return
	}
	s.launchLocalStandaloneRequestOnPage(originPage, req)
}

func (s *viewState) launchLocalStandaloneRequestOnPage(originPage string, req core.StandaloneStartRequest) {
	s.markStandalonePreparing(req)
	if s.simulate(previewStandaloneStart{
		presetName:  strings.TrimSpace(req.PresetName),
		model:       req.Model,
		engine:      req.Engine,
		contextSize: req.ContextSize,
		port:        req.Port,
		lanAccess:   req.LANAccess,
		gpuLayers:   cloneIntPtrUI(req.GPULayers),
		threads:     cloneIntPtrUI(req.Threads),
		extraArgs:   append([]string(nil), req.ExtraArgs...),
	}) {
		return
	}
	if s.service == nil {
		s.standalone.setPreparing(req.Model, false)
		return
	}
	go func() {
		state, apiErr := s.service.StartStandalone(s.ctx, req)
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		snap := s.captureServiceStateSnapshot()
		s.runOnUI(func() {
			s.standalone.setPreparing(req.Model, false)
			s.applyServiceStateSnapshot(snap)
			if apiErr != nil {
				s.standalone.setLastError(req.Model, apiErr)
				s.failure = apiErr
				s.failurePage = originPage
				return
			}
			s.standalone.setLastError(req.Model, nil)
			s.markServiceExpanded(serviceKey(state))
			s.enqueueStatusToast(l10n.TR("models.serve.toast.started"))
		})
	}()
}

func (s *viewState) stopManagedServiceOnPageThen(originPage, serviceID string, after func()) {
	if s.remoteView() {
		s.stopRemoteServiceOnPageThen(originPage, s.activeNodeID(), serviceID, after)
		return
	}
	if s.preview != nil {
		s.simulate(previewStopManagedService{serviceID: serviceID, after: after})
		return
	}
	if s.service == nil {
		if after != nil {
			after()
		}
		return
	}
	go func() {
		parentCtx := s.ctx
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		stopCtx, cancel := context.WithTimeout(parentCtx, 15*time.Second)
		defer cancel()
		var apiErr *core.ApiError
		if strings.TrimSpace(serviceID) != "" {
			apiErr = s.service.StopManagedServiceAndWait(stopCtx, serviceID)
		} else {
			apiErr = s.service.StopPrimaryEngineAndWait(stopCtx)
		}
		if parentCtx.Err() != nil {
			return
		}
		if apiErr != nil {
			s.runOnUI(func() {
				s.standalone.preparing = nil
				s.failure = apiErr
				s.failurePage = originPage
			})
			return
		}
		s.runOnUI(func() {
			s.managedServices = s.service.ManagedServices()
			s.engineState = s.service.Engine()
			if after != nil {
				after()
			}
		})
	}()
}

func engineLocked(state string) bool {
	return state == "starting" || state == "running" || state == "stopping"
}

func (s *viewState) eligibility(name string) core.EngineEligibility {
	e := s.checks.Engines[name]
	if e.State == "" {
		e.State = core.EngineCheckUnknown
	}
	return e
}

func (s *viewState) preflightReady() bool {
	p := s.progress
	if s.localEngine() != nil || (s.preview == nil && s.selectedEngineAsset() != nil) {
		return p != nil && s.ready.Workspace.Initialized
	}
	if p == nil {
		return false
	}
	if p.DevicePreflight.Status == "ok" && p.DevicePreflight.Path != nil && p.NextAction != "device_check" {
		return true
	}
	return s.ready.Workspace.Initialized && s.skipsLegacyDevicePreflight() && p.DevicePreflight.Status == "missing"
}

func (s *viewState) stopEnabled(active, runActive bool) bool {
	if !active || runActive || s.busy || s.newTaskPending {
		return false
	}
	return s.engineState.State == "starting" || s.engineState.State == "running"
}

func isLoopbackURL(raw string) bool {
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		if host := u.Hostname(); host == "localhost" || net.ParseIP(host).IsLoopback() {
			return true
		}
	}
	return false
}

func loopbackEndpoint(raw string) string {
	if isLoopbackURL(raw) {
		return raw
	}
	return l10n.TR("engine.endpoint.non_local")
}
