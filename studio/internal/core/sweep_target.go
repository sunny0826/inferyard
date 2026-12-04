package core

import (
	"cmp"
	"context"
	"os"
	"time"
)

type sweepReport struct {
	ReportPath, RunID, Exclusivity string
	Metrics                        ReportCompareMetrics
}

// sweepTarget is the node a sweep runs on; tests inject a fake.
type sweepTarget interface {
	Online() bool
	PreflightItem(req StandaloneStartRequest) *ApiError
	PlanItems(base StandaloneStartRequest, axes []SweepAxis) ([]SweepPlanItem, *ApiError)
	StartService(ctx context.Context, sweepID string, req StandaloneStartRequest) (EngineState, []string, *ApiError)
	WaitReady(ctx context.Context, serviceID string) (EngineState, *ApiError)
	LogTail(serviceID string) []string
	StartRun(ctx context.Context, sweepID string, svc EngineState, req StandaloneStartRequest, reasoning string) (string, *ApiError)
	RunTask(taskID string) (RunTask, bool)
	CancelRun(taskID string)
	RunComplete(runPath string) (bool, *ApiError)
	Report(ctx context.Context, runPath string) (sweepReport, *ApiError)
	StopService(ctx context.Context, sweepID, serviceID string) *ApiError
}

type localSweepTarget struct{ s *Service }

func (localSweepTarget) Online() bool { return true }

func (t localSweepTarget) PreflightItem(req StandaloneStartRequest) *ApiError {
	if _, _, apiErr := t.s.sweepsRootDir(); apiErr != nil {
		return apiErr
	}
	reg := t.s.registry()
	eng, ok := findRegistryEntry(reg.engines, req.Engine)
	if !ok {
		return Err("not_found")
	}
	if engPath := cmp.Or(eng.path, eng.engine.Path); engPath != "" {
		if _, err := os.Stat(engPath); err != nil {
			return Err("not_found")
		}
	}
	if eng.installation != "" {
		if _, err := os.Stat(eng.installation); err != nil {
			return Err("not_found")
		}
		exe, ok := expectedEngineExecutable(eng)
		if !ok || exe == "" {
			return Err("not_found")
		}
		if _, err := os.Stat(exe); err != nil {
			return Err("not_found")
		}
	}
	model, ok := findRegistryEntry(reg.models, req.Model)
	if !ok || !model.model.Available {
		return Err("not_found")
	}
	modelPath := cmp.Or(model.path, model.model.Path)
	if modelPath == "" {
		return Err("not_found")
	}
	if _, err := os.Stat(modelPath); err != nil {
		return Err("not_found")
	}
	return nil
}

func (t localSweepTarget) PlanItems(base StandaloneStartRequest, axes []SweepAxis) ([]SweepPlanItem, *ApiError) {
	plan, apiErr := t.s.PlanSweep(SweepPlanRequest{Base: base, Axes: axes})
	return plan.Items, apiErr
}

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
	var wake <-chan struct{}
	if t.s != nil && t.s.Bus != nil {
		var unsub func()
		wake, unsub, _ = t.s.Bus.Subscribe()
		defer unsub()
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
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
		case <-wake:
		case <-ticker.C:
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
func (t localSweepTarget) RunComplete(runPath string) (bool, *ApiError) {
	h, apiErr := t.s.scan(t.s.userSettings())
	if apiErr != nil {
		return false, apiErr
	}
	runs := h.StandaloneRuns
	for _, b := range h.Batches {
		runs = append(runs, b.Runs...)
	}
	for _, r := range runs {
		if r.Path == runPath {
			return r.Sealed && r.Status == "complete" && str(r.Completeness) == "complete", nil
		}
	}
	if _, err := os.Lstat(runPath); !os.IsNotExist(err) {
		return false, Err("run_unreadable")
	}
	return false, nil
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
