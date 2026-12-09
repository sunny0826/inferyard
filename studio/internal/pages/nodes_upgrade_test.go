package pages

import (
	"context"
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestNodeUpgradeUnsupportedErrorRendersSingleLineRecoveryCommand(t *testing.T) {
	setTestCoreVersion(t, "v0.0.45")
	installOnlyCmd := core.NodeManualInstallOnlyCommand("0.0.45")
	defaultCmd := core.NodeManualUpgradeCommand("0.0.45", "")
	stateDirCmd := core.NodeManualUpgradeCommand("0.0.45", "/srv/custom-node")

	for _, tc := range []struct {
		name            string
		details         map[string]any
		wantCmd         string
		wantStateDirTip bool
	}{
		{"explicit_state_dir", map[string]any{"manual_command": stateDirCmd}, stateDirCmd, false},
		{"default_known", map[string]any{"manual_command": defaultCmd}, defaultCmd, false},
		{"legacy_unknown_dir", map[string]any{"manual_command": installOnlyCmd, "state_dir_unknown": true}, installOnlyCmd, true},
		{"raw_fallback_unknown_dir", nil, installOnlyCmd, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, locale := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
				restore := l10n.SetTestLocale(locale)
				formatted := nodeUpgradeError(&core.ApiError{
					Code:    "cli_upgrade_unsupported",
					Message: "agent is not running from a uv tool install",
					Details: tc.details,
				})
				headline, _ := resolveErrorHeadline(formatted)
				restore()

				if formatted == nil || formatted.Code != "cli_upgrade_unsupported" {
					t.Fatalf("locale %s formatted error = %+v", locale, formatted)
				}
				if !strings.Contains(formatted.Message, tc.wantCmd) || strings.Contains(formatted.Message, "\n") {
					t.Fatalf("locale %s message missing single-line command %q: %q", locale, tc.wantCmd, formatted.Message)
				}
				if tc.wantStateDirTip && (!strings.Contains(formatted.Message, "--state-dir") ||
					strings.Contains(formatted.Message, "node connect") ||
					strings.Contains(formatted.Message, "autostart install")) {
					t.Fatalf("locale %s legacy message should remind --state-dir without bare agent run: %q", locale, formatted.Message)
				}
				if !tc.wantStateDirTip && (!strings.Contains(formatted.Message, "node autostart install") || !strings.Contains(formatted.Message, "node connect")) {
					t.Fatalf("locale %s known-dir command should cover both autostart and foreground branches: %q", locale, formatted.Message)
				}
				if !strings.Contains(headline, tc.wantCmd) || strings.Contains(headline, "{command}") {
					t.Fatalf("locale %s headline dropped command %q: %q", locale, tc.wantCmd, headline)
				}
				if formatted.Details["manual_command"] != tc.wantCmd {
					t.Fatalf("locale %s lost manual_command detail: %+v", locale, formatted.Details)
				}
			}
		})
	}
}

func TestNodeUpgradeVisibleAndTriggerForRuntimeMigration(t *testing.T) {
	setTestCoreVersion(t, "0.0.45")
	s := readyState("overview")
	drain := withWindowUpdates(s, 4)
	called := make(chan string, 2)
	s.nodes.upgradeNodeFn = func(_ context.Context, nodeID string) (core.NodeRecord, *core.ApiError) {
		called <- nodeID
		return core.NodeRecord{NodeID: nodeID, CLIVersion: "0.0.45"}, nil
	}

	v1Current := core.NodeSnapshot{
		Record:                core.NodeRecord{NodeID: "gpu-v1", CLIVersion: "0.0.45"},
		Online:                true,
		ProtocolVersion:       1,
		NeedsRuntimeMigration: true,
	}
	if visible, running := s.nodeUpgradeVisible(v1Current); !visible || running {
		t.Fatalf("expected upgrade visible for current-version v1 peer, got visible=%v running=%v", visible, running)
	}
	s.upgradeRemoteNode(v1Current)
	drain(t, 2)
	if got := <-called; got != "gpu-v1" {
		t.Fatalf("expected upgradeRemoteNode to invoke upgrade for Hop 2 peer, got %q", got)
	}

	v2Migrated := core.NodeSnapshot{
		Record:                core.NodeRecord{NodeID: "gpu-v1", CLIVersion: "0.0.45"},
		Online:                true,
		ProtocolVersion:       2,
		NeedsRuntimeMigration: false,
	}
	if visible, _ := s.nodeUpgradeVisible(v2Migrated); visible {
		t.Fatal("upgrade must be hidden after migration to v2")
	}
	s.upgradeRemoteNode(v2Migrated)
	select {
	case unexpected := <-called:
		t.Fatalf("upgradeRemoteNode must ignore migrated v2 peer, got %q", unexpected)
	default:
	}

	offlineV1 := v1Current
	offlineV1.Online = false
	if visible, _ := s.nodeUpgradeVisible(offlineV1); visible {
		t.Fatal("upgrade must be hidden when peer is offline")
	}
}

func TestNodeUpgradeMigrationErrorsLocalized(t *testing.T) {
	setTestCoreVersion(t, "0.0.45")
	codes := []string{
		"autostart_switch_failed",
		"node_migration_probe_timeout",
		"node_migration_service_mismatch",
		"runtime_checksum_mismatch",
		"untrusted_download_host",
	}
	for _, locale := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(locale)
		for _, code := range codes {
			formatted := nodeUpgradeError(&core.ApiError{Code: code, Message: code})
			headline, matched := resolveErrorHeadline(formatted)
			if formatted == nil || !matched || headline == "" || headline == code || formatted.Message != headline {
				t.Fatalf("locale %s code %s not cleanly localized: msg=%q headline=%q matched=%v", locale, code, formatted.Message, headline, matched)
			}
		}
		restore()
	}
}
