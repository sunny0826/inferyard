package runtime

import (
	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

var validBatchStates = map[string]bool{
	"finished":                     true,
	"resumed_subset":               true,
	"awaiting_handoff":             true,
	"resume_required":              true,
	"duration_requires_new_window": true,
	"budget_exhausted":             true,
	"capacity_scan_stopped":        true,
	"comparison_history_stopped":   true,
	"interrupted":                  true,
	"blocked":                      true,
	"error":                        true,
}

func latestWorkloadTrial(plan map[string]any, runs []*analysis.BatchRun, workloadID string) *analysis.TrialData {
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		if r == nil || r.Trial == nil {
			continue
		}
		tid := asString(r.Trial.Run["trial_id"])
		for _, t := range asMapSlice(plan["trials"]) {
			if asString(t["trial_id"]) == tid && asString(t["workload_id"]) == workloadID {
				return r.Trial
			}
		}
	}
	return nil
}

func hasUnscorableRequest(reqs []map[string]any) bool {
	for _, req := range reqs {
		if asString(req["quality_state"]) == "unscorable" {
			return true
		}
		if sc := asMap(req["score"]); sc != nil && asString(sc["quality_state"]) == "unscorable" {
			return true
		}
	}
	return false
}

func formatBatchRunResult(outcome BatchOutcome) (RunResult, error) {
	if !validBatchStates[outcome.State] {
		return RunResult{}, evidence.NewEvidenceError("invalid_batch_state")
	}
	trials := make([]*analysis.TrialData, 0, len(outcome.Runs))
	runPaths := make([]string, 0, len(outcome.Runs))
	for _, r := range outcome.Runs {
		if r != nil && r.Trial != nil {
			trials = append(trials, r.Trial)
			runPaths = append(runPaths, r.Path)
		}
	}
	progress, err := analysis.PlanProgress(outcome.Plan, trials)
	if err != nil {
		return RunResult{}, err
	}
	complete := len(progress) > 0
	for _, t := range progress {
		if asString(t["status"]) != "complete" {
			complete = false
			break
		}
	}
	code := outcome.Code
	if code == 0 {
		for _, td := range trials {
			if hasUnscorableRequest(td.Requests) {
				code = 3
				break
			}
		}
	}
	rem, err := RemainingBudget(outcome.Plan, PlanHistory{Root: outcome.Root, Runs: outcome.Runs})
	if err != nil {
		return RunResult{}, err
	}
	var latest *analysis.BatchRun
	if len(outcome.Runs) > 0 {
		latest = outcome.Runs[len(outcome.Runs)-1]
	}
	details := map[string]any{
		"plan_sha256":                   outcome.Plan["plan_sha256"],
		"trials":                        progress,
		"remaining_wall_budget_seconds": rem,
		"next_trial":                    outcome.NextTrial,
		"runs":                          runPaths,
		"last_stop_reason":              nil,
	}
	if asString(asMap(outcome.Plan["experiment"])["profile"]) == "context-speed.v1" {
		details["next_results_command"] = []string{"inferyard", "speed-results", "--batch", outcome.Root}
	} else {
		rep, rErr := analysis.ComputeRepetitionMetrics(outcome.Plan, trials)
		if rErr != nil {
			return RunResult{}, rErr
		}
		details["repetition_metrics"] = rep
	}
	if latest != nil && latest.Trial != nil {
		details["last_stop_reason"] = latest.Trial.Summary["stop_reason"]
		for k, v := range backendDetailsFromRunDir(latest.Path) {
			details[k] = v
		}
	}
	if outcome.ComparisonStop != nil {
		details["comparison_stop"] = outcome.ComparisonStop
	}
	var runIDPtr *string
	if latest != nil && latest.Trial != nil {
		if rid := asString(latest.Trial.Run["run_id"]); rid != "" {
			runIDPtr = &rid
		}
	}
	rootCopy := outcome.Root
	completeness := "incomplete"
	lims := []string{"experiment_incomplete"}
	if complete {
		completeness = "complete"
		lims = []string{}
	}
	return RunResult{
		ExitCode: code, Status: outcome.State, Completeness: completeness,
		RunID: runIDPtr, EvidenceDir: &rootCopy, Limitations: lims, Details: details,
		Stderr: outcome.Stderr,
	}, nil
}
