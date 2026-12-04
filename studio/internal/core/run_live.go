package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/evidence"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	liveProgressInterval      = 50 * time.Millisecond
	fallbackDiscoveryInterval = 25 * time.Millisecond
	fallbackTailInterval      = 200 * time.Millisecond
)

type liveEventInbox struct {
	mu     sync.Mutex
	events []inferyard.LiveEvent
	wake   chan struct{}
}

func newLiveEventInbox() *liveEventInbox {
	return &liveEventInbox{wake: make(chan struct{}, 1)}
}

func (q *liveEventInbox) push(ev inferyard.LiveEvent) {
	q.mu.Lock()
	q.events = append(q.events, ev)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *liveEventInbox) drain() []inferyard.LiveEvent {
	q.mu.Lock()
	if len(q.events) == 0 {
		q.mu.Unlock()
		return nil
	}
	out := q.events
	q.events = nil
	q.mu.Unlock()
	return out
}

func readDirNames(root string) map[string]bool {
	out := map[string]bool{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		out[entry.Name()] = true
	}
	return out
}

func discoverNewRunOutsideLock(root string, beforeNames map[string]bool) (evidence.Run, bool) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return evidence.Run{}, false
	}
	for _, entry := range entries {
		if beforeNames[entry.Name()] || !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(root, entry.Name())
		if run, err := readLayout2Run(candidate, ""); err == nil {
			return run, true
		}
		if _, err := os.Lstat(filepath.Join(candidate, "batch.json")); err == nil {
			if _, err := readRegularJSONObject(filepath.Join(candidate, "batch.json")); err == nil {
				runsDir := filepath.Join(candidate, "runs")
				subEntries, subErr := os.ReadDir(runsDir)
				if subErr == nil {
					for _, sub := range subEntries {
						if sub.IsDir() {
							if run, err := readLayout2Run(filepath.Join(runsDir, sub.Name()), candidate); err == nil {
								return run, true
							}
						}
					}
				}
			}
		}
	}
	return evidence.Run{}, false
}

func recordFromRawRow(raw json.RawMessage) (evidence.Record, bool) {
	if len(raw) == 0 {
		return evidence.Record{}, false
	}
	var rec evidence.Record
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Seq <= 0 {
		return evidence.Record{}, false
	}
	rec.Raw = append(json.RawMessage(nil), raw...)
	return rec, true
}

func (s *Service) executeStandardRun(t *runEntry) {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.mu.Lock()
	t.cancel = cancel
	if t.Task.State == "cancelling" {
		cancel()
	}
	s.mu.Unlock()
	if t.local != nil {
		defer s.cleanupCancelledCandidate(ctx, t)
		if failure := s.prepareCandidateRun(ctx, t); failure != nil {
			s.finishCandidatePreparation(t, ctx, failure)
			return
		}
	}

	beforeNames := readDirNames(t.root)
	type execResult struct {
		out inferyard.Execution
		err error
	}
	done := make(chan execResult, 1)
	inbox := newLiveEventInbox()
	execCtx := inferyard.WithEventHandler(ctx, inbox.push)
	execArgs := s.executionArgsWithRecovery(t)
	exclusivity := s.startRunExclusivity(ctx, t)
	s.mu.Lock()
	t.commandActive = true
	s.mu.Unlock()
	go func() {
		out, e := s.exec(execCtx, t.binary, execArgs...)
		done <- execResult{out, e}
	}()

	curInterval := fallbackDiscoveryInterval
	ticker := time.NewTicker(curInterval)
	defer ticker.Stop()

	var flushTimer *time.Timer
	var flushCh <-chan time.Time
	defer func() {
		if flushTimer != nil {
			flushTimer.Stop()
		}
	}()

	var a *aggregate
	var ec, mc evidence.Cursor
	var lastEventSeq, lastMemSeq int64
	var streamedEvents, streamedMemory bool
	var tailErr error
	var lastProgress, lastResources time.Time
	var resourcePending []ResourceSample
	var pending bool

	bindRun := func(runPath, runID string, inputs json.RawMessage) {
		if a != nil {
			return
		}
		a = newAggregate(inputs)
		s.mu.Lock()
		t.Task.RunPath = ptr(runPath)
		t.Task.RunId = ptr(runID)
		if t.Task.State != "cancelling" {
			t.Task.State = "running"
		}
		t.Progress = cloneRunProgress(&a.Progress)
		s.state(t)
		s.mu.Unlock()
		if curInterval != fallbackTailInterval {
			curInterval = fallbackTailInterval
			ticker.Reset(curInterval)
		}
	}

	flushUpdates := func(force bool) {
		if a == nil {
			return
		}
		progSnap := cloneRunProgress(&a.Progress)
		publishProg := false
		if pending && (force || lastProgress.IsZero() || time.Since(lastProgress) >= liveProgressInterval) {
			publishProg = true
			pending = false
			lastProgress = time.Now()
			if flushTimer != nil {
				flushTimer.Stop()
				flushCh = nil
			}
		} else if pending && flushCh == nil {
			wait := liveProgressInterval - time.Since(lastProgress)
			if wait <= 0 {
				wait = time.Millisecond
			}
			if flushTimer == nil {
				flushTimer = time.NewTimer(wait)
			} else {
				flushTimer.Reset(wait)
			}
			flushCh = flushTimer.C
		}
		var publishRes []ResourceSample
		if len(resourcePending) > 0 && (force || lastResources.IsZero() || time.Since(lastResources) >= time.Second) {
			publishRes = resourcePending
			resourcePending = nil
			lastResources = time.Now()
		}
		s.mu.Lock()
		t.Progress = progSnap
		taskID := t.Task.TaskId
		runID := cloneValPtr(t.Task.RunId)
		s.mu.Unlock()
		if publishProg {
			_ = s.Bus.Publish("run.progress", map[string]any{"task_id": taskID, "run_id": runID, "progress": *progSnap})
		}
		if len(publishRes) > 0 {
			_ = s.Bus.Publish("run.resources", map[string]any{"task_id": taskID, "points": publishRes})
		}
	}

	applyPoints := func(points []ResourceSample) {
		if len(points) == 0 {
			return
		}
		s.mu.Lock()
		t.Resources = appendResources(t.Resources, points)
		s.mu.Unlock()
		resourcePending = appendResources(resourcePending, points)
	}

	processLive := func(force bool) {
		evs := inbox.drain()
		if len(evs) == 0 && !force {
			return
		}
		for _, ev := range evs {
			switch ev.Kind {
			case inferyard.LiveEventRunCreated:
				if a == nil && ev.RunPath != "" {
					if run, err := readLayout2Run(ev.RunPath, ""); err == nil {
						id := ev.RunID
						if id == "" {
							id = run.ID
						}
						bindRun(ev.RunPath, id, run.Inputs)
					}
				}
			case inferyard.LiveEventTrialEvent:
				if a == nil {
					if newRun, ok := discoverNewRunOutsideLock(t.root, beforeNames); ok {
						bindRun(newRun.Path, newRun.ID, newRun.Inputs)
					}
				}
				if a != nil {
					if rec, ok := recordFromRawRow(ev.Row); ok && rec.Seq > lastEventSeq {
						lastEventSeq = rec.Seq
						streamedEvents = true
						a.events([]evidence.Record{rec})
						pending = true
					}
				}
			case inferyard.LiveEventMemorySample:
				if a == nil {
					if newRun, ok := discoverNewRunOutsideLock(t.root, beforeNames); ok {
						bindRun(newRun.Path, newRun.ID, newRun.Inputs)
					}
				}
				if a != nil {
					if rec, ok := recordFromRawRow(ev.Row); ok && rec.Seq > lastMemSeq {
						lastMemSeq = rec.Seq
						streamedMemory = true
						prevPhase := str(a.Progress.Phase)
						pts := a.resources([]evidence.Record{rec})
						if str(a.Progress.Phase) != prevPhase {
							pending = true
						}
						applyPoints(pts)
					}
				}
			}
		}
		flushUpdates(force)
	}

	pollFallback := func(force bool) {
		if a == nil {
			if newRun, ok := discoverNewRunOutsideLock(t.root, beforeNames); ok {
				bindRun(newRun.Path, newRun.ID, newRun.Inputs)
			}
		}
		if a == nil {
			return
		}
		s.mu.Lock()
		path := str(t.Task.RunPath)
		s.mu.Unlock()
		if path == "" {
			return
		}
		if !streamedEvents {
			rows, c, e := evidence.Tail(filepath.Join(path, "events.jsonl"), ec)
			if e != nil && !os.IsNotExist(e) {
				tailErr = e
				cancel()
				return
			}
			ec = c
			filtered := rows[:0]
			for _, r := range rows {
				if r.Seq > lastEventSeq {
					lastEventSeq = r.Seq
					filtered = append(filtered, r)
				}
			}
			if len(filtered) > 0 {
				a.events(filtered)
				pending = true
			}
		}
		if !streamedMemory {
			rows, c, e := evidence.Tail(filepath.Join(path, "memory.jsonl"), mc)
			if e != nil && !os.IsNotExist(e) {
				tailErr = e
				cancel()
				return
			}
			mc = c
			filtered := rows[:0]
			for _, r := range rows {
				if r.Seq > lastMemSeq {
					lastMemSeq = r.Seq
					filtered = append(filtered, r)
				}
			}
			if len(filtered) > 0 {
				prevPhase := str(a.Progress.Phase)
				pts := a.resources(filtered)
				if str(a.Progress.Phase) != prevPhase {
					pending = true
				}
				applyPoints(pts)
			}
		}
		flushUpdates(force)
	}

	var resultValue execResult
loop:
	for {
		select {
		case <-inbox.wake:
			processLive(false)
		case <-flushCh:
			flushCh = nil
			flushUpdates(true)
		case <-ticker.C:
			processLive(false)
			if a == nil || !streamedEvents || !streamedMemory {
				pollFallback(false)
			}
			exclusivity.poll(ctx, t)
		case resultValue = <-done:
			processLive(false)
			pollFallback(true)
			flushUpdates(true)
			break loop
		}
	}

	exclusivity.finish(t)
	s.finalizeStandardRun(ctx, t, a, tailErr, resultValue.out, resultValue.err)
}

func (s *Service) finalizeStandardRun(ctx context.Context, t *runEntry, a *aggregate, tailErr error, out inferyard.Execution, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t.commandActive = false
	t.Task.FinishedAt = ptr(now())
	r, parseErr := inferyard.Parse(out.Stdout)
	limits := r.Limitations
	if limits == nil {
		limits = []string{}
	}
	t.Task.Exit = &RunExit{ExitCode: int64(out.ExitCode), CliStatus: text(r.Status), Completeness: text(r.Completeness), Limitations: limits}
	if a != nil {
		t.Task.Exit.StopReason = a.stop
	}
	if t.Task.Exit.StopReason == nil {
		details := document(r.Details)
		t.Task.Exit.StopReason = text(details["stop_reason"])
		if t.Task.Exit.StopReason == nil {
			t.Task.Exit.StopReason = text(details["last_stop_reason"])
		}
	}
	if out.ExitCode == inferyard.ExitIncomplete {
		t.Task.Exit.Completeness = ptr("incomplete")
	}
	switch {
	case tailErr != nil:
		t.Task.State = "failed"
		t.Task.Error = Err("internal_error")
	case out.ExitCode == inferyard.ExitCancelled || ctx.Err() != nil:
		t.Task.State = "cancelled"
		if ctx.Err() != nil {
			t.Task.Exit.ExitCode = inferyard.ExitCancelled
		}
	case err != nil:
		t.Task.State = "failed"
		t.Task.Error = Err("internal_error")
	case out.ExitCode == inferyard.ExitComplete || out.ExitCode == inferyard.ExitIncomplete:
		if parseErr != nil {
			t.Task.State = "failed"
			t.Task.Error = Err("internal_error")
		} else {
			t.Task.State = "done"
		}
	default:
		t.Task.State = "failed"
		t.Task.Error = exitError(out, nil)
	}
	s.state(t)
}
