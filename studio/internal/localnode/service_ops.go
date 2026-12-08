package localnode

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

func (d *Daemon) acquireLease(clientID, serviceID string) (LeaseResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	ms, ok := d.services[serviceID]
	if !ok || ms.stopping || ms.rec.State != ServiceStateRunning {
		return LeaseResult{}, fmt.Errorf("%w: %s", ErrServiceNotRunning, serviceID)
	}
	ms.leases[clientID] = struct{}{}
	return LeaseResult{
		ServiceID:    serviceID,
		LeaseHolders: sortedLeaseKeys(ms.leases),
	}, nil
}

func (d *Daemon) releaseLease(clientID, serviceID string) (LeaseResult, error) {
	var target *stopTarget
	var holders []string

	d.mu.Lock()
	ms, ok := d.services[serviceID]
	if !ok {
		d.mu.Unlock()
		return LeaseResult{}, fmt.Errorf("%w: %s", ErrServiceNotRunning, serviceID)
	}
	delete(ms.leases, clientID)
	holders = sortedLeaseKeys(ms.leases)
	if ms.pendingStop && len(ms.leases) == 0 && !ms.stopping {
		ms.stopping = true
		target = &stopTarget{
			serviceID:  ms.rec.ServiceID,
			pid:        ms.rec.PID,
			startTicks: ms.rec.StartTicks,
			reaped:     ms.reaped,
		}
	}
	d.mu.Unlock()

	if target != nil {
		if _, err := d.executeStop(*target); err != nil {
			return LeaseResult{ServiceID: serviceID, LeaseHolders: holders}, err
		}
		return LeaseResult{ServiceID: serviceID, LeaseHolders: holders, Stopped: true}, nil
	}
	return LeaseResult{ServiceID: serviceID, LeaseHolders: holders, Stopped: false}, nil
}

func (d *Daemon) stopService(serviceID string) (ServiceRecord, error) {
	if target, ok, err := d.claimStopTarget(serviceID); err != nil {
		return ServiceRecord{}, err
	} else if ok {
		return d.executeStop(target)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	rec, found, err := d.store.GetService(ctx, serviceID)
	cancel()
	if err != nil {
		return ServiceRecord{}, err
	}
	if !found {
		return ServiceRecord{}, fmt.Errorf("%w: %s", ErrServiceNotFound, serviceID)
	}
	if rec.State != ServiceStateRunning {
		return rec, nil
	}
	return d.executeStop(stopTarget{
		serviceID:  rec.ServiceID,
		pid:        rec.PID,
		startTicks: rec.StartTicks,
	})
}

func (d *Daemon) claimStopTarget(serviceID string) (stopTarget, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, reserved := d.starting[serviceID]; reserved {
		return stopTarget{}, false, fmt.Errorf("%w: %s", ErrServiceStarting, serviceID)
	}
	ms, ok := d.services[serviceID]
	if !ok {
		return stopTarget{}, false, nil
	}
	if ms.stopping {
		return stopTarget{}, false, fmt.Errorf("service already stopping: %s", serviceID)
	}
	ms.stopping = true
	return stopTarget{
		serviceID:  ms.rec.ServiceID,
		pid:        ms.rec.PID,
		startTicks: ms.rec.StartTicks,
		reaped:     ms.reaped,
	}, true, nil
}

func (d *Daemon) handleDisconnect(clientID, clientKind string, stopOwned, unexpectedEOF bool) (ClientDisconnectResult, error) {
	targets := d.collectDisconnectStops(clientID, stopOwned, unexpectedEOF)
	res := ClientDisconnectResult{}
	for _, target := range targets {
		if _, err := d.executeStop(target); err == nil {
			res.StoppedServiceIDs = append(res.StoppedServiceIDs, target.serviceID)
		}
	}

	if stopOwned && clientKind == ClientKindStudio {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cancelled, err := d.store.CancelQueuedJobsByOwner(ctx, clientID, nowRFC3339())
		cancel()
		if err != nil {
			return res, err
		}
		res.CancelledJobIDs = cancelled
	}
	return res, nil
}

func (d *Daemon) collectDisconnectStops(clientID string, stopOwned, unexpectedEOF bool) []stopTarget {
	var targets []stopTarget
	// Evaluate lease release + owner retention stop conditions in ONE critical section.
	d.mu.Lock()
	for _, ms := range d.services {
		delete(ms.leases, clientID)
		if ms.rec.OwnerClientID == clientID && ms.rec.Retention == RetentionStopWithOwner && (stopOwned || unexpectedEOF) {
			ms.pendingStop = true
		}
		if ms.pendingStop && len(ms.leases) == 0 && !ms.stopping {
			ms.stopping = true
			targets = append(targets, stopTarget{
				serviceID:  ms.rec.ServiceID,
				pid:        ms.rec.PID,
				startTicks: ms.rec.StartTicks,
				reaped:     ms.reaped,
			})
		}
	}
	d.mu.Unlock()

	sort.Slice(targets, func(i, j int) bool { return targets[i].serviceID < targets[j].serviceID })
	return targets
}

func (d *Daemon) executeStop(target stopTarget) (ServiceRecord, error) {
	err := VerifyAndStop(d.ops, target.pid, target.startTicks, target.reaped)
	newState := ServiceStateStopped
	if errors.Is(err, ErrIdentityUnverified) {
		newState = ServiceStateIdentityUnverified
	} else if err != nil {
		d.mu.Lock()
		if ms, ok := d.services[target.serviceID]; ok {
			ms.stopping = false
		}
		d.mu.Unlock()
		return ServiceRecord{}, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	storeErr := d.store.UpdateServiceState(ctx, target.serviceID, newState, nowRFC3339())
	rec, _, getErr := d.store.GetService(ctx, target.serviceID)
	cancel()

	d.mu.Lock()
	delete(d.services, target.serviceID)
	d.mu.Unlock()

	if err != nil {
		return rec, err
	}
	if storeErr != nil {
		return rec, storeErr
	}
	return rec, getErr
}

func (d *Daemon) listServices() ([]ServiceRecord, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	records, err := d.store.ListServices(ctx)
	cancel()
	if err != nil {
		return nil, err
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	for i := range records {
		if ms, ok := d.services[records[i].ServiceID]; ok {
			records[i].Adopted = ms.rec.Adopted
			records[i].LeaseHolders = sortedLeaseKeys(ms.leases)
		}
	}
	return records, nil
}

func snapshotService(ms *managedService) ServiceRecord {
	rec := ms.rec
	rec.Args = append([]string(nil), ms.rec.Args...)
	rec.LeaseHolders = sortedLeaseKeys(ms.leases)
	return rec
}

func sortedLeaseKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
