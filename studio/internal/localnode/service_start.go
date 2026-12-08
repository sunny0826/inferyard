package localnode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

type spawnedProcess struct {
	cmd   *exec.Cmd
	pid   int64
	ticks int64
}

func (d *Daemon) startService(clientID, clientKind string, params StartServiceParams) (ServiceRecord, error) {
	if err := validateStartParams(params); err != nil {
		return ServiceRecord{}, err
	}
	if err := d.reserveServiceStart(params.ServiceID); err != nil {
		return ServiceRecord{}, err
	}

	var spawned *spawnedProcess
	committed := false
	defer func() {
		d.releaseServiceStart(params.ServiceID)
		if !committed && spawned != nil {
			cleanupOrphanChild(d.ops, spawned.cmd, spawned.pid, spawned.ticks)
		}
	}()

	var err error
	spawned, err = d.spawnChildProcess(params)
	if err != nil {
		return ServiceRecord{}, err
	}

	rec := newServiceRecord(clientID, clientKind, params, spawned.pid, spawned.ticks)
	if err := d.persistServiceRecord(rec); err != nil {
		return ServiceRecord{}, err
	}

	ms, snapshot, err := d.commitStartedService(params, clientID, rec)
	if err != nil {
		d.markServiceAborted(params.ServiceID)
		return ServiceRecord{}, err
	}
	committed = true
	d.watchChildProcess(spawned, params.ServiceID, ms.reaped)
	return snapshot, nil
}

func validateStartParams(params StartServiceParams) error {
	if params.ServiceID == "" || params.Cmd == "" {
		return fmt.Errorf("service_id and cmd are required")
	}
	if params.Retention != RetentionKeepOnExit && params.Retention != RetentionStopWithOwner {
		return fmt.Errorf("invalid retention: %q", params.Retention)
	}
	return nil
}

func (d *Daemon) reserveServiceStart(serviceID string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.closed {
		return fmt.Errorf("daemon is shutting down")
	}
	if _, reserved := d.starting[serviceID]; reserved {
		return fmt.Errorf("%w: %s", ErrServiceStarting, serviceID)
	}
	if _, exists := d.services[serviceID]; exists {
		return fmt.Errorf("%w: %s", ErrServiceAlreadyRunning, serviceID)
	}
	d.starting[serviceID] = struct{}{}
	return nil
}

func (d *Daemon) releaseServiceStart(serviceID string) {
	d.mu.Lock()
	delete(d.starting, serviceID)
	d.mu.Unlock()
}

func (d *Daemon) spawnChildProcess(params StartServiceParams) (*spawnedProcess, error) {
	cmd := exec.Command(params.Cmd, params.Args...)
	if len(params.Env) > 0 {
		cmd.Env = append(os.Environ(), params.Env...)
	}
	if err := d.ops.isolate(cmd); err != nil {
		return nil, fmt.Errorf("isolate child process: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start child process: %w", err)
	}
	pid := int64(cmd.Process.Pid)
	ticks, err := d.ops.readTicks(pid)
	if err != nil || ticks <= 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("read started process ticks: %w", err)
	}
	return &spawnedProcess{cmd: cmd, pid: pid, ticks: ticks}, nil
}

func newServiceRecord(clientID, clientKind string, params StartServiceParams, pid, ticks int64) ServiceRecord {
	now := nowRFC3339()
	return ServiceRecord{
		ServiceID:     params.ServiceID,
		OwnerClientID: clientID,
		OwnerKind:     clientKind,
		Cmd:           params.Cmd,
		Args:          append([]string(nil), params.Args...),
		PID:           pid,
		StartTicks:    ticks,
		Retention:     params.Retention,
		State:         ServiceStateRunning,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}

func (d *Daemon) persistServiceRecord(rec ServiceRecord) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := d.store.UpsertService(ctx, rec)
	cancel()
	if err != nil {
		return fmt.Errorf("persist service: %w", err)
	}
	return nil
}

func (d *Daemon) commitStartedService(params StartServiceParams, clientID string, rec ServiceRecord) (*managedService, ServiceRecord, error) {
	leases := make(map[string]struct{})
	if params.AcquireLease {
		leases[clientID] = struct{}{}
	}
	ms := &managedService{
		rec:    rec,
		leases: leases,
		reaped: make(chan struct{}),
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.closed {
		return nil, ServiceRecord{}, fmt.Errorf("daemon is shutting down")
	}
	d.services[params.ServiceID] = ms
	delete(d.starting, params.ServiceID)
	return ms, snapshotService(ms), nil
}

func (d *Daemon) markServiceAborted(serviceID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = d.store.UpdateServiceState(ctx, serviceID, ServiceStateStopped, nowRFC3339())
	cancel()
}

func (d *Daemon) watchChildProcess(spawned *spawnedProcess, serviceID string, reaped chan struct{}) {
	go func() {
		_ = spawned.cmd.Wait()
		close(reaped)
		d.onChildReaped(serviceID, spawned.pid, spawned.ticks)
	}()
}

func (d *Daemon) onChildReaped(serviceID string, pid, ticks int64) {
	d.mu.Lock()
	if d.closing || d.closed {
		d.mu.Unlock()
		return
	}
	ms, ok := d.services[serviceID]
	if !ok || ms.stopping || ms.rec.PID != pid || ms.rec.StartTicks != ticks {
		d.mu.Unlock()
		return
	}
	updatedAt := nowRFC3339()
	ms.rec.State = ServiceStateExited
	ms.rec.UpdatedAt = updatedAt
	delete(d.services, serviceID)
	d.dbUpdateWG.Add(1)
	d.mu.Unlock()
	defer d.dbUpdateWG.Done()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = d.store.UpdateServiceState(ctx, serviceID, ServiceStateExited, updatedAt)
	cancel()
}
