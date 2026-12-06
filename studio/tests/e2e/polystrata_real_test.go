package e2e

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
)

func TestPolystrataRealLifecycle(t *testing.T) {
	var staged stagedPolystrata

	runRealEngineLifecycle(t, realLifecycleSpec{
		Name:              "PolyStrata",
		EnvFlag:           "INFERYARD_POLYSTRATA_E2E",
		SkipMsg:           "skipping real-machine PolyStrata E2E (set INFERYARD_POLYSTRATA_E2E=1 to run)",
		StartTimeout:      5 * time.Minute,
		BenchmarkTimeout:  25 * time.Minute,
		Family:            "polystrata",
		BudgetContexts:    []int64{8192, 32768},
		StandaloneCtx:     8192,
		MinMeasuredGB:     1.0,
		ModelDeleteScope:  "polystrata_model",
		EngineDeleteScope: "polystrata_engine",
		CheckHealth: func(body string) bool {
			return strings.Contains(body, `"loaded":true`) || strings.Contains(body, `"loaded": true`)
		},
		PreService: func(t *testing.T, env *Env) {
			stale := filepath.Join(filepath.Dir(env.Settings), "stale-polystrata", "installation.json")
			writeJSONFile(t, env.Settings, map[string]any{"engine_installations": []string{stale}})
		},
		Stage: func(t *testing.T, ctx context.Context, svc *core.Service, env *Env, _ string) string {
			staged = stageLocalPolystrata(t, env.CLIPath, env.Workspace)
			if _, apiErr := svc.RegisterEngineInstallation(ctx, staged.InstPath); apiErr != nil {
				t.Fatalf("RegisterEngineInstallation(%s) failed: %+v [%s]", staged.InstPath, apiErr, lastStderr(env.Recorder))
			}
			return staged.WorkDir
		},
		MatchAssets: func(reg core.Registry, checks core.EngineCheckOverview) (core.ModelAsset, core.EngineAsset) {
			var modelAsset core.ModelAsset
			var engineAsset core.EngineAsset
			for _, m := range reg.Models {
				if m.Format == "strata_pack" && m.Available {
					modelAsset = m
				}
			}
			for _, e := range reg.Engines {
				if e.Family == "polystrata" && e.Kind == "local_installation" {
					if chk, ok := checks.Engines[e.Name]; ok && chk.State == core.EngineCheckEligible {
						engineAsset = e
					}
				}
			}
			return modelAsset, engineAsset
		},
		CheckAssets: func(t *testing.T, svc *core.Service, _ core.ModelAsset, _ core.EngineAsset) {
			for _, m := range svc.Registry().Models {
				if m.Format == "gguf" {
					t.Fatalf("raw GGUF shard inside polystrata-data leaked into Registry as standalone GGUF: %+v", m)
				}
			}
		},
		RunBenchmark: func(t *testing.T, ctx context.Context, svc *core.Service, env *Env, model core.ModelAsset, engine core.EngineAsset) {
			updateSettings(t, svc, map[string]any{"reasoning_mode": core.ReasoningModeOn})
			candidates, apiErr := svc.PrepareLocalCandidates(ctx, core.LocalCandidateRequest{
				ModelName: model.Name, EngineName: engine.Name, Bundles: []string{"zh-svg-pelican"},
			})
			if apiErr != nil {
				t.Fatalf("PrepareLocalCandidates failed: %+v [%s]", apiErr, lastStderr(env.Recorder))
			}
			if tasks, apiErr := svc.StartCandidateRuns(core.CandidateRunsRequest{
				Candidates: candidates, AllowSingleBundle: true,
			}); apiErr != nil || len(tasks) != 1 {
				t.Fatalf("StartCandidateRuns failed: tasks=%+v err=%+v", tasks, apiErr)
			}
		},
		PostDeleteMod: func(t *testing.T, model core.ModelAsset) {
			for _, covered := range model.CoveredPaths {
				if rel, rErr := filepath.Rel(staged.DataDir, covered); rErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					if _, err := os.Stat(covered); !os.IsNotExist(err) {
						t.Fatalf("expected covered staged PolyStrata model weight removed at %s, stat err=%v", covered, err)
					}
				}
			}
		},
	})
}
