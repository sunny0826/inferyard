package progress

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

func updateContextSpeed(
	ctx context.Context,
	workspace string,
	result map[string]any,
	bundleVal any,
	bound map[string]any,
	resultsRoot string,
) error {
	results := resultsRoot
	if results == "" {
		results = filepath.Join(workspace, "results")
	}
	externalResults := resultsRoot != "" && resultsRoot != filepath.Join(workspace, "results")

	var batches []string
	if isDir(results) {
		entries, err := os.ReadDir(results)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := filepath.Join(results, entry.Name())
			batchFile := filepath.Join(p, "batch.json")
			if !isDir(p) || !pathExists(batchFile) {
				continue
			}
			frozen, err := config.ReadFrozenPlan(filepath.Join(p, "frozen-plan", "plan.json"))
			if err != nil {
				return err
			}
			if externalResults && !planBelongsToWorkspace(workspace, frozen.Plan) {
				continue
			}
			anySpeed, err := hasContextSpeedWorkload(frozen)
			if err != nil {
				return err
			}
			if !anySpeed {
				continue
			}
			if hasUnsealedRunDir(filepath.Join(p, "runs")) {
				batchDoc, err := evidence.ReadJSONObject(batchFile)
				if err != nil {
					return err
				}
				planSHA, _ := frozen.Plan["plan_sha256"].(string)
				if err := evidence.ValidateBatchEnvelope(batchDoc, planSHA); err != nil {
					return err
				}
				continue
			}
			csInputs, err := analysis.ReadContextSpeedInputs(ctx, p)
			if err != nil {
				return err
			}
			for _, item := range csInputs.Workloads {
				if evidence.ValuesEqual(item.Bundle, bundleVal) {
					batches = append(batches, p)
					break
				}
			}
		}
	}

	batch, err := latestPath(batches)
	if err != nil {
		return err
	}
	if batch != "" {
		result["phase"] = "results_available"
		result["next_action"] = "speed_results"
		result["next_command"] = formatCommand("speed-results", "--batch", batch)
		result["blocked_reason"] = nil
		return nil
	}
	if bound != nil {
		var plans []string
		if isDir(results) {
			entries, err := os.ReadDir(results)
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if err := ctx.Err(); err != nil {
					return err
				}
				p := filepath.Join(results, entry.Name())
				planFile := filepath.Join(p, "plan.json")
				if !isDir(p) || !pathExists(planFile) {
					continue
				}
				frozen, err := config.ReadFrozenPlan(planFile)
				if err != nil {
					return err
				}
				if externalResults && !planBelongsToWorkspace(workspace, frozen.Plan) {
					continue
				}
				matches, err := allWorkloadsMatchContextSpeedBundle(frozen, bundleVal)
				if err != nil {
					return err
				}
				if matches {
					plans = append(plans, planFile)
				}
			}
		}
		frozenPlan, err := latestPath(plans)
		if err != nil {
			return err
		}
		if frozenPlan != "" {
			result["phase"] = "run_missing"
			result["next_action"] = "run"
			result["blocked_reason"] = nil
			result["next_command"] = formatCommand("run", "--plan", frozenPlan, "--output-root", newOutput(results, "speed-batch"))
			return nil
		}
		cfgFile, err := requiredPath(bound, "config")
		if err != nil {
			return err
		}
		result["phase"] = "plan_missing"
		result["next_action"] = "freeze_plan"
		result["blocked_reason"] = nil
		result["next_command"] = formatCommand("plan", "--preset", "context-speed", "--config", cfgFile, "--out", newOutput(results, "speed-plan"))
		return nil
	}
	if result["next_action"] == "prepare_candidate" {
		if prev, ok := result["next_command"].(string); ok {
			result["next_command"] = prev + ` --profile context-speed --context-size "${INFERYARD_CONTEXT_SIZE:?Choose 65536, 131072 or 262144}"`
		}
	}
	return nil
}

func hasContextSpeedWorkload(frozen *config.FrozenPlan) (bool, error) {
	wids := sortedWorkloadIDs(frozen.Workloads)
	for _, wid := range wids {
		item := frozen.Workloads[wid]
		prof, err := config.ClassifyVerifiedInputs(frozen.Plan, item.Config, item.Bundle)
		if err != nil {
			return false, err
		}
		if prof != "" {
			return true, nil
		}
	}
	return false, nil
}

func allWorkloadsMatchContextSpeedBundle(frozen *config.FrozenPlan, bundleVal any) (bool, error) {
	wids := sortedWorkloadIDs(frozen.Workloads)
	for _, wid := range wids {
		item := frozen.Workloads[wid]
		prof, err := config.ClassifyVerifiedInputs(frozen.Plan, item.Config, item.Bundle)
		if err != nil {
			return false, err
		}
		if prof == "" || !evidence.ValuesEqual(item.Bundle, bundleVal) {
			return false, nil
		}
	}
	return true, nil
}

func sortedWorkloadIDs(workloads map[string]*config.LoadedConfig) []string {
	wids := make([]string, 0, len(workloads))
	for wid := range workloads {
		wids = append(wids, wid)
	}
	sort.Strings(wids)
	return wids
}

func hasUnsealedRunDir(runsDir string) bool {
	if !isDir(runsDir) {
		return false
	}
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		r := filepath.Join(runsDir, entry.Name())
		if !isDir(r) {
			continue
		}
		if (pathExists(filepath.Join(r, "inputs.json")) || pathExists(filepath.Join(r, "run.json"))) &&
			!pathExists(filepath.Join(r, "manifest.json")) {
			return true
		}
	}
	return false
}

func strOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isTruthy(v any) bool {
	switch val := v.(type) {
	case nil:
		return false
	case bool:
		return val
	case string:
		return val != ""
	case json.Number:
		if f, err := strconv.ParseFloat(string(val), 64); err == nil {
			return f != 0
		}
		return string(val) != ""
	case int:
		return val != 0
	case int64:
		return val != 0
	case float64:
		return val != 0
	case []any:
		return len(val) > 0
	case map[string]any:
		return len(val) > 0
	default:
		return true
	}
}
