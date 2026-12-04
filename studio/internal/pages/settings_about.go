package pages

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) aboutBuildInfo() core.BuildInfo {
	if s.buildInfo != nil {
		return s.buildInfo()
	}
	return core.CurrentBuildInfo()
}

func formatAboutVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.EqualFold(v, "dev") {
		return "dev"
	}
	return "v" + strings.TrimPrefix(v, "v")
}

func formatAboutBuildTime(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, v); err == nil {
			return parsed.UTC().Format("2006-01-02 15:04:05 UTC")
		}
	}
	return v
}

func formatAboutCommit(commit string, dirty bool) string {
	v := strings.TrimSpace(commit)
	if v == "" {
		return ""
	}
	if dirty {
		return v + "-dirty"
	}
	return v
}

type aboutInfoRow struct {
	label string
	value string
}

func aboutFieldValue(locale, value string) string {
	if value == "" {
		return l10n.T(locale, "settings.about.unknown")
	}
	return value
}

func formatAboutCLIVersion(locale string, cli core.InferyardProbe) string {
	if ver := formatAboutVersion(emptyText(cli.Version)); ver != "" {
		if cli.Status == "outdated" {
			return l10n.Tf(locale, "settings.about.cli_outdated", "version", ver)
		}
		return ver
	}
	if cli.Status == "not_found" || cli.Status == "not_executable" {
		return l10n.T(locale, "settings.about.cli_not_installed")
	}
	return l10n.T(locale, "settings.about.unknown")
}

func aboutInfoRows(locale string, info core.BuildInfo, cli core.InferyardProbe) []aboutInfoRow {
	return []aboutInfoRow{
		{label: l10n.T(locale, "settings.about.version"), value: aboutFieldValue(locale, formatAboutVersion(info.Version))},
		{label: l10n.T(locale, "settings.about.cli_version"), value: formatAboutCLIVersion(locale, cli)},
		{label: l10n.T(locale, "settings.about.build_time"), value: aboutFieldValue(locale, formatAboutBuildTime(info.BuildTime))},
		{label: l10n.T(locale, "settings.about.git_commit"), value: aboutFieldValue(locale, formatAboutCommit(info.GitCommit, info.Dirty))},
	}
}

func formatAboutCopyText(locale string, info core.BuildInfo, cli core.InferyardProbe) string {
	rows := aboutInfoRows(locale, info, cli)
	lines := make([]string, 0, len(rows)+1)
	lines = append(lines, fmt.Sprintf("InferYard Studio (%s/%s)", runtime.GOOS, runtime.GOARCH))
	for _, row := range rows {
		lines = append(lines, fmt.Sprintf("%s: %s", row.label, row.value))
	}
	return strings.Join(lines, "\n")
}

func (s *viewState) copyAboutInfo(c *ui.Context, info core.BuildInfo, cli core.InferyardProbe) {
	if s.preview != nil {
		s.enqueueStatusToast(tr(c, "settings.about.toast.copied_preview"))
		return
	}
	text := formatAboutCopyText(contextLocale(c), info, cli)
	c.WriteClipboardThen(text, func(err error) {
		if err != nil {
			s.enqueueErrorToast(l10n.TR("settings.about.toast.copy_failed"))
			return
		}
		s.enqueueStatusToast(l10n.TR("settings.about.toast.copied"))
	})
}

func (s *viewState) aboutSettingsView(c *ui.Context) {
	info := s.aboutBuildInfo()
	cli := s.ready.CLI
	rows := aboutInfoRows(contextLocale(c), info, cli)
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.CardGap).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			heading(c, tr(c, "settings.about.title"), 2).Grow(1)
			if outlineIconButton(c, remixicon.Copy, tr(c, "settings.about.copy")).Clicked() {
				s.copyAboutInfo(c, info, cli)
			}
		})
		for _, row := range rows {
			keyValueRow(c, row.label, row.value, true)
		}
	})
}
