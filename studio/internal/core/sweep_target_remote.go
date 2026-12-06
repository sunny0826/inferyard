package core

import (
	"context"
	"slices"
	"strings"
	"time"
)

const (
	remoteSweepPoll        = 500 * time.Millisecond
	remoteSweepListGrace   = 30 * time.Second
	remoteSweepReportGrace = 60 * time.Second
)

type remoteSweepTarget struct {
	s      *Service
	nodeID string
}

func (t remoteSweepTarget) Online() bool {
	snap, apiErr := t.s.Node(t.nodeID)
	return apiErr == nil && snap.Online
}

func (t remoteSweepTarget) PreflightItem(req StandaloneStartRequest) *ApiError {
	if _, _, apiErr := t.s.sweepsRootDir(); apiErr != nil {
		return apiErr
	}
	snap, apiErr := t.s.onlineNode(t.nodeID)
	if apiErr != nil {
		return apiErr
	}
	_, _, _, _, _, _, _, apiErr = resolveRemoteServiceAssets(snap, req)
	return apiErr
}

func (t remoteSweepTarget) PlanItems(base StandaloneStartRequest, axes []SweepAxis) ([]SweepPlanItem, *ApiError) {
	plan, apiErr := t.s.PlanSweepOn(t.nodeID, SweepPlanRequest{Base: base, Axes: axes})
	return plan.Items, apiErr
}

func (t remoteSweepTarget) StartService(ctx context.Context, sweepID string, req StandaloneStartRequest) (EngineState, []string, *ApiError) {
	st, apiErr := t.s.startRemoteService(withSweepCaller(ctx, sweepID), t.nodeID, req, false)
	if apiErr != nil || len(st.Command) == 0 || validateEngineArgsCredentials(st.Command) != nil {
		return st, nil, apiErr
	}
	return st, slices.Clone(st.Command), nil
}

func findRemoteService(snap NodeSnapshot, serviceID string) (EngineState, bool) {
	for _, svc := range snap.Services {
		if svc.ServiceID == serviceID {
			return svc, true
		}
	}
	return EngineState{}, false
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (t remoteSweepTarget) WaitReady(ctx context.Context, serviceID string) (EngineState, *ApiError) {
	missingSince := time.Now()
	for {
		snap, apiErr := t.s.onlineNode(t.nodeID)
		if apiErr != nil {
			return EngineState{}, apiErr
		}
		st, ok := findRemoteService(snap, serviceID)
		switch {
		case !ok && time.Since(missingSince) > remoteSweepListGrace:
			return EngineState{}, Err("engine_start_failed")
		case !ok:
		case st.State == "running":
			return st, nil
		case st.State != "starting":
			if st.Error != nil {
				return st, st.Error
			}
			return st, Err("engine_start_failed")
		default:
			missingSince = time.Now()
		}
		if !sleepCtx(ctx, remoteSweepPoll) {
			return st, Err("cancelled")
		}
	}
}

func (t remoteSweepTarget) LogTail(serviceID string) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	text, apiErr := t.s.GetNodeServiceLogs(ctx, t.nodeID, serviceID, 40)
	if apiErr != nil || strings.TrimSpace(text) == "" {
		return nil
	}
	return strings.Split(strings.TrimRight(text, "\n"), "\n")
}

func (t remoteSweepTarget) StartRun(ctx context.Context, sweepID string, svc EngineState, req StandaloneStartRequest, reasoning string) (string, *ApiError) {
	task, apiErr := t.s.StartNodeCandidateBenchmark(withSweepCaller(ctx, sweepID), t.nodeID, RemoteCandidateBenchmarkRequest{
		ModelName: req.Model, EngineName: req.Engine, Bundles: []string{SweepBundle}, ContextSize: req.ContextSize,
		ReasoningMode: reasoning, ReuseServiceID: svc.ServiceID,
	})
	return task.TaskId, apiErr
}

func (t remoteSweepTarget) job(match func(RemoteNodeJob) bool) (RemoteNodeJob, bool, *ApiError) {
	snap, apiErr := t.s.onlineNode(t.nodeID)
	if apiErr != nil {
		return RemoteNodeJob{}, false, apiErr
	}
	for _, j := range snap.Jobs {
		if match(j) {
			return j, true, nil
		}
	}
	return RemoteNodeJob{}, false, nil
}

func (t remoteSweepTarget) RunTask(taskID string) (RunTask, bool) {
	j, ok, apiErr := t.job(func(j RemoteNodeJob) bool { return j.Task.TaskId == taskID })
	return withRemoteExit(j), ok && apiErr == nil
}

func withRemoteExit(j RemoteNodeJob) RunTask {
	task := j.Task
	if task.State != "done" || task.Exit != nil {
		return task
	}
	completeness := j.Completeness
	if completeness == "" && j.RemoteReportID != "" {
		completeness = "complete"
	}
	if completeness != "" {
		task.Exit = &RunExit{ExitCode: 0, Completeness: &completeness}
	}
	return task
}

func (t remoteSweepTarget) CancelRun(taskID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = t.s.CancelNodeBenchmark(ctx, t.nodeID, taskID)
}

func byRunPath(runPath string) func(RemoteNodeJob) bool {
	return func(j RemoteNodeJob) bool { return runPath != "" && str(j.Task.RunPath) == runPath }
}

func remoteJobComplete(j RemoteNodeJob) bool {
	task := withRemoteExit(j)
	return task.State == "done" && task.Exit != nil && task.Exit.ExitCode == 0 && str(task.Exit.Completeness) == "complete"
}

func (t remoteSweepTarget) RunComplete(runPath string) (bool, *ApiError) {
	j, ok, apiErr := t.job(byRunPath(runPath))
	if apiErr != nil {
		return false, apiErr
	}
	return ok && remoteJobComplete(j) && j.RemoteReportID != "", nil
}

func (t remoteSweepTarget) Report(ctx context.Context, runPath string) (sweepReport, *ApiError) {
	deadline := time.Now().Add(remoteSweepReportGrace)
	var j RemoteNodeJob
	for {
		found, ok, apiErr := t.job(byRunPath(runPath))
		if apiErr != nil {
			return sweepReport{}, apiErr
		}
		if ok && found.RemoteReportID != "" {
			j = found
			break
		}
		if time.Now().After(deadline) {
			return sweepReport{}, reportUnreadable()
		}
		if !sleepCtx(ctx, remoteSweepPoll) {
			return sweepReport{}, Err("cancelled")
		}
	}
	out := sweepReport{ReportPath: RemoteReportReference(t.nodeID, j.RemoteReportID), Exclusivity: j.Task.Exclusivity}
	if !t.s.hasCachedRemoteReport(t.nodeID, j.RemoteReportID) {
		if _, apiErr := t.s.SyncNodeReport(ctx, t.nodeID, j.RemoteReportID); apiErr != nil {
			return out, apiErr
		}
	}
	idx, apiErr := t.s.RemoteReportIndex(t.nodeID, j.RemoteReportID)
	if apiErr != nil {
		return out, apiErr
	}
	if idx == nil || len(idx.Runs) != 1 {
		return out, reportUnreadable()
	}
	out.RunID, out.Metrics = idx.Runs[0].Source.RunID, metricsForReportRun(idx.Runs[0])
	return out, nil
}

func (t remoteSweepTarget) StopService(ctx context.Context, sweepID, serviceID string) *ApiError {
	if _, apiErr := t.s.StopNodeService(withSweepCaller(ctx, sweepID), t.nodeID, serviceID); apiErr != nil && apiErr.Code != "not_found" {
		return apiErr
	}
	for {
		snap, apiErr := t.s.onlineNode(t.nodeID)
		if apiErr != nil {
			return apiErr
		}
		if st, ok := findRemoteService(snap, serviceID); !ok || !isActiveServiceState(st.State) {
			return nil
		}
		if !sleepCtx(ctx, remoteSweepPoll) {
			return Err("engine_stop_failed")
		}
	}
}

func (s *Service) stopRemoteServicesForSweep(ctx context.Context, nodeID, sweepID string) *ApiError {
	snap, apiErr := s.onlineNode(nodeID)
	if apiErr != nil {
		return apiErr
	}
	t := remoteSweepTarget{s: s, nodeID: nodeID}
	for _, svc := range snap.Services {
		if isActiveServiceState(svc.State) {
			if apiErr := t.StopService(ctx, sweepID, svc.ServiceID); apiErr != nil {
				return apiErr
			}
		}
	}
	return nil
}

func (s *Service) cancelOwnLeftoverRuns(t sweepTarget, rec SweepRecord) {
	if isLocalNode(rec.NodeID) {
		return
	}
	for _, it := range rec.Items {
		for _, id := range append([]string{it.TaskID}, it.PriorTaskIDs...) {
			if task, ok := t.RunTask(id); id != "" && ok && !terminal(task.State) {
				t.CancelRun(id)
				s.awaitSweepRunTerminal(t, id)
			}
		}
	}
}
