package remotenode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"

	"inferyard/studio/internal/remote"
)

var validReportIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]{0,127}$`)

func validReportID(id string) bool {
	return id != "." && id != ".." && validReportIDPattern.MatchString(id)
}

func (a *Agent) handleReportExport(ctx context.Context, rawParams json.RawMessage) (any, *remote.RPCError) {
	params, rpcErr := decodeRPCParamsObject(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	req, rpcErr := a.buildReportExportWorkerPayload(params)
	if rpcErr != nil {
		return nil, rpcErr
	}
	rawResult, rpcErr := runOneShotPythonWorker(ctx, a.pythonOpts(), "report-export", req)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return rawResult, nil
}

func (a *Agent) buildReportExportWorkerPayload(params map[string]any) (map[string]any, *remote.RPCError) {
	runPath := params["run_path"]
	runPaths := params["run_paths"]
	reportPath := params["report_path"]
	fromJobRecords := false

	hasDirectSource := isTruthyJSONValue(runPath) || isTruthyJSONValue(runPaths) || isTruthyJSONValue(reportPath)
	reportID := params["remote_report_id"]
	if !isTruthyJSONValue(reportID) {
		reportID = params["report_id"]
	}
	if !hasDirectSource {
		if idStr, ok := reportID.(string); ok {
			if !validReportID(idStr) {
				return nil, &remote.RPCError{Code: "invalid_params", Message: "invalid report_id"}
			}
			candidateReport := filepath.Join(a.creds.StateDir, "reports", idStr)
			if isPlainRegularFile(filepath.Join(candidateReport, "studio.json")) {
				reportPath = candidateReport
			} else if resolved := a.resolveJobRunPaths(idStr); len(resolved) > 0 {
				runPaths = resolved
				fromJobRecords = true
			} else {
				reportPath = candidateReport
			}
		}
	}
	currentWS, _ := loadWorkspaces(a.creds.StateDir)
	return map[string]any{
		"state_dir":        a.creds.StateDir,
		"workspace":        currentWS,
		"run_path":         runPath,
		"run_paths":        runPaths,
		"report_path":      reportPath,
		"out":              params["out"],
		"from_job_records": fromJobRecords,
	}, nil
}

func isTruthyJSONValue(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	case bool:
		return x
	default:
		return true
	}
}

func (a *Agent) resolveJobRunPaths(reportID string) []string {
	jobFile := filepath.Join(a.creds.StateDir, "jobs", reportID, "job.json")
	if doc, err := readExistingJSONMap(jobFile); err == nil && doc != nil {
		if paths := extractJobRunPaths(doc); len(paths) > 0 {
			return paths
		}
	}
	resultsDir := filepath.Join(a.creds.StateDir, "jobs", reportID, "results")
	if !isExistingDir(resultsDir) {
		return nil
	}
	return iterJobRunDirs(resultsDir, 0)
}

func extractBatchRunDirs(doc map[string]any) []string {
	res, ok := doc["result"].(map[string]any)
	if !ok {
		return nil
	}
	details, ok := res["details"].(map[string]any)
	if !ok {
		return nil
	}
	runs, ok := details["runs"].([]any)
	if !ok {
		return nil
	}
	batch := make([]string, 0, len(runs))
	for _, item := range runs {
		if p, okStr := item.(string); okStr && isExistingDir(p) {
			batch = append(batch, p)
		}
	}
	return batch
}

func extractJobRunPaths(doc map[string]any) []string {
	if batch := extractBatchRunDirs(doc); len(batch) > 0 {
		return batch
	}
	raw, _ := doc["evidence_dir"].(string)
	if raw == "" {
		raw, _ = doc["run_path"].(string)
	}
	if raw == "" {
		return nil
	}
	if isPlainRegularFile(filepath.Join(raw, "inputs.json")) || isPlainRegularFile(filepath.Join(raw, "manifest.json")) {
		return []string{raw}
	}
	if isExistingDir(raw) {
		return iterJobRunDirs(raw, 0)
	}
	return nil
}

func iterJobRunDirs(dir string, depth int) []string {
	if !isExistingDir(dir) || isSymlinkPath(dir) {
		return nil
	}
	if isPlainRegularFile(filepath.Join(dir, "inputs.json")) {
		return []string{dir}
	}
	if depth >= 3 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, ent := range entries {
		if !ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
			continue
		}
		out = append(out, iterJobRunDirs(filepath.Join(dir, ent.Name()), depth+1)...)
	}
	return out
}
