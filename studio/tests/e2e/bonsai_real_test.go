package e2e

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
)

func TestBonsaiRealLifecycle(t *testing.T) {
	var staged stagedBonsai
	var canonChosen, canonBin string

	runRealEngineLifecycle(t, realLifecycleSpec{
		Name:                "Bonsai",
		EnvFlag:             "INFERYARD_BONSAI_E2E",
		SkipMsg:             "skipping real-machine Bonsai E2E (set INFERYARD_BONSAI_E2E=1 to run)",
		IsolateHome:         true,
		StartTimeout:        3 * time.Minute,
		BenchmarkTimeout:    10 * time.Minute,
		Family:              "llama-cpp",
		BudgetContexts:      []int64{4096, 16384},
		StandaloneCtx:       4096,
		MinMeasuredGB:       3.0,
		CheckHealth:         func(body string) bool { return strings.Contains(body, "ok") },
		ModelDeleteScope:    "standard",
		EngineDeleteScope:   "standard",
		CheckEngineBytesPos: true,
		Stage: func(t *testing.T, _ context.Context, _ *core.Service, env *Env, realHome string) string {
			staged = stageLocalBonsai(t, env.CLIPath, realHome, env.Workspace)
			canonChosen = evalPath(staged.ChosenModelPath)
			canonBin = evalPath(staged.EngineBin)
			return staged.EngineDir
		},
		MatchAssets: func(reg core.Registry, checks core.EngineCheckOverview) (core.ModelAsset, core.EngineAsset) {
			var modelAsset core.ModelAsset
			var engineAsset core.EngineAsset
			for _, m := range reg.Models {
				if m.Format == "gguf" && m.Available && (evalPath(m.Path) == canonChosen || m.Path == staged.ChosenModelPath) {
					modelAsset = m
				}
			}
			for _, e := range reg.Engines {
				if e.Family == "llama-cpp" && (evalPath(e.Path) == canonBin || e.Path == staged.EngineBin) {
					if chk, ok := checks.Engines[e.Name]; ok && chk.State == core.EngineCheckEligible {
						engineAsset = e
					}
				}
			}
			return modelAsset, engineAsset
		},
		CheckAssets: func(t *testing.T, _ *core.Service, model core.ModelAsset, engine core.EngineAsset) {
			if !strings.EqualFold(model.Architecture, "qwen35") {
				t.Fatalf("expected Bonsai GGUF architecture qwen35, got %+v", model)
			}
			if model.ContextLength == nil || *model.ContextLength < 16384 {
				t.Fatalf("expected Bonsai GGUF context length >= 16384, got %+v", model)
			}
			if engine.Distribution != "PrismML" || !engine.Managed {
				t.Fatalf("expected managed PrismML llama-cpp engine, got %+v", engine)
			}
		},
		RunBenchmark: func(t *testing.T, ctx context.Context, svc *core.Service, env *Env, model core.ModelAsset, _ core.EngineAsset) {
			preflightDir := filepath.Join(env.Workspace, "preflight", "device-bonsai")
			devRes, devErr := svc.WizardExecute(ctx, core.WizardRequest{
				ModelName: model.Name,
				Command:   commandOf([]string{"device-check", "--json", "--out", preflightDir}),
			})
			if devErr != nil || devRes.ExitCode != 0 {
				t.Fatalf("wizard device-check failed: err=%+v res=%+v [%s]", devErr, devRes, lastStderr(env.Recorder))
			}
			candDir := filepath.Join(env.Workspace, "candidates", "zh-svg-pelican-1")
			createArgs := []string{
				"config", "create", "--workspace", env.Workspace, "--bundle", "zh-svg-pelican",
				"--engine", staged.EngineBin, "--preflight", filepath.Join(preflightDir, "device-preflight.json"),
				"--out", candDir,
			}
			if staged.ChosenSourceJSON != "" {
				createArgs = append(createArgs, "--model-source", staged.ChosenSourceJSON)
			}
			runWizard(t, svc, ctx, commandOf(createArgs), env.Recorder)

			candToml := filepath.Join(candDir, "candidate.toml")
			if _, apiErr := svc.StartEngine(candToml); apiErr != nil {
				t.Fatalf("StartEngine(%s) failed: %+v", candToml, apiErr)
			}
			waitEngineRunning(t, svc, 3*time.Minute)
			benchEng := svc.Engine()
			boundDir := filepath.Join(env.Workspace, "bound", "zh-svg-pelican-1")
			runWizard(t, svc, ctx, commandOf([]string{
				"config", "bind", "--candidate", candToml,
				"--pid", strconv.FormatInt(benchEng.Pid, 10), "--endpoint", benchEng.Endpoint, "--out", boundDir,
			}), env.Recorder)
			allowSingle := true
			if tasks, apiErr := svc.StartRuns(core.StartRunsRequest{
				ConfigPaths: []string{filepath.Join(boundDir, "config.toml")}, AllowSingleBundle: &allowSingle,
			}); apiErr != nil || len(tasks) != 1 {
				t.Fatalf("StartRuns failed: tasks=%+v err=%+v", tasks, apiErr)
			}
		},
	})
}
