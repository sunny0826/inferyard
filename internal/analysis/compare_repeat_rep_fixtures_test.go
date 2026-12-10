package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func makeRepetitionFixture(t *testing.T) (map[string]any, []*TrialData, []map[string]any) {
	t.Helper()
	planSHA := strings.Repeat("a", 64)
	caseOrder := []string{"c-qa-1", "c-qa-2", "c-perf-1"}
	planTrials := []map[string]any{}
	for i := range 4 {
		planTrials = append(planTrials, map[string]any{
			"trial_id":     "t-" + string(rune('0'+i)),
			"workload_id":  "w-rep",
			"repeat_index": i,
			"case_order":   caseOrder,
		})
	}
	planTrials = append(planTrials, map[string]any{
		"trial_id": "t-single", "workload_id": "w-one", "repeat_index": 0, "case_order": []string{"c-qa-1"},
	})
	plan := map[string]any{
		"plan_sha256": planSHA,
		"experiment": map[string]any{
			"definition_versions": map[string]any{"measurement": "phase2.v4", "scoring": "phase2.v3", "comparison": "phase2.v1"},
			"workloads": []map[string]any{
				{
					"workload_id": "w-rep", "repeats": 4,
					"protocol": map[string]any{"kind": "fixed", "case_ids": caseOrder},
				},
				{
					"workload_id": "w-one", "repeats": 1,
					"protocol": map[string]any{"kind": "fixed", "case_ids": []string{"c-qa-1"}},
				},
			},
		},
		"trials": planTrials,
	}
	latTable := [][3]int64{
		{100, 200, 300},
		{110, 220, 330},
		{130, 260, 390},
		{170, 340, 510},
	}
	qStates := [][2]string{
		{"pass", "pass"},
		{"pass", "fail"},
		{"pass", "pass"},
		{"pass", "pass"},
	}
	trials := make([]*TrialData, 0, 5)
	pyRuns := make([]map[string]any, 0, 5)
	for i := range 4 {
		rdir := t.TempDir()
		mp := filepath.Join(rdir, "manifest.json")
		mBytes, _ := canonicaljson.MarshalCompact(map[string]any{"run_id": "r-" + string(rune('0'+i))})
		if err := os.WriteFile(mp, mBytes, 0o600); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
		td := &TrialData{
			Root:           rdir,
			ManifestSealed: true,
			Run: map[string]any{
				"run_id": "r-" + string(rune('0'+i)), "trial_id": "t-" + string(rune('0'+i)),
				"plan_sha256": planSHA, "relation": "initial",
				"definition_versions": map[string]any{"measurement": "phase2.v4", "scoring": "phase2.v3", "comparison": "phase2.v1"},
			},
			Selection: map[string]any{"scorer_sha256": strings.Repeat("b", 64)},
			Bundle:    map[string]any{"answer_policy": map[string]any{"strip": true}},
			Summary:   map[string]any{"completeness": "complete"},
			Requests: []map[string]any{
				{
					"case_id": "c-qa-1", "category": "qa", "execution_state": "completed",
					"quality_state": qStates[i][0], "t_send_ns": int64(1_000_000_000),
					"t_terminal_ns": int64(1_000_000_000) + latTable[i][0]*1_000_000,
				},
				{
					"case_id": "c-qa-2", "category": "qa", "execution_state": "completed",
					"quality_state": qStates[i][1], "t_send_ns": int64(2_000_000_000),
					"t_terminal_ns": int64(2_000_000_000) + latTable[i][1]*1_000_000,
				},
				{
					"case_id": "c-perf-1", "category": "performance", "execution_state": "completed",
					"quality_state": "not_scored", "t_send_ns": int64(3_000_000_000),
					"t_terminal_ns": int64(3_000_000_000) + latTable[i][2]*1_000_000,
				},
			},
		}
		trials = append(trials, td)
		m := td.RawMap()
		m["path"] = rdir
		m["manifest_sealed"] = true
		pyRuns = append(pyRuns, m)
	}
	// Also include a resume run that must be ignored during selection
	resumeTD := &TrialData{
		Run: map[string]any{
			"run_id": "r-resume", "trial_id": "t-0", "plan_sha256": planSHA, "relation": "resume",
			"definition_versions": map[string]any{"measurement": "phase2.v4", "scoring": "phase2.v3"},
		},
		Selection: map[string]any{"scorer_sha256": strings.Repeat("b", 64)},
		Bundle:    map[string]any{"answer_policy": map[string]any{"strip": true}},
		Summary:   map[string]any{"completeness": "incomplete"},
		Requests:  []map[string]any{},
	}
	trials = append(trials, resumeTD)
	rm := resumeTD.RawMap()
	rm["manifest_sealed"] = false
	pyRuns = append(pyRuns, rm)
	return plan, trials, pyRuns
}
