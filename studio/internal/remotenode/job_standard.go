package remotenode

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"inferyard/internal/evidence"
	rt "inferyard/internal/runtime"
	"inferyard/studio/internal/remote"
)

func (m *JobManager) runStandardJob(
	ctx context.Context, jobDir string, params, record map[string]any,
) {
	jobID := stringField(record, "job_id")
	req, err := m.resolveStandardJobRequest(ctx, jobDir, jobID, params)
	if err != nil {
		m.finalizeStandardJobError(jobID, record, err, ctx.Err() != nil)
		return
	}
	res := m.execStandard(ctx, req)
	finalState := "failed"
	finalCode := res.ExitCode
	switch {
	case res.ExitCode == 0:
		finalState = "done"
	case res.ExitCode == 130 || ctx.Err() != nil:
		finalState = "cancelled"
		finalCode = 130
	}
	record["state"] = finalState
	record["status"] = finalState
	record["code"] = finalCode
	record["finished_at"] = time.Now().UTC().Format(time.RFC3339)
	if res.EvidenceDir != nil && *res.EvidenceDir != "" {
		record["evidence_dir"] = *res.EvidenceDir
		record["run_path"] = *res.EvidenceDir
	}
	if res.RunID != nil && *res.RunID != "" {
		record["run_id"] = *res.RunID
	}
	record["result"] = formatRunResultMap(req.Command, res)
	_ = m.saveJobRecord(jobID, record)
	m.emitJobEvent(remote.EventJobUpdated, record)
}

func (m *JobManager) resolveStandardJobRequest(
	ctx context.Context, jobDir, jobID string, params map[string]any,
) (preparedCommandRequest, error) {
	req, err := loadPreparedCommandRequest(jobDir)
	if err != nil {
		return preparedCommandRequest{}, err
	}
	if req != nil {
		return *req, nil
	}
	jobsRoot := filepath.Join(m.stateDir, jobsDirName)
	built, _, rpcErr := buildJobCommandRequest(ctx, jobsRoot, jobID, params, liveServiceRecordsMap(m.stateDir))
	if rpcErr != nil {
		return preparedCommandRequest{}, errors.New(rpcErr.Message)
	}
	if err := savePreparedCommandRequest(jobDir, built); err != nil {
		return preparedCommandRequest{}, err
	}
	reloaded, err := loadPreparedCommandRequest(jobDir)
	if err != nil || reloaded == nil {
		return built, err
	}
	return *reloaded, nil
}

func (m *JobManager) execStandard(ctx context.Context, req preparedCommandRequest) rt.RunResult {
	if m.execStandardFn != nil {
		return m.execStandardFn(ctx, req)
	}
	return executeStandardCommandRequest(ctx, req)
}

func executeStandardCommandRequest(ctx context.Context, req preparedCommandRequest) rt.RunResult {
	emitter := evidence.NewLiveEventEmitter(nil)
	emitter.SetWorkerMode(true)
	if req.Command == "resume" {
		return rt.ExecuteBatchRun(ctx, rt.BatchRunOptions{
			ResumeFrom:     req.FromRun,
			EndpointURL:    req.EndpointURL,
			ServerPID:      req.ServerPID,
			ServiceBinding: req.ServiceBindingPath,
			LiveEvents:     emitter,
		})
	}
	if req.FrozenPlan != "" {
		return rt.ExecuteBatchRun(ctx, rt.BatchRunOptions{
			PlanDir:        req.FrozenPlan,
			OutputRoot:     req.OutputRoot,
			EndpointURL:    req.EndpointURL,
			ServerPID:      req.ServerPID,
			ServiceBinding: req.ServiceBindingPath,
			LiveEvents:     emitter,
		})
	}
	if req.FromRun != "" {
		return rt.ExecuteSingleRun(ctx, rt.SingleRunOptions{
			RerunFrom:      req.FromRun,
			OutputRoot:     req.OutputRoot,
			EndpointURL:    req.EndpointURL,
			ServerPID:      req.ServerPID,
			ServiceBinding: req.ServiceBindingPath,
			LiveEvents:     emitter,
		})
	}
	cfgPath := req.ConfigPath
	if cfgPath == "" && req.Loaded != nil {
		cfgPath = req.Loaded.Source
	}
	return rt.ExecuteSingleRun(ctx, rt.SingleRunOptions{
		ConfigPath: cfgPath,
		Loaded:     req.Loaded,
		OutputRoot: req.OutputRoot,
		LiveEvents: emitter,
	})
}

func (m *JobManager) finalizeStandardJobError(jobID string, record map[string]any, err error, cancelled bool) {
	now := time.Now().UTC().Format(time.RFC3339)
	if cancelled || errors.Is(err, context.Canceled) {
		record["state"] = "cancelled"
		record["status"] = "cancelled"
		record["code"] = 130
	} else {
		record["state"] = "failed"
		record["status"] = "failed"
		record["code"] = 4
		msg := strings.TrimSpace(err.Error())
		if msg == "" {
			msg = "job_failed"
		}
		record["error"] = map[string]any{
			"code":        "job_failed",
			"message":     msg,
			"limitations": []string{},
		}
	}
	record["finished_at"] = now
	_ = m.saveJobRecord(jobID, record)
	m.emitJobEvent(remote.EventJobUpdated, record)
}

func formatRunResultMap(command string, res rt.RunResult) map[string]any {
	lims := res.Limitations
	if lims == nil {
		lims = []string{}
	}
	var runID any
	if res.RunID != nil {
		runID = *res.RunID
	}
	var evDir any
	if res.EvidenceDir != nil {
		evDir = *res.EvidenceDir
	}
	var details any
	if res.Details != nil {
		details = res.Details
	}
	return map[string]any{
		"command":      command,
		"status":       res.Status,
		"completeness": res.Completeness,
		"run_id":       runID,
		"evidence_dir": evDir,
		"limitations":  lims,
		"details":      details,
	}
}
