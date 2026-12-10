package pages

import (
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
		wantUVMention   bool
	}{
		{"explicit_state_dir", map[string]any{"manual_command": stateDirCmd}, stateDirCmd, false, true},
		{"default_known", map[string]any{"manual_command": defaultCmd}, defaultCmd, false, true},
		{"legacy_unknown_dir", map[string]any{"manual_command": installOnlyCmd, "state_dir_unknown": true}, installOnlyCmd, true, true},
		{"legacy_agent_method_not_found", map[string]any{"manual_command": installOnlyCmd, "state_dir_unknown": true, "reason": "legacy_agent"}, installOnlyCmd, true, false},
		{"raw_fallback_unknown_dir", nil, installOnlyCmd, true, true},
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
				if tc.wantUVMention && !strings.Contains(formatted.Message, "uv tool") {
					t.Fatalf("locale %s expected uv tool mention in message: %q", locale, formatted.Message)
				}
				if !tc.wantUVMention && strings.Contains(formatted.Message, "uv tool") {
					t.Fatalf("locale %s legacy_agent message must not blame uv tool: %q", locale, formatted.Message)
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

func TestNodeUpgradeArtifactErrorsLocalized(t *testing.T) {
	setTestCoreVersion(t, "0.0.45")
	codes := []string{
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
