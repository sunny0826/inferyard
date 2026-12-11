package remotenode

import (
	"path/filepath"

	"inferyard/internal/analysis"
	rt "inferyard/internal/runtime"
)

func extractExportSourcePaths(doc map[string]any, rawInputs []string, verifiedFromRaw bool) []string {
	if verifiedFromRaw {
		out := make([]string, len(rawInputs))
		copy(out, rawInputs)
		return out
	}
	runs := extractAnyMapSlice(doc["runs"])
	out := make([]string, 0, len(runs))
	for _, run := range runs {
		src, _ := run["source"].(map[string]any)
		if p, ok := src["path"].(string); ok && p != "" {
			out = append(out, p)
		}
	}
	return out
}

func overlayReportProvenance(exported map[string]any, reportPath string) {
	prov, err := readExistingJSONMap(filepath.Join(reportPath, "provenance.json"))
	if err != nil || len(prov) == 0 {
		return
	}
	verified, _ := prov["verified_from_raw"].(bool)
	srcPaths, _ := exported["remote_run_paths"].([]string)
	if verified && len(srcPaths) > 0 && allExistingDirs(srcPaths) {
		exported["verified_from_raw"] = true
		exported["verification"] = "raw_evidence"
	}
	if exclusivity, ok := prov["exclusivity"].(string); ok && exclusivity != "" {
		exported["exclusivity"] = exclusivity
	}
}

func allExistingDirs(paths []string) bool {
	for _, p := range paths {
		if !isExistingDir(p) {
			return false
		}
	}
	return true
}

func classifyReportRunPaths(paths []string) ([]string, []string) {
	resumable := []string{}
	rerunnable := []string{}
	for _, raw := range paths {
		if !isExistingDir(raw) {
			continue
		}
		if isSingleRerunnableRun(raw) {
			rerunnable = append(rerunnable, raw)
		}
		if isBatchResumableRun(raw) {
			resumable = append(resumable, raw)
		}
	}
	return resumable, rerunnable
}

func isSingleRerunnableRun(runDir string) bool {
	if !isPlainRegularFile(filepath.Join(runDir, "manifest.json")) {
		return false
	}
	trial, err := analysis.ReadTrial(runDir, analysis.ReadTrialOptions{AllowUnsealed: false})
	if err != nil || trial == nil {
		return false
	}
	if stringField(trial.Run, "execution_mode") != "single" || stringField(trial.Run, "kind") != "run" {
		return false
	}
	exp, _ := trial.Config["experiment"].(map[string]any)
	return stringField(exp, "profile") != "context-speed.v1"
}

func isBatchResumableRun(runDir string) bool {
	parent := filepath.Dir(runDir)
	if filepath.Base(parent) != "runs" {
		return false
	}
	batchRoot := filepath.Dir(parent)
	batchFile := filepath.Join(batchRoot, "batch.json")
	if !isPlainRegularFile(batchFile) {
		return false
	}
	meta, err := readExistingJSONMap(batchFile)
	if err != nil || meta == nil {
		return false
	}
	diagnostic, _ := meta["diagnostic"].(bool)
	resolvedRoot := resolvePathLikePython(batchRoot)
	state, err := rt.OpenOrCreateBatchStateWithOptions(rt.BatchOpenOptions{
		OutputRoot: resolvedRoot,
		Diagnostic: diagnostic,
	})
	if err != nil {
		return false
	}
	hist, err := rt.LoadPlanHistory(state)
	if err != nil {
		return false
	}
	decision, err := rt.NextTrialSelection(state.Plan, hist, rt.HandoffOptions{Workloads: state.Workloads})
	if err != nil || decision.State != "resume_required" || decision.InterruptedRun == nil {
		return false
	}
	return resolvePathLikePython(decision.InterruptedRun.Path) == resolvePathLikePython(runDir)
}

func extractAnyMapSlice(raw any) []map[string]any {
	switch s := raw.(type) {
	case []map[string]any:
		return s
	case []any:
		out := make([]map[string]any, 0, len(s))
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}
