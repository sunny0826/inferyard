package core

import (
	"context"
	"inferyard/internal/engines"
	"inferyard/internal/provisioning"
	iyruntime "inferyard/internal/runtime"
	"inferyard/studio/internal/inferyard"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestW3aPolystrataStrataAndModelAcquireWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	s := newNoCLIW3aService(t, ws)
	t.Cleanup(SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return mockEngineCheckExecution("polystrata", nil), nil
	}))

	// 1. PolyStrata failure preserves blockers, exit_code, and existing log_path.
	t.Cleanup(SetTestPreparePolystrata(func(_ context.Context, opts provisioning.PolystrataPrepareOptions) (map[string]any, error) {
		if opts.Emitter != nil {
			s1, st := 1, 4
			opts.Emitter.Emit("preflight", 0, nil, &s1, &st, nil, "checking", true)
		}
		logPath := filepath.Join(opts.OutDir, ".inferyard-setup.log")
		mustWriteFile(t, logPath, []byte("blocker log\n"), 0o600)
		return nil, provisioning.NewPrepError("polystrata_disk_insufficient", 2, map[string]any{
			"failure_stage": "preflight", "failure_cause": "polystrata_disk_insufficient",
			"exit_code": 1, "log_path": logPath,
			"blockers": []map[string]any{{
				"code": "polystrata_disk_insufficient", "message": "low disk",
				"fix_command": "free space", "required_bytes": int64(1000), "free_bytes": int64(100),
			}},
		})
	}))
	psFail, apiErr := s.CreatePolystrataSetup(PolystrataSetupRequest{Family: "qwen", Model: "Q2_0"})
	mustAPI(t, apiErr)
	gotFail := waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == psFail.TaskId && d.State == "failed" })
	if gotFail.LogPath == nil || gotFail.Error == nil || gotFail.Error.Code != "cli_blocked" || gotFail.Error.Details == nil {
		t.Fatalf("unexpected polystrata failure: %+v", gotFail)
	}
	blockers, ok := gotFail.Error.Details["blockers"].([]map[string]any)
	if !ok || len(blockers) != 1 || blockers[0]["code"] != "polystrata_disk_insufficient" || blockers[0]["fix_command"] != "free space" {
		t.Fatalf("expected structured blockers preserved, got %+v", gotFail.Error.Details)
	}

	// 2. PolyStrata model acquire cancel -> cancelled without CLI.
	instDir := filepath.Join(ws, "engines", "polystrata-existing")
	instPath := setupPolystrataV0220InstallFixture(t, instDir, filepath.Join(ws, "models", "polystrata-data"), "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
	startedModel := make(chan struct{})
	t.Cleanup(SetTestAcquirePolystrataModel(func(ctx context.Context, _ provisioning.PolystrataModelAcquireOptions) (map[string]any, error) {
		close(startedModel)
		<-ctx.Done()
		return nil, provisioning.NewPrepError("polystrata_setup_cancelled", 130, nil)
	}))
	mTask, apiErr := s.CreatePolystrataModelAcquire(PolystrataModelRequest{
		Family: "qwen", Model: "Q2_0", Installation: instPath,
	})
	mustAPI(t, apiErr)
	<-startedModel
	_, apiErr = s.CancelDownload(mTask.TaskId)
	mustAPI(t, apiErr)
	waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == mTask.TaskId && d.State == "cancelled" })

	// 3. Strata setup completes without CLI.
	t.Cleanup(SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return mockEngineCheckExecution("strata", nil), nil
	}))
	t.Cleanup(SetTestPrepareStrata(func(_ context.Context, opts provisioning.StrataPrepareOptions) (map[string]any, error) {
		if opts.Emitter != nil {
			s2, st := 2, 4
			opts.Emitter.Emit("downloading_runtime", 10, ptr(int64(20)), &s2, &st, ptr(50.0), "downloading", true)
		}
		strataInst := writeTestInstallation(t, opts.OutDir, "strata", map[string]any{"executable": filepath.Join(opts.OutDir, "python")})
		return map[string]any{"installation_path": strataInst}, nil
	}))
	stTask, apiErr := s.CreateStrataSetup(StrataSetupRequest{
		DisplayVersion: "v0.2.26",
		TerminalURL:    "https://github.com/Niko1221/Strata/releases/download/v0.2.26/strata-control-0.1.74-macos-arm64.tar.gz",
		TerminalSHA256: strings.Repeat("d", 64),
	}, nil)
	mustAPI(t, apiErr)
	stDone := waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == stTask.TaskId && d.State == "done" })
	if stDone.InstallationPath == nil {
		t.Fatalf("expected Strata InstallationPath, got %+v", stDone)
	}
}

func TestW3aWorkspaceInitAndWizardExecuteWithoutCLI(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	s := newNoCLIW3aService(t, ws)
	for _, sub := range []string{"models", "engines", "results", "reports"} {
		mustMkdir(t, filepath.Join(ws, sub))
	}

	// envStepWorkspace runs real pure-Go provisioning.InitWorkspace with zero CLI!
	mustAPI(t, s.envStepWorkspace(0, context.Background()))
	if !s.Readiness().Workspace.Initialized {
		t.Fatal("expected envStepWorkspace to initialize workspace without CLI")
	}

	// WizardExecute("init") runs real provisioning.InitWorkspace, updates workspace_root, and rejects duplicate!
	wizWS := filepath.Join(t.TempDir(), "wizard-ws")
	res, apiErr := s.WizardExecute(context.Background(), WizardRequest{Command: "inferyard init --out " + quoteWizardArg(wizWS)})
	mustAPI(t, apiErr)
	if res.ExitCode != 0 || res.Status != inferyard.Complete {
		t.Fatalf("unexpected wizard init result: %+v", res)
	}
	if got := str(s.userSettings().WorkspaceRoot); got != wizWS {
		t.Fatalf("expected workspace_root updated to %q, got %q", wizWS, got)
	}
	if _, dupErr := s.WizardExecute(context.Background(), WizardRequest{Command: "inferyard init --out " + quoteWizardArg(wizWS)}); dupErr == nil || dupErr.Code != "conflict" || dupErr.Details["reason"] != "output_exists" {
		t.Fatalf("expected conflict/output_exists on second wizard init, got %+v", dupErr)
	}

	// WizardExecute("model acquire") & ("engine acquire") without CLI.
	var gotModelOpts provisioning.ModelAcquireOptions
	t.Cleanup(SetTestAcquireModel(func(_ context.Context, opts provisioning.ModelAcquireOptions) (map[string]any, error) {
		gotModelOpts = opts
		return map[string]any{"out": opts.OutDir}, nil
	}))
	var gotEngineOpts provisioning.EngineAcquireOptions
	t.Cleanup(SetTestAcquireEngine(func(_ context.Context, opts provisioning.EngineAcquireOptions) (map[string]any, error) {
		gotEngineOpts = opts
		return map[string]any{"out": opts.OutDir}, nil
	}))

	rev := strings.Repeat("e", 40)
	modelOut := filepath.Join(t.TempDir(), "wiz-model")
	mRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard model acquire --source https://huggingface.co/org/repo/blob/" + rev + "/m.gguf --out " + quoteWizardArg(modelOut) + " --token-env HF_TOKEN --timeout-seconds 45",
	})
	mustAPI(t, apiErr)
	if mRes.ExitCode != 0 || !gotModelOpts.RequirePinned || gotModelOpts.TokenEnv != "HF_TOKEN" || gotModelOpts.Timeout != 45*time.Second || gotModelOpts.OutDir != modelOut {
		t.Fatalf("unexpected wizard model acquire: res=%+v opts=%+v", mRes, gotModelOpts)
	}

	engOut := filepath.Join(t.TempDir(), "wiz-engine")
	eRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard engine acquire --source https://github.com/ggml-org/llama.cpp/releases/download/b1/llama.tar.gz --out " + quoteWizardArg(engOut) + " --timeout-seconds 60",
	})
	mustAPI(t, apiErr)
	if eRes.ExitCode != 0 || gotEngineOpts.Timeout != 60*time.Second || gotEngineOpts.OutDir != engOut {
		t.Fatalf("unexpected wizard engine acquire: res=%+v opts=%+v", eRes, gotEngineOpts)
	}

	// Wizard error mapping (PreparationError -> ExitCode/Limitations, cancelled -> Err("cancelled")).
	restoreErr := SetTestAcquireEngine(func(_ context.Context, _ provisioning.EngineAcquireOptions) (map[string]any, error) {
		return nil, provisioning.NewPrepError("engine_acquire_incomplete", 2, nil)
	})
	errRes, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard engine acquire --source https://github.com/ggml-org/llama.cpp/releases/download/b1/llama.tar.gz --out " + quoteWizardArg(filepath.Join(t.TempDir(), "err-eng")),
	})
	restoreErr()
	mustAPI(t, apiErr)
	if errRes.ExitCode != 2 || errRes.Status != inferyard.Blocked || !slices.Equal(errRes.Limitations, []string{"engine_acquire_incomplete"}) {
		t.Fatalf("unexpected wizard engine error result: %+v", errRes)
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, cErr := s.WizardExecute(cCtx, WizardRequest{
		Command: "inferyard init --out " + quoteWizardArg(filepath.Join(t.TempDir(), "cancel-ws")),
	}); cErr == nil || cErr.Code != "cancelled" {
		t.Fatalf("expected cancelled wizard init, got %+v", cErr)
	}

	// config create now runs directly in Go (Wave 3b); missing engine inputs return blocked result without CLI.
	cfgRes, cfgErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard config create --bundle zh-core --out " + quoteWizardArg(filepath.Join(t.TempDir(), "cand")),
	})
	mustAPI(t, cfgErr)
	if cfgRes.ExitCode != inferyard.ExitBlocked || cfgRes.Status != inferyard.Blocked {
		t.Fatalf("expected config create to execute in Go and return blocked WizardResult, got %+v", cfgRes)
	}
	// run executes directly in Go (Wave 4c) without any CLI binary!
	t.Cleanup(SetTestExecuteSingleRun(func(_ context.Context, _ iyruntime.SingleRunOptions) iyruntime.RunResult {
		return iyruntime.RunResult{ExitCode: 0, Status: "finished", Completeness: "complete", Limitations: []string{}}
	}))
	runCfg := config(t, filepath.Join(wizWS, "results"), "zh-core")
	runRes, runErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard run --config " + quoteWizardArg(runCfg),
	})
	mustAPI(t, runErr)
	if runRes.ExitCode != 0 || runRes.Status != inferyard.Complete || len(runRes.Tasks) != 1 {
		t.Fatalf("expected wizard run to enqueue in Go without CLI, got %+v", runRes)
	}
	wait(t, func() bool { d, _ := s.RunDetail(runRes.Tasks[0].TaskId); return d.Task.State == "done" })
}
