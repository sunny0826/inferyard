package pages

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestAboutCLIVersionFormatting(t *testing.T) {
	okVer := "0.0.35"
	outdatedVer := "0.0.33"
	cases := []struct {
		name   string
		locale string
		probe  core.InferyardProbe
		want   string
	}{
		{"ok en", "en", core.InferyardProbe{Status: "ok", Version: &okVer}, "v0.0.35"},
		{"ok zh", "zh-Hans", core.InferyardProbe{Status: "ok", Version: &okVer}, "v0.0.35"},
		{"outdated en", "en", core.InferyardProbe{Status: "outdated", Version: &outdatedVer}, "v0.0.33 (outdated)"},
		{"outdated zh", "zh-Hans", core.InferyardProbe{Status: "outdated", Version: &outdatedVer}, "v0.0.33（版本过旧）"},
		{"not found en", "en", core.InferyardProbe{Status: "not_found"}, l10n.T("en", "settings.about.cli_not_installed")},
		{"not found zh", "zh-Hans", core.InferyardProbe{Status: "not_found"}, l10n.T("zh-Hans", "settings.about.cli_not_installed")},
		{"not executable en", "en", core.InferyardProbe{Status: "not_executable"}, l10n.T("en", "settings.about.unknown")},
		{"not executable zh", "zh-Hans", core.InferyardProbe{Status: "not_executable"}, l10n.T("zh-Hans", "settings.about.unknown")},
		{"unknown en", "en", core.InferyardProbe{Status: "version_failed"}, l10n.T("en", "settings.about.unknown")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatAboutCLIVersion(tc.locale, tc.probe); got != tc.want {
				t.Fatalf("formatAboutCLIVersion(%q, %+v) = %q, want %q", tc.locale, tc.probe, got, tc.want)
			}
		})
	}
}

func TestSettingsDisplaysCLIVersionInGeneralAndAbout(t *testing.T) {
	origVer := core.Version
	core.Version = "0.0.35"
	t.Cleanup(func() { core.Version = origVer })

	cliVer := "0.0.36"
	s := readyState("settings")
	s.ready.CLI = core.InferyardProbe{Status: "ok", Version: &cliVer}
	s.buildInfo = func() core.BuildInfo {
		return core.BuildInfo{Version: "0.0.35", BuildTime: "2026-12-04T02:47:55Z", GitCommit: "606074dc"}
	}

	tt := ui.NewTester(s.contentView, 1120, 800)
	tt.Frame()
	if !tt.HasText("· CLI v0.0.36") || tt.HasText("· CLI v0.0.35") {
		t.Fatalf("expected Software Update row to show probed CLI v0.0.36 distinct from Studio v0.0.35, texts=%v", tt.Texts())
	}

	s.settingsTab = settingsTabAbout
	tt.Frame()
	if !tt.HasText(l10n.TR("settings.about.cli_version")) || !tt.HasText("v0.0.35") || !tt.HasText("v0.0.36") {
		t.Fatalf("expected About tab to show Studio v0.0.35 and CLI v0.0.36, texts=%v", tt.Texts())
	}

	// Non-executable CLI exists on disk and must not be mislabeled as not installed.
	s.ready.CLI = core.InferyardProbe{Status: "not_executable"}
	s.settingsTab = settingsTabGeneral
	tt.Frame()
	if tt.HasText("· " + l10n.TR("update.cli_not_installed")) {
		t.Fatalf("expected not_executable CLI not to render as not installed, texts=%v", tt.Texts())
	}
}

func TestLocalNodeCLIVersionAndRecoverySnapshotSync(t *testing.T) {
	oldVer := "0.0.33"
	newVer := "0.0.35"
	s := readyState("services")
	s.ready.CLI = core.InferyardProbe{Status: "outdated", Version: &oldVer}
	s.cliUpgrade = core.CLIUpgradeState{Seq: 2, State: core.CLIUpgradeUpgrading, TargetVersion: "0.0.35"}
	s.device.LastError = &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"}
	s.nodes.snapshots = []core.NodeSnapshot{
		{
			Record: core.NodeRecord{
				NodeID:      core.LocalNodeID,
				DisplayName: "Local Mac",
				CLIVersion:  "0.0.35", // stale/mismatched record should not override probed version
				Transport:   core.NodeTransportLocal,
			},
			Online: true,
			DeviceSnapshot: core.DeviceResponse{
				LastError: &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"},
			},
			AssetsSnapshot: core.AssetsState{
				AssetsError: &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"},
			},
			CLIUpgrade: s.cliUpgrade,
		},
	}

	if got := s.nodeCLIVersion(s.nodes.snapshots[0]); got != "0.0.33" {
		t.Fatalf("nodeCLIVersion(local) = %q, want 0.0.33", got)
	}

	s.applyCLIRecoverySnapshot(cliRecoverySnapshot{
		valid:  true,
		epoch:  s.settingsSequence(),
		cliGen: 1,
		ready: core.Readiness{
			CLI:       core.InferyardProbe{Status: "ok", Version: &newVer},
			Workspace: s.ready.Workspace,
			Results:   s.ready.Results,
			Models:    s.ready.Models,
		},
		cliUpgrade:     core.CLIUpgradeState{Seq: 3, State: core.CLIUpgradeIdle},
		serveSupported: true,
	})

	local := s.nodes.snapshots[0]
	if local.DeviceSnapshot.LastError != nil || local.AssetsSnapshot.AssetsError != nil {
		t.Fatalf("expected local node cli_outdated errors cleared immediately, got device=%+v assets=%+v", local.DeviceSnapshot.LastError, local.AssetsSnapshot.AssetsError)
	}
	if local.Record.CLIVersion != "0.0.35" || local.CLIUpgrade.State != core.CLIUpgradeIdle {
		t.Fatalf("expected local node synced to 0.0.35 idle, got ver=%q upgrade=%+v", local.Record.CLIVersion, local.CLIUpgrade)
	}
	if got := s.nodeCLIVersion(local); got != "0.0.35" {
		t.Fatalf("nodeCLIVersion(local) after recovery = %q, want 0.0.35", got)
	}

	// Missing local CLI should report empty rather than falling back to Studio version.
	s.ready.CLI = core.InferyardProbe{Status: "not_found"}
	if got := s.nodeCLIVersion(local); got != "" {
		t.Fatalf("nodeCLIVersion(local not_found) = %q, want empty", got)
	}
	copyText := formatAboutCopyText("en", core.BuildInfo{Version: "0.0.35"}, s.ready.CLI)
	if !strings.Contains(copyText, "CLI Version: Not installed") {
		t.Fatalf("expected About copy text to reflect not installed CLI, got:\n%s", copyText)
	}
}

func TestApplyRefreshBatchDropsCrossGenerationStaleDevice(t *testing.T) {
	svc, dir := newIsolatedSweepService(t)
	s := readyState("library")
	s.service = svc
	s.discovering = true
	s.appliedCLIGen = svc.CLIGeneration()
	s.device.LastError = nil
	s.cliUpgrade = core.CLIUpgradeState{Seq: 1, State: core.CLIUpgradeUpgrading, TargetVersion: "0.0.35"}

	staleGen := svc.CLIGeneration()
	rawPath, err := json.Marshal(filepath.Join(dir, "inferyard-upgraded"))
	if err != nil {
		t.Fatal(err)
	}
	if _, apiErr := svc.UpdateSettings(map[string]json.RawMessage{"inferyard_path": rawPath}); apiErr != nil {
		t.Fatalf("UpdateSettings(inferyard_path) failed: %+v", apiErr)
	}
	currentGen := svc.CLIGeneration()
	if currentGen <= staleGen {
		t.Fatalf("expected CLI generation to advance after CLI path change: before=%d after=%d", staleGen, currentGen)
	}
	// UI has not consumed sync.reset yet, so appliedCLIGen still equals staleGen.
	if s.appliedCLIGen != staleGen {
		t.Fatalf("expected appliedCLIGen=%d before sync.reset, got %d", staleGen, s.appliedCLIGen)
	}

	newVer := "0.0.35"
	tornBatch := refreshBatch{
		epoch:      s.settingsSequence(),
		cliGen:     staleGen,
		mask:       refreshAll,
		device:     core.DeviceResponse{LastError: &core.ApiError{Code: "cli_outdated", Message: "outdated 0.0.33"}},
		cliUpgrade: core.CLIUpgradeState{Seq: 2, State: core.CLIUpgradeIdle},
		ready:      core.Readiness{CLI: core.InferyardProbe{Status: "ok", Version: &newVer}},
	}
	if s.applyRefreshBatch(tornBatch) {
		t.Fatal("expected cross-generation refresh batch to be rejected before sync.reset is consumed")
	}
	if s.device.LastError != nil {
		t.Fatalf("expected stale cli_outdated device error not to be written, got %+v", s.device.LastError)
	}
	if s.cliUpgrade.State != core.CLIUpgradeUpgrading {
		t.Fatalf("expected cliUpgrade state preserved as upgrading, got %+v", s.cliUpgrade)
	}

	freshBatch := tornBatch
	freshBatch.cliGen = currentGen
	freshBatch.device = core.DeviceResponse{}
	if !s.applyRefreshBatch(freshBatch) {
		t.Fatal("expected current-generation refresh batch to be accepted")
	}
	if s.appliedCLIGen != currentGen {
		t.Fatalf("expected appliedCLIGen=%d after fresh batch, got %d", currentGen, s.appliedCLIGen)
	}
	if s.device.LastError != nil || s.cliUpgrade.State != core.CLIUpgradeIdle {
		t.Fatalf("expected clean idle state after fresh batch, got device=%+v upgrade=%+v", s.device.LastError, s.cliUpgrade)
	}
}
