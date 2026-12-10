package progress

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

type runRecord struct {
	path    string
	data    *analysis.TrialData
	summary map[string]any
}

func loadRunRecords(ctx context.Context, workspace, resultsRoot string) ([]runRecord, error) {
	root := resultsRoot
	if root == "" {
		root = filepath.Join(workspace, "results")
	}
	info, err := os.Stat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, unreadableErr(err)
	}
	if !info.IsDir() {
		return nil, unreadableErr(errors.New("results root is not a directory"))
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		child := filepath.Join(root, entry.Name())
		if !isDir(child) {
			continue
		}
		runsDir := filepath.Join(child, "runs")
		if isDir(runsDir) {
			batchFile := filepath.Join(child, "batch.json")
			if pathExists(batchFile) {
				if _, err := readPrepJSON(batchFile); err != nil {
					return nil, err
				}
			}
			runEntries, err := os.ReadDir(runsDir)
			if err != nil {
				return nil, err
			}
			for _, re := range runEntries {
				rp := filepath.Join(runsDir, re.Name())
				if isDir(rp) {
					paths = append(paths, rp)
				}
			}
		} else if pathExists(filepath.Join(child, "inputs.json")) || pathExists(filepath.Join(child, "run.json")) {
			paths = append(paths, child)
		}
	}
	sort.Slice(paths, func(i, j int) bool {
		return comparePathParts(paths[i], paths[j]) < 0
	})

	records := make([]runRecord, 0, len(paths))
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := analysis.ReadTrial(p, analysis.ReadTrialOptions{AllowUnsealed: true})
		sealed := false
		if err == nil {
			sealed = data.ManifestSealed
		} else {
			var evErr *evidence.EvidenceError
			if !errors.As(err, &evErr) || pathExists(filepath.Join(p, "manifest.json")) {
				return nil, err
			}
			data, err = analysis.ReadUnsealedTrial(p)
			if err != nil {
				return nil, err
			}
			sealed = false
		}
		resolved, err := resolveNonStrict(p)
		if err != nil {
			return nil, err
		}
		complete := data.Summary["completeness"] == "complete"
		records = append(records, runRecord{
			path: p,
			data: data,
			summary: map[string]any{
				"path":     resolved,
				"complete": complete,
				"sealed":   sealed,
			},
		})
	}
	return records, nil
}

func groupRunsByPlan(matching []runRecord) ([][]runRecord, error) {
	byPlan := make(map[string][]runRecord)
	order := make([]string, 0)
	for _, rec := range matching {
		planSHA, ok := rec.data.Run["plan_sha256"].(string)
		if !ok {
			return nil, unreadableErr(errors.New("run plan_sha256 missing"))
		}
		if _, exists := byPlan[planSHA]; !exists {
			order = append(order, planSHA)
		}
		byPlan[planSHA] = append(byPlan[planSHA], rec)
	}
	groups := make([][]runRecord, 0, len(order))
	for _, key := range order {
		groups = append(groups, byPlan[key])
	}
	sort.SliceStable(groups, func(i, j int) bool {
		gi := groups[i]
		gj := groups[j]
		return filepath.Base(gi[len(gi)-1].path) < filepath.Base(gj[len(gj)-1].path)
	})
	return groups, nil
}

func isGroupComplete(group []runRecord) (bool, error) {
	trials := make([]*analysis.TrialData, len(group))
	for i, rec := range group {
		trials[i] = rec.data
	}
	prog, err := analysis.PlanProgress(group[0].data.Plan, trials)
	if err != nil {
		return false, err
	}
	for _, trial := range prog {
		if status, _ := trial["status"].(string); status != "complete" {
			return false, nil
		}
	}
	return true, nil
}

func unfinishedAttempt(group []runRecord) (*runRecord, error) {
	byTrial := make(map[string][]runRecord)
	for _, rec := range group {
		tid, ok := rec.data.Run["trial_id"].(string)
		if !ok {
			return nil, unreadableErr(errors.New("run trial_id missing"))
		}
		byTrial[tid] = append(byTrial[tid], rec)
	}
	rawTrials, ok := group[0].data.Plan["trials"].([]any)
	if !ok {
		return nil, unreadableErr(errors.New("plan trials missing"))
	}
	for _, rawTrial := range rawTrials {
		tm, ok := rawTrial.(map[string]any)
		if !ok {
			return nil, unreadableErr(errors.New("plan trial entry invalid"))
		}
		tid, ok := tm["trial_id"].(string)
		if !ok {
			return nil, unreadableErr(errors.New("plan trial_id missing"))
		}
		attempts := byTrial[tid]
		if len(attempts) == 0 {
			return nil, nil
		}
		last := attempts[len(attempts)-1]
		if last.data.Summary["completeness"] != "complete" {
			return &last, nil
		}
	}
	return nil, nil
}

func buildResumeCommand(path string, data *analysis.TrialData, bound map[string]any) (string, string, string, error) {
	batch := filepath.Dir(filepath.Dir(path))
	execMode, ok := data.Run["execution_mode"].(string)
	if !ok {
		return "", "", "", unreadableErr(errors.New("run execution_mode missing"))
	}
	if execMode == "single" {
		cfgPath, err := requiredPath(bound, "config")
		if err != nil {
			return "", "", "", err
		}
		return "run", formatCommand("run", "--config", cfgPath), "single_run_resume_not_supported", nil
	}
	batchCmd := formatCommand("run", "--plan", filepath.Join(batch, "frozen-plan", "plan.json"), "--output-root", batch)
	exp, ok := data.Plan["experiment"].(map[string]any)
	if !ok {
		return "", "", "", unreadableErr(errors.New("plan experiment missing"))
	}
	workloads, ok := exp["workloads"].([]any)
	if !ok {
		return "", "", "", unreadableErr(errors.New("plan workloads missing"))
	}
	for _, rawW := range workloads {
		w, ok := rawW.(map[string]any)
		if !ok {
			return "", "", "", unreadableErr(errors.New("workload entry invalid"))
		}
		proto, ok := w["protocol"].(map[string]any)
		if !ok {
			return "", "", "", unreadableErr(errors.New("workload protocol missing"))
		}
		if proto["kind"] == "duration" {
			return "run", batchCmd, "duration_resume_requires_new_window", nil
		}
	}
	for _, req := range data.Requests {
		if req["execution_state"] == "not_executed" {
			return "resume", formatCommand("resume", "--from-run", path), "", nil
		}
	}
	return "run", batchCmd, "batch_plan_not_finished", nil
}
