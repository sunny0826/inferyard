package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"

	"inferyard/studio/internal/remote"
)

func buildInitialServiceRecord(spec serviceLaunchSpec, pid, startTicks int64) ServiceRecord {
	status := "starting"
	if startTicks <= 0 {
		status = "exited"
	}
	return ServiceRecord{
		ServiceID:     spec.parsed.serviceID,
		Status:        status,
		State:         status,
		PID:           pid,
		StartTicks:    startTicks,
		Port:          spec.port,
		RequestedPort: spec.parsed.requestedPort,
		LogPath:       spec.logPath,
		StartedAt:     time.Now().UTC().Format(time.RFC3339),
		EndpointURL:   spec.plan.EndpointURL,
		Endpoint:      spec.plan.EndpointURL,
		Model:         spec.plan.ModelPath,
		ModelName:     strings.TrimSpace(stringField(spec.params, "model_name")),
		Engine:        spec.plan.Engine,
		EngineName:    strings.TrimSpace(stringField(spec.params, "engine_name")),
		EnginePath:    spec.plan.EnginePath,
		Family:        spec.plan.Family,
		Adapter:       spec.plan.Adapter,
		ContextSize:   spec.plan.ContextSize,
		LanAccess:     spec.parsed.lanAccess,
		GPULayers:     spec.parsed.gpuLayers,
		Threads:       spec.parsed.threads,
		ExtraArgs:     spec.plan.ExtraArgs,
		Command:       spec.plan.Command,
		ReadyTimeout:  spec.parsed.readyTimeout.Seconds(),
		Crashed:       false,
	}
}

func mergeProcessEnv(base []string, extra map[string]string) []string {
	if len(extra) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]int, len(base))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			seen[k] = len(out)
		}
		out = append(out, kv)
	}
	for k, v := range extra {
		entry := k + "=" + v
		if idx, exists := seen[k]; exists {
			out[idx] = entry
		} else {
			out = append(out, entry)
		}
	}
	return out
}

func processExitCode(cmd *exec.Cmd) int {
	if cmd == nil || cmd.ProcessState == nil {
		return -1
	}
	return cmd.ProcessState.ExitCode()
}

func (m *ServiceManager) monitorManagedExit(ms *managedService) {
	_ = ms.cmd.Wait()
	code := processExitCode(ms.cmd)
	close(ms.exited)

	ms.mu.Lock()
	ms.exitCode = &code
	ms.record.ExitCode = &code
	if ms.timingOut || ms.stopping || ms.record.Status == "exited" || ms.record.Status == "stopped" {
		_ = writeAtomicPrivateJSON(ms.receiptPath, ms.record)
		ms.mu.Unlock()
		return
	}
	cancelProbe := ms.probeCancel
	wasRunning := ms.record.Status == "running"
	now := time.Now().UTC().Format(time.RFC3339)
	ms.record.Status, ms.record.State, ms.record.Crashed = "exited", "exited", true
	if ms.record.Error == "" {
		if wasRunning {
			ms.record.Error = "engine_exited"
		} else {
			ms.record.Error = "engine_start_failed"
		}
	}
	ms.record.FinishedAt = &now
	ms.record.LogTail = sanitizedLogTail(ms.record.LogPath, 8)
	snap := ms.record
	_ = writeAtomicPrivateJSON(ms.receiptPath, snap)
	ms.mu.Unlock()

	if cancelProbe != nil {
		cancelProbe()
	}
	m.emitServiceEvent(remote.EventServiceExited, snap)
}

func (m *ServiceManager) probeManagedLifecycle(ctx context.Context, ms *managedService, timeout time.Duration) {
	isAlive := func() bool {
		select {
		case <-ms.exited:
			return false
		default:
		}
		ms.mu.Lock()
		defer ms.mu.Unlock()
		return ms.record.Status == "starting" && !ms.stopping
	}
	ready, served, reason := waitForServiceReady(ctx, ms.record.Port, isAlive, timeout, defaultProbeInterval)
	if !ready {
		if reason == "timeout" {
			m.handleManagedStartupTimeout(ms)
		}
		return
	}
	ms.mu.Lock()
	if ms.record.Status != "starting" || ms.stopping {
		ms.mu.Unlock()
		return
	}
	ms.record.Status, ms.record.State = "running", "running"
	if served != "" {
		ms.record.ServedModel = served
	}
	snap := ms.record
	_ = writeAtomicPrivateJSON(ms.receiptPath, snap)
	ms.mu.Unlock()
	m.emitServiceEvent(remote.EventServiceUpdated, snap)
}

func (m *ServiceManager) handleManagedStartupTimeout(ms *managedService) {
	ms.mu.Lock()
	if ms.record.Status != "starting" || ms.stopping {
		ms.mu.Unlock()
		return
	}
	ms.timingOut = true
	pid, ticks := ms.record.PID, ms.record.StartTicks
	ms.mu.Unlock()

	_ = m.receipts.terminateVerifiedProcess(context.Background(), pid, ticks, 2*time.Second)

	ms.mu.Lock()
	ms.timingOut = false
	if ms.stopping || ms.record.Status == "stopping" || ms.record.Status == "stopped" {
		ms.mu.Unlock()
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	ms.record.Status, ms.record.State, ms.record.Crashed = "exited", "exited", true
	ms.record.Error = "startup_timeout"
	ms.record.FinishedAt = &now
	ms.record.LogTail = sanitizedLogTail(ms.record.LogPath, 8)
	snap := ms.record
	_ = writeAtomicPrivateJSON(ms.receiptPath, snap)
	ms.mu.Unlock()
	m.emitServiceEvent(remote.EventServiceExited, snap)
}

// Stop terminates either a managed or adopted standalone service safely by PID + StartTicks.
func (m *ServiceManager) Stop(ctx context.Context, serviceID string, timeout time.Duration) (ServiceRecord, error) {
	id := strings.TrimSpace(serviceID)
	m.mu.Lock()
	ms := m.managed[id]
	adoptedCancel := m.adopted[id]
	delete(m.adopted, id)
	m.mu.Unlock()
	if adoptedCancel != nil {
		adoptedCancel()
	}
	if ms == nil {
		rec, err := m.receipts.StopService(ctx, id, timeout)
		if err == nil {
			m.emitServiceEvent(remote.EventServiceUpdated, rec)
		}
		return rec, err
	}
	return m.stopManagedService(ctx, ms, timeout)
}

func (m *ServiceManager) stopManagedService(ctx context.Context, ms *managedService, timeout time.Duration) (ServiceRecord, error) {
	ms.mu.Lock()
	ms.stopping = true
	ms.record.Status, ms.record.State = "stopping", "stopping"
	pid, ticks := ms.record.PID, ms.record.StartTicks
	cancelProbe := ms.probeCancel
	_ = writeAtomicPrivateJSON(ms.receiptPath, ms.record)
	ms.mu.Unlock()
	if cancelProbe != nil {
		cancelProbe()
	}
	if timeout <= 0 {
		timeout = defaultStopTimeout
	}
	alreadyExited := false
	select {
	case <-ms.exited:
		alreadyExited = true
	default:
	}
	if !alreadyExited {
		if err := m.receipts.terminateVerifiedProcess(ctx, pid, ticks, timeout); err != nil {
			return ServiceRecord{}, err
		}
		select {
		case <-ms.exited:
		case <-time.After(3 * time.Second):
			reason := "stop_wait_timeout"
			ms.mu.Lock()
			ms.record.ForcedTerminationReason = &reason
			_ = writeAtomicPrivateJSON(ms.receiptPath, ms.record)
			ms.mu.Unlock()
			return ServiceRecord{}, errors.New("service_stop_timeout")
		}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	ms.mu.Lock()
	ms.record.Status, ms.record.State, ms.record.Crashed = "stopped", "stopped", false
	ms.record.FinishedAt = &now
	ms.record.LogTail = sanitizedLogTail(ms.record.LogPath, 8)
	snap := ms.record
	_ = writeAtomicPrivateJSON(ms.receiptPath, snap)
	ms.mu.Unlock()
	m.emitServiceEvent(remote.EventServiceUpdated, snap)
	return snap, nil
}

func (m *ServiceManager) ensureAdoptedWatchers(records []ServiceRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	for _, rec := range records {
		if (rec.Status != "starting" && rec.Status != "running") || m.managed[rec.ServiceID] != nil || m.adopted[rec.ServiceID] != nil {
			continue
		}
		watchCtx, cancel := context.WithCancel(context.Background())
		m.adopted[rec.ServiceID] = cancel
		m.probeWG.Add(1)
		go func(r ServiceRecord) {
			defer m.probeWG.Done()
			defer m.removeAdoptedWatcher(r.ServiceID)
			m.watchAdoptedService(watchCtx, r)
		}(rec)
	}
}

func (m *ServiceManager) removeAdoptedWatcher(serviceID string) {
	m.mu.Lock()
	delete(m.adopted, serviceID)
	m.mu.Unlock()
}

func (m *ServiceManager) watchAdoptedService(ctx context.Context, rec ServiceRecord) {
	isAlive := func() bool { return m.receipts.isLiveIdentity(rec.PID, rec.StartTicks) }
	if rec.Status == "starting" {
		total := defaultReadyTimeout
		if rec.ReadyTimeout > 0 {
			total = time.Duration(rec.ReadyTimeout * float64(time.Second))
		}
		ready, served, reason := waitForServiceReady(ctx, rec.Port, isAlive, total, defaultProbeInterval)
		if ctx.Err() != nil {
			return
		}
		if !ready {
			if reason == "timeout" {
				_ = m.receipts.terminateVerifiedProcess(context.Background(), rec.PID, rec.StartTicks, 2*time.Second)
			}
			m.markAdoptedExited(rec.ServiceID, reason == "timeout")
			return
		}
		m.markAdoptedRunning(rec.ServiceID, served)
	}
	for sleepWithContext(ctx, defaultAdoptedInterval) {
		if !isAlive() {
			m.markAdoptedExited(rec.ServiceID, false)
			return
		}
	}
}

func (m *ServiceManager) markAdoptedRunning(serviceID, served string) {
	path, rec, err := m.receipts.readServiceReceipt(serviceID)
	if err != nil || rec.Status != "starting" {
		return
	}
	rec.Status, rec.State = "running", "running"
	if served != "" {
		rec.ServedModel = served
	}
	if writeAtomicPrivateJSON(path, rec) == nil {
		m.emitServiceEvent(remote.EventServiceUpdated, rec)
	}
}

func (m *ServiceManager) markAdoptedExited(serviceID string, timedOut bool) {
	path, rec, err := m.receipts.readServiceReceipt(serviceID)
	if err != nil || rec.Status == "stopped" || rec.Status == "exited" {
		return
	}
	wasRunning := rec.Status == "running"
	now := time.Now().UTC().Format(time.RFC3339)
	rec.Status, rec.State, rec.Crashed = "exited", "exited", true
	rec.FinishedAt = &now
	if timedOut {
		rec.Error = "startup_timeout"
	} else if rec.Error == "" {
		if wasRunning {
			rec.Error = "engine_exited"
		} else {
			rec.Error = "engine_start_failed"
		}
	}
	rec.LogTail = sanitizedLogTail(rec.LogPath, 8)
	if writeAtomicPrivateJSON(path, rec) == nil {
		m.emitServiceEvent(remote.EventServiceExited, rec)
	}
}

func (m *ServiceManager) emitServiceEvent(eventName string, rec ServiceRecord) {
	if m.onEvent == nil {
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	m.onEvent(remote.ControlV2Frame{
		Type:  remote.ControlV2FrameEvent,
		Event: eventName,
		Data:  raw,
	})
}
