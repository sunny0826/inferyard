package core

import (
	"context"
	"time"
)

// sweepTarget is the node a sweep runs on; tests inject a fake.
type sweepTarget interface {
	StartService(ctx context.Context, sweepID string, req StandaloneStartRequest) (EngineState, []string, *ApiError)
	WaitReady(ctx context.Context, serviceID string) (EngineState, *ApiError)
	LogTail(serviceID string) []string
	StartRun(ctx context.Context, sweepID string, svc EngineState, req StandaloneStartRequest, reasoning string) (string, *ApiError)
	ResumeRun(sweepID string, svc EngineState, runPath string) (string, *ApiError)
	RunTask(taskID string) (RunTask, bool)
	CancelRun(taskID string)
	Report(runPath string) (string, ReportCompareMetrics, *ApiError)
	StopService(ctx context.Context, serviceID string) *ApiError
}

type localSweepTarget struct{ s *Service }

func (t localSweepTarget) StartService(ctx context.Context, sweepID string, req StandaloneStartRequest) (EngineState, []string, *ApiError) {
	state, startup, apiErr := t.s.startStandalone(ctx, req, sweepID)
	if apiErr != nil {
		return state, nil, apiErr
	}
	if startup.Path == "" {
		return state, nil, Err("engine_candidate_mismatch")
	}
	return state, append([]string{startup.Path}, startup.Args...), nil
}

func (t localSweepTarget) WaitReady(ctx context.Context, serviceID string) (EngineState, *ApiError) {
	for {
		st, ok := t.s.ManagedService(serviceID)
		switch {
		case !ok:
			return EngineState{}, Err("engine_start_failed")
		case st.State == "running":
			return st, nil
		case st.State != "starting":
			if st.Error != nil {
				return st, st.Error
			}
			return st, Err("engine_start_failed")
		}
		select {
		case <-ctx.Done():
			return st, Err("cancelled")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (t localSweepTarget) LogTail(serviceID string) []string {
	tail, _ := t.s.ServiceLogTail(serviceID, 40)
	return tail
}

func (t localSweepTarget) StartRun(ctx context.Context, sweepID string, svc EngineState, req StandaloneStartRequest, reasoning string) (string, *ApiError) {
	candidates, apiErr := t.s.PrepareLocalCandidates(ctx, LocalCandidateRequest{
		ModelName: req.Model, EngineName: req.Engine, Bundles: []string{SweepBundle},
		ServicePID: svc.Pid, Endpoint: svc.Endpoint, ReasoningMode: reasoning,
	})
	if apiErr != nil {
		return "", apiErr
	}
	existing := svc
	tasks, apiErr := t.s.StartCandidateRuns(CandidateRunsRequest{Candidates: candidates, AllowSingleBundle: true, ExistingService: &existing, SweepID: sweepID})
	if apiErr != nil {
		return "", apiErr
	}
	if len(tasks) != 1 {
		return "", Err("candidate_mismatch")
	}
	return tasks[0].TaskId, nil
}

func (t localSweepTarget) ResumeRun(sweepID string, svc EngineState, runPath string) (string, *ApiError) {
	endpoint, pid := svc.Endpoint, svc.Pid
	task, apiErr := t.s.Resume(ResumeRunRequest{FromRun: runPath, EndpointUrl: &endpoint, ServerPid: &pid, SweepID: sweepID})
	if apiErr != nil {
		return "", apiErr
	}
	return task.TaskId, nil
}

func (t localSweepTarget) RunTask(taskID string) (RunTask, bool) {
	for _, task := range t.s.RunTasks() {
		if task.TaskId == taskID {
			return task, true
		}
	}
	return RunTask{}, false
}

func (t localSweepTarget) CancelRun(taskID string) { _, _ = t.s.CancelRun(taskID) }

func (t localSweepTarget) Report(runPath string) (string, ReportCompareMetrics, *ApiError) {
	summary, apiErr := t.s.CreateReport(CreateReportRequest{RunPaths: []string{runPath}})
	if apiErr != nil {
		return "", ReportCompareMetrics{}, apiErr
	}
	report, apiErr := t.s.ReportIndex(summary.Path)
	if apiErr != nil {
		return summary.Path, ReportCompareMetrics{}, apiErr
	}
	if len(report.Runs) != 1 {
		return summary.Path, ReportCompareMetrics{}, reportUnreadable()
	}
	return summary.Path, metricsForReportRun(report.Runs[0]), nil
}

func (t localSweepTarget) StopService(ctx context.Context, serviceID string) *ApiError {
	return t.s.StopManagedServiceAndWait(ctx, serviceID)
}
