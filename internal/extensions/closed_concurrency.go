package extensions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

// ClosedAdapter is the multi-slot transport contract required by RunClosed.
type ClosedAdapter interface {
	Slots(ctx context.Context) ([]map[string]any, error)
	Infer(ctx context.Context, caseID string, slot int) (map[string]any, error)
	WaitIdle(ctx context.Context, slot int, timeout time.Duration) (bool, error)
}

// ClientCapacity captures conservative load-client CPU and scheduler-lag evidence across
// a closed concurrency cohort, matching closed_concurrency.py:ClientCapacity.
type ClientCapacity struct {
	beginNS      int64
	cpuBeginNS   int64
	clockNS      func() int64
	clockID      string
	startTicksFn func(pid int) (int64, error)

	mu      sync.Mutex
	lags    []int64
	started bool
	closed  bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

// NewClientCapacity constructs a ClientCapacity recorder anchored at the current monotonic/CPU clocks.
func NewClientCapacity(clockNS func() int64, bootIDFn func() (string, error), startTicksFn func(int) (int64, error)) (*ClientCapacity, error) {
	clk := resolveClock(clockNS)
	clockID, err := resolveClockID(bootIDFn)
	if err != nil {
		return nil, err
	}
	if startTicksFn == nil {
		startTicksFn = platforms.ProcessStartTicks
	}
	return &ClientCapacity{
		beginNS:      clk(),
		cpuBeginNS:   processCPUNS(),
		clockNS:      clk,
		clockID:      clockID,
		startTicksFn: startTicksFn,
		stopCh:       make(chan struct{}),
		doneCh:       make(chan struct{}),
	}, nil
}

// Start begins sampling 5ms scheduler lag ticks in a background goroutine.
func (c *ClientCapacity) Start() {
	c.mu.Lock()
	if c.started || c.closed {
		c.mu.Unlock()
		return
	}
	c.started = true
	c.mu.Unlock()

	go func() {
		defer close(c.doneCh)
		const tick = 5 * time.Millisecond
		for {
			expected := c.clockNS() + int64(tick)
			timer := time.NewTimer(tick)
			select {
			case <-c.stopCh:
				timer.Stop()
				return
			case <-timer.C:
			}
			lag := c.clockNS() - expected
			if lag < 0 {
				lag = 0
			}
			c.mu.Lock()
			c.lags = append(c.lags, lag)
			c.mu.Unlock()
		}
	}()
}

// Close stops lag sampling and returns the frozen client_capacity proof map.
func (c *ClientCapacity) Close() map[string]any {
	c.mu.Lock()
	alreadyClosed := c.closed
	started := c.started
	c.closed = true
	if !alreadyClosed {
		close(c.stopCh)
	}
	c.mu.Unlock()

	if started {
		<-c.doneCh
	}
	c.mu.Lock()
	lags := append([]int64(nil), c.lags...)
	c.mu.Unlock()

	var maxLag any
	if len(lags) > 0 {
		m := lags[0]
		for _, l := range lags[1:] {
			if l > m {
				m = l
			}
		}
		maxLag = m
	}
	pid := os.Getpid()
	ticks, _ := c.startTicksFn(pid)
	cpuDelta := processCPUNS() - c.cpuBeginNS
	if cpuDelta < 0 {
		cpuDelta = 0
	}
	return map[string]any{
		"begin_ns":              c.beginNS,
		"end_ns":                c.clockNS(),
		"client_pid":            int64(pid),
		"process_start_ticks":   ticks,
		"clock_id":              c.clockID,
		"process_cpu_ns":        cpuDelta,
		"event_loop_samples":    int64(len(lags)),
		"max_event_loop_lag_ns": maxLag,
	}
}

type closedQueueItem struct {
	index  int
	caseID string
}

// RunClosed executes a bounded closed-concurrency cohort across [0..concurrency-1] slots,
// matching closed_concurrency.py:run_closed.
func RunClosed(
	ctx context.Context,
	spec map[string]any,
	adapter ClosedAdapter,
	emit EmitFunc,
	stopCh <-chan struct{},
	triggerStop func(),
	clockNS func() int64,
) ([]map[string]any, error) {
	if err := validateClosedSpec(spec); err != nil {
		return nil, err
	}
	clk := resolveClock(clockNS)
	caseIDs, _ := toStringSlice(spec["case_ids"])
	conc64, _ := strictInt64(spec["concurrency"])
	conc := int(conc64)
	timeoutSec, _ := strictFiniteFloat(spec["timeout_seconds"])
	drainSec, _ := strictFiniteFloat(spec["drain_timeout_seconds"])
	maxWallSec, _ := strictFiniteFloat(spec["max_wall_seconds"])
	reqTimeout := time.Duration(timeoutSec * float64(time.Second))
	drainTimeout := time.Duration(drainSec * float64(time.Second))
	wallTimeout := time.Duration(maxWallSec * float64(time.Second))

	slots, err := adapter.Slots(ctx)
	if err != nil {
		return nil, err
	}
	if len(slots) < conc {
		return nil, evidence.NewEvidenceError("closed_verified_idle_slots_required")
	}
	for _, s := range slots {
		if asBool(s["is_processing"]) {
			return nil, evidence.NewEvidenceError("closed_verified_idle_slots_required")
		}
	}
	for i := 0; i < conc; i++ {
		if id, ok := strictInt64(slots[i]["id"]); !ok || id != int64(i) {
			return nil, evidence.NewEvidenceError("closed_slot_identity_invalid")
		}
	}

	localStop := make(chan struct{})
	var stopOnce sync.Once
	signalStop := func() {
		stopOnce.Do(func() { close(localStop) })
		if triggerStop != nil {
			triggerStop()
		}
	}
	isStopped := func() bool {
		select {
		case <-localStop:
			return true
		default:
		}
		if stopCh != nil {
			select {
			case <-stopCh:
				return true
			default:
			}
		}
		return ctx.Err() != nil
	}

	if stopCh != nil {
		go func() {
			select {
			case <-stopCh:
				stopOnce.Do(func() { close(localStop) })
			case <-localStop:
			}
		}()
	}

	rows := make([]map[string]any, len(caseIDs))
	queue := make([]closedQueueItem, len(caseIDs))
	for i, cid := range caseIDs {
		rows[i] = map[string]any{"case_id": cid, "state": "not_executed"}
		queue[i] = closedQueueItem{index: i, caseID: cid}
	}

	var (
		qMu      sync.Mutex
		rowsMu   sync.Mutex
		errMu    sync.Mutex
		firstErr error
	)
	recordErr := func(e error) {
		if e == nil {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		errMu.Unlock()
		signalStop()
	}
	popNext := func() (closedQueueItem, bool) {
		qMu.Lock()
		defer qMu.Unlock()
		if isStopped() || len(queue) == 0 {
			return closedQueueItem{}, false
		}
		item := queue[0]
		queue = queue[1:]
		return item, true
	}

	wallTimer := time.AfterFunc(wallTimeout, signalStop)
	defer wallTimer.Stop()

	var wg sync.WaitGroup
	wg.Add(conc)
	for slot := 0; slot < conc; slot++ {
		go func(slotID int) {
			defer wg.Done()
			available := clk()
			for {
				item, ok := popNext()
				if !ok {
					return
				}
				start := clk()
				delay := start - available
				if delay < 0 {
					delay = 0
				}
				row := map[string]any{
					"case_id":           item.caseID,
					"request_id":        fmt.Sprintf("closed-%d", item.index),
					"slot_id":           int64(slotID),
					"send_ns":           start,
					"dispatch_delay_ns": delay,
					"state":             "invalid",
					"protocol_complete": false,
					"quality_pass":      nil,
					"idle_confirmed":    false,
				}
				if emit != nil {
					if eErr := emit("request_started", deepCopyMap(row)); eErr != nil {
						recordErr(eErr)
						return
					}
				}
				reqCtx, cancelReq := context.WithTimeout(ctx, reqTimeout)
				stopWatchDone := make(chan struct{})
				go func() {
					select {
					case <-localStop:
						cancelReq()
					case <-stopWatchDone:
					}
				}()

				res, inferErr := adapter.Infer(reqCtx, item.caseID, slotID)
				close(stopWatchDone)
				cancelReq()

				if inferErr == nil {
					for k, v := range res {
						row[k] = v
					}
					if asString(row["state"]) != "completed" {
						signalStop()
					}
				} else {
					switch {
					case errors.Is(ctx.Err(), context.Canceled):
						row["state"] = "cancelled"
						row["error"] = "caller_cancelled"
					case isStopped() && !errors.Is(reqCtx.Err(), context.DeadlineExceeded):
						row["state"] = "cancelled"
						row["error"] = "cancelled"
					case errors.Is(reqCtx.Err(), context.DeadlineExceeded) || errors.Is(inferErr, context.DeadlineExceeded):
						row["state"] = "failed"
						row["error"] = "timeout"
					default:
						row["state"] = "failed"
						row["error"] = "adapter_failure"
					}
					signalStop()
				}

				endNS := clk()
				if endNS <= start {
					endNS = start + 1
				}
				row["end_ns"] = endNS
				// Confirm drain using an uncancelled timeout context so drain evidence is captured even after stop.
				drainCtx, cancelDrain := context.WithTimeout(context.Background(), drainTimeout)
				idle, idleErr := adapter.WaitIdle(drainCtx, slotID, drainTimeout)
				cancelDrain()
				row["idle_confirmed"] = idleErr == nil && idle
				if !asBool(row["idle_confirmed"]) {
					signalStop()
				}
				drainEndNS := clk()
				if drainEndNS < endNS {
					drainEndNS = endNS
				}
				row["drain_end_ns"] = drainEndNS
				rowsMu.Lock()
				rows[item.index] = row
				rowsMu.Unlock()
				if emit != nil {
					if eErr := emit("request_finished", deepCopyMap(row)); eErr != nil {
						recordErr(eErr)
						return
					}
				}
				available = clk()
			}
		}(slot)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return rows, nil
}
