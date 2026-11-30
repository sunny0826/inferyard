package core

import (
	"context"
	"log"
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
	resumePath := ""
	if it.Status == SweepItemRunning {
		resumePath = it.RunPath
	}
	it.Status, it.Error, it.LogTail, it.Round = SweepItemRunning, nil, nil, sweepParamRound
	if it.StartedAt == "" {
		it.StartedAt = now()
	}
	if !s.persistSweep(rec) {
		return sweepItemAbort
	}
	if resumePath != "" && t.RunComplete(resumePath) {
		return s.finishSweepReport(ctx, t, rec, it)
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
	taskID, apiErr := s.startSweepRun(ctx, t, rec, ready, it, resumePath)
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

func (s *Service) startSweepRun(ctx context.Context, t sweepTarget, rec *SweepRecord, svc EngineState, it *SweepItem, resumePath string) (string, *ApiError) {
	if resumePath != "" {
		taskID, apiErr := t.ResumeRun(rec.ID, svc, resumePath)
		if apiErr == nil {
			return taskID, nil
		}
		if apiErr.Code != "not_found" && !(apiErr.Code == "conflict" && apiErr.Details["reason"] == "not_resumable") {
			return "", apiErr
		}
		log.Printf("sweep %s: item %d not resumable (%s), rerunning", rec.ID, it.Index, apiErr.Code)
		it.RunPath = ""
	}
	return t.StartRun(ctx, rec.ID, svc, it.Request, rec.ReasoningMode)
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

// waitSweepRun polls to a terminal task; on cancel it stops the run and keeps whatever RunPath it produced.
func (s *Service) waitSweepRun(ctx context.Context, t sweepTarget, rec *SweepRecord, it *SweepItem) (RunTask, sweepItemOutcome) {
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
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (s *Service) awaitSweepRunTerminal(t sweepTarget, taskID string) (RunTask, bool) {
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
		time.Sleep(200 * time.Millisecond)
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
