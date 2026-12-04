package core

import (
	"context"
	"log"
	"slices"
	"strings"
	"time"
)

type sweepItemOutcome int

const (
	sweepItemNext sweepItemOutcome = iota
	sweepItemCancelled
	sweepItemAbort
)

func failSweepItem(it *SweepItem, apiErr *ApiError) {
	it.Status, it.Error, it.FinishedAt = SweepItemFailed, apiErr, now()
}

// redactLogTail redacts the tail as one text so multi-line secrets such as PEM blocks are caught.
func redactLogTail(lines []string) []string {
	return extractCleanTailLines(strings.Join(lines, "\n"), len(lines))
}

// upgradeExclusivity never lets a later, emptier observation downgrade a recorded "external".
func upgradeExclusivity(current, next string) string {
	if next == "" {
		return current
	}
	if current == "" {
		return next
	}
	return mergeExclusivityStatus(current, next)
}

func (s *Service) persistOutcome(rec *SweepRecord, outcome sweepItemOutcome) sweepItemOutcome {
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	return outcome
}

func (s *Service) runSweepItem(ctx context.Context, t sweepTarget, rec *SweepRecord, i int) (outcome sweepItemOutcome) {
	it := &rec.Items[i]
	if it.Status == SweepItemRunning && it.RunPath != "" {
		complete, apiErr := t.RunComplete(it.RunPath)
		if ctx.Err() != nil {
			return sweepItemCancelled
		}
		if apiErr != nil {
			log.Printf("sweep %s: item %d completeness unknown: %s", rec.ID, it.Index, apiErr.Code)
			return sweepItemAbort
		}
		if complete {
			return s.finishSweepReport(ctx, t, rec, it)
		}
	}
	resetSweepItemRun(it)
	it.Status, it.StartedAt = SweepItemRunning, now()
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	svc, command, apiErr := t.StartService(ctx, rec.ID, it.Request)
	if apiErr != nil {
		if ctx.Err() != nil {
			return sweepItemCancelled
		}
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	it.Command, it.ServiceID = command, svc.ServiceID
	defer func() {
		if !s.stopSweepService(t, rec, it, svc.ServiceID) {
			outcome = sweepItemAbort
		}
	}()
	if ctx.Err() != nil {
		return sweepItemCancelled
	}
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	ready, apiErr := t.WaitReady(ctx, svc.ServiceID)
	if ctx.Err() != nil {
		return sweepItemCancelled
	}
	if apiErr != nil {
		it.LogTail = redactLogTail(t.LogTail(svc.ServiceID))
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	taskID, apiErr := t.StartRun(ctx, rec.ID, ready, it.Request, rec.ReasoningMode)
	if apiErr != nil {
		if ctx.Err() != nil {
			return sweepItemCancelled
		}
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	it.TaskID = taskID
	if !s.persistSweep(rec) {
		t.CancelRun(taskID)
		final, _ := s.awaitSweepRunTerminal(t, taskID)
		s.noteSweepTask(rec, it, final)
		return sweepItemAbort
	}
	task, result := s.waitSweepRun(ctx, t, rec, it)
	if result != sweepItemNext {
		return result
	}
	if task.State != "done" || task.Error != nil || task.Exit == nil || task.Exit.ExitCode != 0 || str(task.Exit.Completeness) != "complete" || it.RunPath == "" {
		failure := task.Error
		if failure == nil {
			failure = Err("run_incomplete")
		}
		it.LogTail = redactLogTail(t.LogTail(svc.ServiceID))
		failSweepItem(it, failure)
		return s.persistOutcome(rec, sweepItemNext)
	}
	return s.finishSweepReport(ctx, t, rec, it)
}

// finishSweepReport builds the single-run report; on cancel or shutdown the item stays running with its RunPath.
func (s *Service) finishSweepReport(ctx context.Context, t sweepTarget, rec *SweepRecord, it *SweepItem) sweepItemOutcome {
	result, apiErr := t.Report(ctx, it.RunPath)
	if ctx.Err() != nil {
		return sweepItemCancelled
	}
	it.ReportPath = result.ReportPath
	if it.RunID == "" {
		it.RunID = result.RunID
	}
	it.Exclusivity = upgradeExclusivity(it.Exclusivity, result.Exclusivity)
	if apiErr != nil {
		failSweepItem(it, apiErr)
		return s.persistOutcome(rec, sweepItemNext)
	}
	metrics := result.Metrics
	it.Metrics, it.Status, it.FinishedAt = &metrics, SweepItemDone, now()
	return s.persistOutcome(rec, sweepItemNext)
}

// resetSweepItemRun clears a partial attempt while retaining prior run identifiers for history attribution.
func resetSweepItemRun(it *SweepItem) {
	if it.TaskID != "" && !slices.Contains(it.PriorTaskIDs, it.TaskID) {
		it.PriorTaskIDs = append(it.PriorTaskIDs, it.TaskID)
	}
	if it.RunID != "" && !slices.Contains(it.PriorRunIDs, it.RunID) {
		it.PriorRunIDs = append(it.PriorRunIDs, it.RunID)
	}
	if it.RunPath != "" && !slices.Contains(it.PriorRunPaths, it.RunPath) {
		it.PriorRunPaths = append(it.PriorRunPaths, it.RunPath)
	}
	it.Error, it.LogTail, it.Metrics = nil, nil, nil
	it.Command, it.ServiceID, it.TaskID, it.RunID, it.RunPath, it.ReportPath, it.Exclusivity = nil, "", "", "", "", "", ""
}

func (s *Service) noteSweepTask(rec *SweepRecord, it *SweepItem, task RunTask) bool {
	if id := str(task.RunId); id != "" {
		it.RunID = id
	}
	it.Exclusivity = upgradeExclusivity(it.Exclusivity, task.Exclusivity)
	if path := str(task.RunPath); path != "" && path != it.RunPath {
		it.RunPath = path
		return s.persistSweep(rec)
	}
	return true
}

// waitSweepRun awaits a terminal task via event wakeup + fallback ticker; on cancel it stops the run and keeps RunPath.
func (s *Service) waitSweepRun(ctx context.Context, t sweepTarget, rec *SweepRecord, it *SweepItem) (RunTask, sweepItemOutcome) {
	var wake <-chan struct{}
	if s != nil && s.Bus != nil {
		var unsub func()
		wake, unsub, _ = s.Bus.Subscribe()
		defer unsub()
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		task, ok := t.RunTask(it.TaskID)
		if !ok {
			return RunTask{State: "failed", Error: Err("run_incomplete")}, sweepItemNext
		}
		if !s.noteSweepTask(rec, it, task) {
			t.CancelRun(it.TaskID)
			s.awaitSweepRunTerminal(t, it.TaskID)
			return task, sweepItemAbort
		}
		if terminal(task.State) {
			if ctx.Err() != nil && task.State == "cancelled" {
				return task, sweepItemCancelled
			}
			return task, sweepItemNext
		}
		select {
		case <-ctx.Done():
			t.CancelRun(it.TaskID)
			final, stopped := s.awaitSweepRunTerminal(t, it.TaskID)
			s.noteSweepTask(rec, it, final)
			if !stopped {
				failSweepItem(it, Err("run_stop_timeout"))
				s.persistSweep(rec)
				return final, sweepItemAbort
			}
			return final, sweepItemCancelled
		case <-wake:
		case <-ticker.C:
		}
	}
}

func (s *Service) awaitSweepRunTerminal(t sweepTarget, taskID string) (RunTask, bool) {
	var wake <-chan struct{}
	if s != nil && s.Bus != nil {
		var unsub func()
		wake, unsub, _ = s.Bus.Subscribe()
		defer unsub()
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(sweepStopTimeout)
	for {
		task, ok := t.RunTask(taskID)
		if !ok || terminal(task.State) {
			return task, true
		}
		if time.Now().After(deadline) {
			log.Printf("sweep: run %s did not stop within %s", taskID, sweepStopTimeout)
			return task, false
		}
		select {
		case <-wake:
		case <-ticker.C:
		}
	}
}

// stopSweepService stops the item's own service; a process that will not exit fails the item.
func (s *Service) stopSweepService(t sweepTarget, rec *SweepRecord, it *SweepItem, serviceID string) bool {
	stopCtx, cancel := context.WithTimeout(context.Background(), sweepStopTimeout)
	defer cancel()
	apiErr := t.StopService(stopCtx, rec.ID, serviceID)
	if apiErr == nil {
		return true
	}
	log.Printf("sweep %s: stop %s failed: %s", rec.ID, serviceID, apiErr.Code)
	if it.Status != SweepItemFailed {
		failSweepItem(it, apiErr)
	}
	s.persistSweep(rec)
	return false
}
