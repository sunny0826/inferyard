package pages

import (
	"strings"
	"testing"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func TestNodeUpgradeUnsupportedErrorRendersSingleLineRecoveryCommand(t *testing.T) {
	setTestCoreVersion(t, "v0.0.45")
	wantCmd := "uv tool install --python 3.15 --upgrade inferyard==0.0.45 && inferyard agent run"

	for _, locale := range []string{l10n.LanguageEn, l10n.LanguageZhHans} {
		restore := l10n.SetTestLocale(locale)
		formatted := nodeUpgradeError(&core.ApiError{
			Code:    "cli_upgrade_unsupported",
			Message: "agent is not running from a uv tool install",
			Details: map[string]any{"manual_command": wantCmd},
		})
		restore()

		if formatted == nil || formatted.Code != "cli_upgrade_unsupported" {
			t.Fatalf("locale %s formatted error = %+v", locale, formatted)
		}
		if !strings.Contains(formatted.Message, wantCmd) || strings.Contains(formatted.Message, "\n") {
			t.Fatalf("locale %s message missing single-line command %q: %q", locale, wantCmd, formatted.Message)
		}
		if formatted.Details["manual_command"] != wantCmd {
			t.Fatalf("locale %s lost manual_command detail: %+v", locale, formatted.Details)
		}
	}
}
