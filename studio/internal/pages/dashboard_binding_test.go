package pages

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type taskBackendFixture struct {
	p          *inferyard.WorkspaceProgress
	requests   []core.WizardRequest
	candReq    core.CandidateRunsRequest
	prepared   []core.CandidateRun
	tasks      []core.RunTask
}

func (f *taskBackendFixture) StartEngine(string) (core.EngineState, *core.ApiError) {
	return f.Engine(), nil
}
func (f *taskBackendFixture) Engine() core.EngineState {
	return core.EngineState{State: "running", Pid: 71, Endpoint: "http://127.0.0.1:8080"}
}
func (f *taskBackendFixture) Progress(context.Context) (core.ProgressResponse, *core.ApiError) {
	return core.ProgressResponse{Progress: f.p}, nil
}
func (f *taskBackendFixture) PrepareLocalCandidates(_ context.Context, _ core.LocalCandidateRequest) ([]core.CandidateRun, *core.ApiError) {
	return f.prepared, nil
}
func (f *taskBackendFixture) StartCandidateRuns(q core.CandidateRunsRequest) ([]core.RunTask, *core.ApiError) {
	f.candReq = q
	return f.tasks, nil
}
func (f *taskBackendFixture) WizardExecute(_ context.Context, q core.WizardRequest) (core.WizardResult, *core.ApiError) {
	f.requests = append(f.requests, q)
	return core.WizardResult{}, nil
}
func (f *taskBackendFixture) StartRuns(core.StartRunsRequest) ([]core.RunTask, *core.ApiError) {
	return f.tasks, nil
}
func (f *taskBackendFixture) RunTasks() []core.RunTask { return f.tasks }

func TestDashboardSelectedRunReportIgnoresUnfinishedPelican(t *testing.T) {
	root := t.TempDir()
	run := filepath.Join(root, "results", "new-run")
	if err := os.MkdirAll(run, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(run, "manifest.json")
	if err := os.WriteFile(manifest, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bundle := "zh-core"
	exit := core.RunExit{ExitCode: 0, Completeness: ptr("complete")}
	candPath := filepath.Join(root, "candidates", "zh-core-1", "candidate.toml")
	f := &taskBackendFixture{
		p: &inferyard.WorkspaceProgress{
			Workspace:  root,
			NextAction: "prepare_candidate",
			Report:     inferyard.ProgressReport{Status: "missing"},
			Bundles: []inferyard.BundleProgress{
				{Bundle: "zh-core", Phase: "run_complete", CandidatePath: &candPath, Runs: []inferyard.ProgressRun{{Path: run, Sealed: true}}},
				{Bundle: "zh-svg-pelican", Phase: "candidate_missing"},
			},
		},
		tasks: []core.RunTask{{TaskId: "new", State: "done", Bundle: &bundle, RunPath: &run, Exit: &exit}},
	}
	s := testState()
	s.task.stage = "bind"
	bindings := &benchmarkBindings{}
	res := startChainResult{
		workspace:       root,
		candidate:       candPath,
		localCandidates: []core.CandidateRun{{CandidatePath: candPath, Bundle: "zh-core", Family: "llama-cpp"}},
	}
	e := runBenchmarkFlow(context.Background(), f, res, []string{"zh-core"}, bindings, func(stage string) { s.task.stage = stage }, func([]string) {}, func(paths []string, out string) { s.task.runs = paths; s.task.report = out; s.task.stage = "done" })
	if e != nil || len(f.requests) != 1 || len(f.candReq.Candidates) != 1 || !f.candReq.AllowSingleBundle {
		t.Fatal(e, f.requests, f.candReq)
	}
	report := f.requests[0]
	args, err := inferyard.SplitCommand(report.Command)
	if err != nil || args[0] != "report" || args[1] != "--runs" || args[2] != run {
		t.Fatal(report)
	}
	if strings.Contains(report.Command, "pelican") {
		t.Fatal(f.requests)
	}
	tt := ui.NewTester(s.workflowView, 1120, 1000)
	if !tt.HasText("查看报告") || tt.HasText(s.task.report) || tt.HasText("已核验") || tt.HasText("missing") {
		t.Fatal(tt.Texts())
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}
	f.requests = nil
	e = runBenchmarkFlow(context.Background(), f, res, []string{"zh-core"}, &benchmarkBindings{}, func(string) {}, func([]string) {}, func([]string, string) { t.Fatal("unsealed report") })
	if e == nil || e.Code != "run_incomplete" || len(f.requests) != 0 {
		t.Fatal(e, f.requests)
	}
}
