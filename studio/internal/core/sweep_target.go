package core

import (
	"context"
	"time"
)

type sweepReport struct {
	ReportPath, RunID, Exclusivity string
	Metrics                        ReportCompareMetrics
}

// sweepTarget is the node a sweep runs on; tests inject a fake.
type sweepTarget interface {
	StartService(ctx context.Context, sweepID string, req StandaloneStartRequest) (EngineState, []string, *ApiError)
	WaitReady(ctx context.Context, serviceID string) (EngineState, *ApiError)
	LogTail(serviceID string) []string
	StartRun(ctx context.Context, sweepID string, svc EngineState, req StandaloneStartRequest, reasoning string) (string, *ApiError)
	ResumeRun(sweepID string, svc EngineState, runPath string) (string, *ApiError)
	RunTask(taskID string) (RunTask, bool)
	CancelRun(taskID string)
	RunComplete(runPath string) bool
	Report(ctx context.Context, runPath string) (sweepReport, *ApiError)
	StopService(ctx context.Context, sweepID, serviceID string) *ApiError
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

// RunComplete trusts only a sealed, complete scan result; an early-stop manifest is not enough.
func (t localSweepTarget) RunComplete(runPath string) bool {
	h, apiErr := t.s.scan(t.s.userSettings())
	if apiErr != nil {
		return false
	}
	runs := h.StandaloneRuns
	for _, b := range h.Batches {
		runs = append(runs, b.Runs...)
	}
	for _, r := range runs {
		if r.Path == runPath {
			return r.Sealed && r.Status == "complete" && str(r.Completeness) == "complete"
		}
	}
	return false
}

func (t localSweepTarget) Report(ctx context.Context, runPath string) (sweepReport, *ApiError) {
	summary, apiErr := t.s.createReport(ctx, CreateReportRequest{RunPaths: []string{runPath}})
	if apiErr != nil {
		return sweepReport{}, apiErr
	}
	out := sweepReport{ReportPath: summary.Path, Exclusivity: t.s.ReportExclusivity(summary.Path)}
	report, apiErr := t.s.ReportIndex(summary.Path)
	if apiErr != nil {
		return out, apiErr
	}
	if len(report.Runs) != 1 {
		return out, reportUnreadable()
	}
	out.RunID, out.Metrics = report.Runs[0].Source.RunID, metricsForReportRun(report.Runs[0])
	return out, nil
}

func (t localSweepTarget) StopService(ctx context.Context, sweepID, serviceID string) *ApiError {
	return t.s.stopManagedServiceAndWait(ctx, serviceID, sweepID)
}
