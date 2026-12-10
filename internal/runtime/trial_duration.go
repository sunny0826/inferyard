package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/evidence"
)

// TrialDeadline enforces the frozen per-trial or single-run wall-clock budget.
type TrialDeadline struct {
	startedAt      time.Time
	allowedSeconds float64
	single         bool
	reason         string
	nowFn          func() time.Time

	expired   atomic.Bool
	mu        sync.Mutex
	execution *TrialRequests
	cancel    context.CancelFunc
}

// NewTrialDeadline builds a wall-clock deadline tracker matching trial_lifecycle.py:TrialDeadline.
func NewTrialDeadline(startedAt time.Time, allowedSeconds float64, profile *SingleProfile) *TrialDeadline {
	reason := "trial_wall_budget_exhausted"
	var nowFn func() time.Time
	if profile != nil {
		reason = "single_wall_budget_exhausted"
		nowFn = profile.Now
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &TrialDeadline{
		startedAt:      startedAt,
		allowedSeconds: allowedSeconds,
		single:         profile != nil,
		reason:         reason,
		nowFn:          nowFn,
	}
}

// Reason returns the stop reason used when the wall budget expires.
func (d *TrialDeadline) Reason() string { return d.reason }

// Expired reports whether the deadline expired.
func (d *TrialDeadline) Expired() bool { return d.expired.Load() }

// SetExecution binds the active TrialRequests so budget expiration annotates cancellation_reason.
func (d *TrialDeadline) SetExecution(exec *TrialRequests) {
	d.mu.Lock()
	d.execution = exec
	if d.expired.Load() && exec != nil {
		exec.SetCancellationReason(d.reason)
	}
	d.mu.Unlock()
}

// Expire marks the deadline expired, updates execution cancellation_reason, and cancels the trial context.
func (d *TrialDeadline) Expire() {
	d.expired.Store(true)
	d.mu.Lock()
	exec := d.execution
	cancel := d.cancel
	d.mu.Unlock()
	if exec != nil {
		exec.SetCancellationReason(d.reason)
	}
	if cancel != nil {
		cancel()
	}
}

// Check synchronously checks whether elapsed wall time has reached allowedSeconds.
func (d *TrialDeadline) Check() error {
	if d.nowFn().Sub(d.startedAt).Seconds() >= d.allowedSeconds {
		d.Expire()
		return context.Canceled
	}
	return nil
}

// Start creates a derived cancellable context and fires Expire() when allowedSeconds elapses.
func (d *TrialDeadline) Start(ctx context.Context) (context.Context, func()) {
	trialCtx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	d.cancel = cancel
	d.mu.Unlock()

	rem := d.allowedSeconds - d.nowFn().Sub(d.startedAt).Seconds()
	if rem < 0 {
		rem = 0
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		timer := time.NewTimer(durationFromSeconds(rem))
		defer timer.Stop()
		select {
		case <-stopCh:
		case <-ctx.Done():
		case <-timer.C:
			if ctx.Err() == nil {
				d.Expire()
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(stopCh)
			cancel()
			<-doneCh
		})
	}
	return trialCtx, stop
}

// DurationRequestFunc sends one request inside a duration window.
type DurationRequestFunc func(ctx context.Context, index int, caseID string, deadlineNS, drainDeadlineNS int64) (map[string]any, error)

// RunDuration executes a bounded duration window protocol matching trial_lifecycle.py:run_duration.
func RunDuration(
	ctx context.Context,
	protocol map[string]any,
	caseOrder []string,
	request DurationRequestFunc,
	emit func(kind string, data map[string]any) error,
	clock func() int64,
) (map[string]any, error) {
	if clock == nil {
		clock = adapters.MonotonicNS
	}
	if asString(protocol["kind"]) != "duration" || len(caseOrder) == 0 {
		return nil, evidence.NewEvidenceError("duration_protocol_required")
	}
	protoIDs := toStringSlice(protocol["case_ids"])
	if hasDup(caseOrder) || !sameStringSet(caseOrder, protoIDs) {
		return nil, evidence.NewEvidenceError("duration_case_order_mismatch")
	}
	durSec, _ := asFloat64(protocol["duration_seconds"])
	drainSec, _ := asFloat64(protocol["drain_timeout_seconds"])
	maxReqs, _ := strictInt64(protocol["max_requests"])
	start := clock()
	deadline := start + int64(durSec*1e9)
	drainDeadline := deadline + int64(drainSec*1e9)
	if deadline <= start || drainDeadline <= deadline {
		return nil, evidence.NewEvidenceError("duration_below_clock_resolution")
	}
	state := map[string]any{
		"start_ns":              start,
		"admission_deadline_ns": deadline,
		"drain_deadline_ns":     drainDeadline,
		"request_limit":         maxReqs,
	}
	if err := emit("duration_started", state); err != nil {
		return nil, err
	}
	completed, started, reason := int64(0), int64(0), "interrupted"
	var runErr error
	func() {
		defer func() {
			closedErr := emit("duration_closed", map[string]any{
				"reason":             reason,
				"returned_requests":  started,
				"completed_requests": completed,
				"closed_ns":          clock(),
			})
			if runErr == nil && closedErr != nil {
				runErr = closedErr
			}
		}()
		for clock() < deadline {
			if started >= maxReqs {
				reason = "request_limit_reached"
				return
			}
			remNS := drainDeadline - clock()
			if remNS < 0 {
				remNS = 0
			}
			reqCtx, reqCancel := context.WithTimeout(ctx, time.Duration(remNS))
			res, err := request(reqCtx, int(started), caseOrder[int(started)%len(caseOrder)], deadline, drainDeadline)
			reqCancel()
			if err != nil {
				if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
					reason = "drain_deadline_exceeded"
					return
				}
				runErr = err
				return
			}
			if res == nil {
				if clock() < deadline {
					runErr = evidence.NewEvidenceError("duration_request_skipped_before_deadline")
					return
				}
				reason = "duration_elapsed"
				return
			}
			started++
			if asString(res["execution_state"]) == "completed" {
				completed++
			}
			if clock() > drainDeadline {
				reason = "drain_deadline_exceeded"
				return
			}
		}
		reason = "duration_elapsed"
	}()
	if runErr != nil {
		return nil, runErr
	}
	out := compactCopyMap(state)
	out["reason"] = reason
	out["returned_requests"] = started
	out["completed_requests"] = completed
	out["window_completed"] = reason == "duration_elapsed" && clock() >= deadline
	return out, nil
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, x := range a {
		set[x] = true
	}
	for _, y := range b {
		if !set[y] {
			return false
		}
	}
	return true
}
