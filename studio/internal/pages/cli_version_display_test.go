package pages

import (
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

	cliVer := "0.0.35"
	s := readyState("settings")
	s.ready.CLI = core.InferyardProbe{Status: "ok", Version: &cliVer}
	s.buildInfo = func() core.BuildInfo {
		return core.BuildInfo{Version: "0.0.35", BuildTime: "2026-12-04T02:47:55Z", GitCommit: "606074dc"}
	}

	tt := ui.NewTester(s.contentView, 1120, 800)
	tt.Frame()
	if !tt.HasText("· CLI v0.0.35") {
		t.Fatalf("expected Software Update row to show CLI v0.0.35, texts=%v", tt.Texts())
	}

	s.settingsTab = settingsTabAbout
	tt.Frame()
	if !tt.HasText(l10n.TR("settings.about.cli_version")) || !tt.HasText("v0.0.35") {
		t.Fatalf("expected About tab to show CLI version row, texts=%v", tt.Texts())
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
