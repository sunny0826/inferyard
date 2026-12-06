package pages

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) completionView(c *ui.Context) {
	t := tokens(c)
	runs := s.completionRuns()
	path := s.completedReportPath()
	ui.Column(c.Key("completion-body")).FillWidth().MinWidth(0).MinHeight(120).
		Gap(t.Density.CardGap).Transition(sizeHeightTransition(c)).Children(func() {
		if len(runs) == 0 {
			ui.Text(c, tr(c, "dashboard.completion.empty")).TextColor(t.Color.FgSecondary)
			return
		}
		for _, run := range runs {
			r := run
			applyMaterial(c, ui.Column(c.Key("completion-run-"+r.Path)).FillWidth().Gap(t.Density.Stack).Padding(t.Density.Stack), materialSunken).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					ui.Text(c, completionRunTitle(r)).Bold().FontSize(t.Type.Body).Grow(1).MinWidth(0).SingleLine()
					inlineBadge(c, stateLabel(r.Status), historyStatusKind(r.Status), badgeOptions{Size: sizeSM, Style: badgeDot})
				})
				cols := 3
				if compactLayout(c) {
					cols = 1
				}
				ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Stack).Children(func() {
					for _, cell := range []struct {
						label, value string
						tnum         bool
					}{
						{tr(c, "common.metric.pass_rate"), runPassRate(r), true},
						{tr(c, "common.duration"), runDuration(r), true},
						{tr(c, "common.status"), stateLabel(r.Status), false},
					} {
						ui.Column(c).Gap(t.Density.Hairline).Children(func() {
							ui.Text(c, cell.label).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
							val := ui.Text(c, cell.value).Bold()
							if cell.tnum {
								val.FontFeatures("tnum")
							}
						})
					}
				})
			})
		}
	})
	s.completionActions(c, path)
}

func (s *viewState) completionActions(c *ui.Context, path string) {
	t := tokens(c)
	cardDivider(c)
	studioTooltipGroup(c, ui.Row(c).FillWidth().Justify(ui.End).Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
		if outlineIconButton(c, remixicon.RotateCw, tr(c, "dashboard.completion.run_again")).Clicked() {
			s.newBenchmark()
		}
		if path != "" {
			if primaryIconButton(c, remixicon.Eye, tr(c, "common.action.view_report")).Clicked() {
				s.openReport(path)
			}
		} else if primaryIconButton(c, remixicon.Eye, tr(c, "dashboard.completion.view_reports")).Clicked() {
			s.selected = "reports"
		}
	})
}

func (s *viewState) completedReportPath() string {
	if s.task.report != "" {
		return s.task.report
	}
	if s.progress != nil {
		return emptyText(s.progress.Report.Path)
	}
	return ""
}

func (s *viewState) completionRuns() []core.RunSummary {
	keys := map[string]bool{}
	for _, path := range s.task.runs {
		keys[path] = true
	}
	if len(keys) == 0 && s.progress != nil {
		for _, id := range s.progress.Report.Runs {
			keys[id] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	var runs []core.RunSummary
	for _, run := range s.historyRuns() {
		if keys[run.Path] || keys[run.RunId] {
			runs = append(runs, run)
		}
	}
	return runs
}

func completionRunTitle(run core.RunSummary) string {
	name := text(run.Bundle)
	if model := emptyText(run.ModelName); model != "" {
		name = model + " · " + name
	}
	return name
}

func runPassRate(run core.RunSummary) string {
	if run.Score == nil || run.Score.Valid == 0 {
		return "—"
	}
	if gap := run.Score.RateGap(); gap != "" {
		return l10n.TRf("dashboard.completion.pass_rate_gap", "passed", run.Score.Passed, "valid", run.Score.Valid, "gap", gapDescription(*run.Score, gap))
	}
	line := fmt.Sprintf("%d / %d", run.Score.Passed, run.Score.Valid)
	if run.Score.Rate != nil {
		line += fmt.Sprintf(" · %.1f%%", *run.Score.Rate*100)
	}
	return line + failedNote(*run.Score)
}

func failedNote(score core.RunScore) string {
	if score.Failed == 0 {
		return ""
	}
	return l10n.TRf("dashboard.completion.failed_note", "count", score.Failed)
}

func gapDescription(score core.RunScore, gap string) string {
	switch {
	case score.Unscorable > 0:
		return l10n.TRf("dashboard.score.gap_unscorable", "count", score.Unscorable)
	case score.Missing > 0:
		return l10n.TRf("dashboard.score.gap_missing", "count", score.Missing)
	default:
		return l10n.TR("dashboard.score.gap_incomplete")
	}
}

func runDuration(run core.RunSummary) string {
	start, finish := emptyText(run.StartedAt), emptyText(run.FinishedAt)
	if start == "" || finish == "" {
		return "—"
	}
	from, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return "—"
	}
	to, err := time.Parse(time.RFC3339Nano, finish)
	if err != nil || to.Before(from) {
		return "—"
	}
	return formatDurationFor(l10n.CurrentLocale(), to.Sub(from))
}

func formatDurationFor(loc string, d time.Duration) string {
	if d < time.Minute {
		return l10n.Tf(loc, "common.duration.seconds", "seconds", fmt.Sprintf("%.2f", d.Seconds()))
	}
	d = d.Round(time.Second)
	hours := int(d / time.Hour)
	minutes := int(d/time.Minute) % 60
	seconds := int(d/time.Second) % 60
	if hours > 0 {
		return l10n.Tf(loc, "common.duration.hours_minutes", "hours", hours, "minutes", minutes)
	}
	return l10n.Tf(loc, "common.duration.minutes_seconds", "minutes", minutes, "seconds", seconds)
}

type taskAssets struct {
	model  bool
	engine bool
}

func (s *viewState) availableTaskAssets() taskAssets { return registryTaskAssets(s.registry) }

func registryTaskAssets(reg core.Registry) taskAssets {
	assets := taskAssets{engine: len(reg.Engines) > 0}
	for _, model := range reg.Models {
		assets.model = assets.model || model.Available
	}
	return assets
}

func (s *viewState) selectedModelPath() string {
	if m := s.selectedModel(); m != nil {
		return cleanMatchPath(m.Path)
	}
	return ""
}

func (s *viewState) reconcileSelectedModel(prevModelPath string) bool {
	if s.model == "" {
		return false
	}
	for _, model := range s.registry.Models {
		if model.Name == s.model && model.Available {
			return false
		}
	}
	if prevModelPath != "" {
		var matches []string
		for _, model := range s.registry.Models {
			if !model.Available || model.Format != "strata_pack" {
				continue
			}
			for _, covered := range model.CoveredPaths {
				if cleanMatchPath(covered) == prevModelPath {
					matches = append(matches, model.Name)
					break
				}
			}
		}
		if len(matches) == 1 {
			s.model = matches[0]
			return false
		}
		s.model = ""
		return true
	}
	s.model = ""
	return false
}

func (s *viewState) preparingTask() bool {
	if s.running() != nil || s.binding || s.resumeSource != nil {
		return false
	}
	if s.task.stage != "" {
		return s.task.stage == "prepare_candidate"
	}
	return s.progress != nil && (s.progress.NextAction == "device_check" || s.progress.NextAction == "prepare_candidate")
}

func (s *viewState) needsTaskAssets() bool {
	assets := s.availableTaskAssets()
	return s.preparingTask() && (!assets.model || !assets.engine)
}

func (s *viewState) taskAssetsView(c *ui.Context) {
	assets := s.availableTaskAssets()
	rec := s.starterRecommendation()
	hasStarter := s.hasStarterContent(rec)
	t := tokens(c)
	card(c, tr(c, "onboarding.assets.title"), func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			for _, asset := range []struct {
				kind, label string
				available   bool
			}{
				{"engine", tr(c, "common.engine"), assets.engine},
				{"model", tr(c, "common.model"), assets.model},
			} {
				status, kind := tr(c, "onboarding.assets.pending"), stateNeutral
				if asset.available {
					status, kind = tr(c, "onboarding.assets.found"), stateSuccess
				} else {
					for _, task := range s.downloads {
						if (task.Kind == asset.kind || task.Kind == "polystrata") && task.State == "downloading" {
							status, kind = tr(c, "common.state.downloading"), stateActive
							break
						}
					}
				}
				badge(c, asset.label+" · "+status, kind, badgeOptions{Style: badgeDot})
			}
		})
		collapseReveal(c, "onboarding-assets-refreshing", s.registry.Refreshing, 0, func() {
			ui.Text(c, tr(c, "onboarding.assets.refreshing")).TextColor(t.Color.FgSecondary)
		})
		errorView(c, s.registry.ModelError)
		shown := map[string]bool{}
		for _, bundle := range s.taskBundles() {
			reason := emptyText(bundle.BlockedReason)
			if reason != "" && reason != "no_local_model" && !shown[reason] {
				compactNotice(c, stateDanger, human(reason))
				shown[reason] = true
			}
		}
		collapseReveal(c, "onboarding-stop-orphan", s.engineState.State == "orphaned", 0, func() {
			s.stopOrphanButton(c)
		})
		cardDivider(c)
		studioTooltipGroup(c, ui.Row(c).FillWidth().Justify(ui.End).Wrap().AlignItems(ui.Center).Gap(t.Density.Row), func() {
			outlineIconButton(c, remixicon.FolderOpen, tr(c, "onboarding.assets.use_existing")).OnClick(func() {
				if len(s.registry.Engines) == 0 && len(s.registry.Models) > 0 {
					s.openLocalEngineWizard("")
					return
				}
				s.navigateTo("models", "")
			})
			if s.activeDownloadCount() > 0 {
				primaryButton(c, tr(c, "onboarding.assets.view_install")).OnClick(func() { s.navigateTo("models", "") })
			} else if !hasStarter {
				primaryButton(c, tr(c, "common.action.go_overview")).OnClick(func() { s.navigateTo("overview", "") })
			}
		})
	})
	collapseReveal(c, "dashboard-starter-panel", hasStarter && s.activeDownloadCount() == 0, 0, func() {
		s.renderStarterRecommendationPanel(c, "dashboard")
	})
}

func (s *viewState) activeDownloadCount() int { return s.countDownloads("downloading") }

func (s *viewState) countDownloads(state string) int {
	count := 0
	for _, task := range s.downloads {
		if task.State == state {
			count++
		}
	}
	return count
}

func (s *viewState) downloadResolved(failed core.DownloadTask, failedIndex int) bool {
	for i, task := range s.downloads {
		if i >= failedIndex {
			break
		}
		if task.Kind != failed.Kind || task.SourceUrl != failed.SourceUrl || task.TaskId == failed.TaskId {
			continue
		}
		if failed.Kind == "polystrata" && failed.DisplayName != "" && task.DisplayName != "" && task.DisplayName != failed.DisplayName {
			continue
		}
		if task.State == "downloading" || task.State == "done" {
			return true
		}
	}
	return false
}

func (s *viewState) liveBundleTask(bundle string) *core.RunTask {
	for i := range s.tasks {
		task := &s.tasks[i]
		if task.Kind != "context_speed" && !terminal(task.State) && emptyText(task.Bundle) == bundle {
			return task
		}
	}
	return nil
}

func missingModelResult(r core.WizardResult) bool {
	return r.ExitCode == 2 && len(r.Limitations) == 1 && r.Limitations[0] == "no_local_model"
}
