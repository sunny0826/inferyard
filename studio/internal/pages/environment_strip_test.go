package pages

import (
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestEnvironmentStripNonBlockingAndInlineConfig(t *testing.T) {
	s := readyState("overview")
	s.ready.CLI = core.InferyardProbe{Status: "not_found"}
	s.ready.Workspace.Initialized = false
	s.ready.Results.Exists = false
	s.ready.Models.Exists = false
	prog := 0.5
	s.envState = core.EnvironmentState{
		Seq:           1,
		Phase:         core.EnvPhaseRunning,
		Trigger:       "auto",
		TargetVersion: "0.0.40",
		Cancelable:    true,
		Steps: []core.SetupStep{
			{ID: core.StepDirectories, Status: core.StepDone},
			{ID: core.StepCLI, Status: core.StepRunning, Detail: "正在下载 uv", Progress: &prog},
			{ID: core.StepWorkspace, Status: core.StepPending},
			{ID: core.StepDeviceScan, Status: core.StepPending},
		},
	}

	tt := testUI(s.view, 1200, 900)
	tt.Frame()
	// Strip shows step progress AND overview page remains visible underneath (non-blocking).
	requireTexts(t, tt,
		l10n.TRf("env.strip.running_title", "current", 2, "total", 4),
		l10n.TR("env.step.directories"),
		l10n.TR("env.step.cli"),
		l10n.TR("env.step.workspace"),
		l10n.TR("env.step.device_scan"),
		l10n.TR("common.cancel"),
		l10n.TR("env.action.config"),
	)
	if !s.envStripVisible() || s.busy {
		t.Fatalf("expected non-blocking visible strip with s.busy=false, visible=%v busy=%v", s.envStripVisible(), s.busy)
	}

	// Clicking Configure reveals inline workspace/source/proxy controls without leaving overview.
	click(t, tt, l10n.TR("env.action.config"))
	tt.Frame()
	if !s.envConfigOpen {
		t.Fatal("expected envConfigOpen after clicking Configure")
	}
	requireTexts(t, tt, l10n.TR("settings.workspace.label"), l10n.TR("settings.download_source.heading"), l10n.TR("settings.proxy.title"))

	// Services page is also non-blocking when environment is missing.
	s.selected = "services"
	tt.Frame()
	requireTexts(t, tt, l10n.TR("services.section.managed"), l10n.TR("env.step.cli"))

	// Settings page hides duplicate inline config form while keeping status strip.
	s.selected = "settings"
	tt.Frame()
	requireNoTexts(t, tt, l10n.TR("env.action.hide_config"))

	// Switching to a remote machine hides local environment strip completely
	// and keeps remote benchmark creation available.
	s.selected = "overview"
	s.nodes.snapshots = []core.NodeSnapshot{
		{Record: core.NodeRecord{NodeID: core.LocalNodeID, DisplayName: "Local"}, Online: true},
		{Record: core.NodeRecord{NodeID: "remote-1", DisplayName: "Linux Box"}, Online: true},
	}
	s.nodes.activeID = "remote-1"
	tt.Frame()
	if s.envStripVisible() {
		t.Fatal("expected local environment strip hidden when viewing remote machine")
	}
	if hint, _ := s.benchmarkCreateAction("zh-Hans", nil, nil); hint != "" {
		t.Fatalf("expected remote benchmark entry enabled while local env missing, got hint=%q", hint)
	}
	s.selected, s.benchFlowOpen = "reports", false
	tt.Frame()
	click(t, tt, l10n.TR("shell.nav.new_task"))
	tt.Frame()
	if s.selected != "benchmarks" || !s.benchFlowOpen {
		t.Fatalf("expected sidebar + from remote reports to navigate to benchmarks flow, got selected=%q benchFlowOpen=%v", s.selected, s.benchFlowOpen)
	}
	if mask := refreshMaskFor([]core.Event{{Type: "env.state"}}, false); mask != refreshNone {
		t.Fatalf("expected env.state to be consumed directly without extra refresh, got mask=%v", mask)
	}
}

func TestEnvironmentStripFailedAndBoundBlockedStates(t *testing.T) {
	s := readyState("overview")
	s.ready.CLI = core.InferyardProbe{Status: "outdated", Version: ptr("0.0.12")}
	s.envState = core.EnvironmentState{
		Seq:           2,
		Phase:         core.EnvPhaseFailed,
		TargetVersion: "0.0.40",
		Steps: []core.SetupStep{
			{ID: core.StepDirectories, Status: core.StepDone},
			{ID: core.StepCLI, Status: core.StepFailed, Error: &core.ApiError{Code: "cli_upgrade_failed", Message: "upgrade failed", Details: map[string]any{"log_tail": "timeout downloading wheel"}}},
			{ID: core.StepWorkspace, Status: core.StepDone},
			{ID: core.StepDeviceScan, Status: core.StepPending},
		},
		Error: &core.ApiError{Code: "cli_upgrade_failed", Message: "upgrade failed", Details: map[string]any{"log_tail": "timeout downloading wheel"}},
	}
	tt := testUI(s.view, 1200, 900)
	tt.Frame()
	requireTexts(t, tt,
		l10n.TR("env.strip.failed_title"),
		l10n.TR("common.retry"),
		l10n.TR("services.exited.log_tail"),
		l10n.TR("common.error.details"),
		"timeout downloading wheel",
	)
	click(t, tt, l10n.TR("common.error.details"))
	tt.Frame()
	requireTexts(t, tt, "cli_upgrade_failed")

	s.envState = core.EnvironmentState{
		Seq:   3,
		Phase: core.EnvPhaseBoundBlocked,
		Steps: []core.SetupStep{
			{ID: core.StepDirectories, Status: core.StepDone},
			{ID: core.StepCLI, Status: core.StepFailed},
			{ID: core.StepWorkspace, Status: core.StepDone},
			{ID: core.StepDeviceScan, Status: core.StepPending},
		},
		Error: &core.ApiError{Code: "cli_outdated", Message: "outdated"},
	}
	tt.Frame()
	requireTexts(t, tt, l10n.TR("env.strip.bound_title"), l10n.TR("env.bound.notice"), l10n.TR("env.action.recheck"))
}
