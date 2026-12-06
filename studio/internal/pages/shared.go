package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func stateBanner(c *ui.Context, kind stateKind, icon func() *ui.SVG, fn func(foreground ui.Color)) {
	t := tokens(c)
	scale := stateScale(c, kind)
	strip := applyNeutralNoticeStrip(c, ui.Column(c.Key("state-banner-"+string(rune('0'+kind)))).FillWidth().Gap(t.Density.Tight).Transition(collapseTransition(c)), scale, false)
	strip.Children(func() {
		ui.Row(c).AlignItems(ui.Start).Gap(t.Density.Stack).Children(func() {
			ui.Box(c).Padding(2, 0, 0, 0).Shrink(0).Children(func() {
				components.Icon(c, icon).Size(15, 15).TextColor(semanticAccentColor(c, scale))
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() { fn(t.Color.FgPrimary) })
		})
	})
}

func errorView(c *ui.Context, e *core.ApiError) {
	errorRecoveryBanner(c, e, nil)
}

var conflictReasonKeys = map[string]string{
	"not_resumable":               "common.conflict.not_resumable",
	"run_active":                  "common.conflict.run_or_engine_active",
	"engine_active":               "common.conflict.run_or_engine_active",
	"engine_stopping":             "common.conflict.engine_stopping",
	"engine_orphaned":             "common.conflict.engine_orphaned",
	"settings_incomplete":         "common.conflict.settings_incomplete",
	"output_exists":               "common.conflict.output_exists",
	"invalid_state":               "common.conflict.invalid_state",
	"polystrata_setup_active":     "common.conflict.polystrata_setup_active",
	"update_applying":             "common.conflict.update_applying",
	"refresh_in_progress":         "common.conflict.refresh_in_progress",
	"queue_duplicate":             "common.conflict.queue_duplicate",
	"output_root_outside_results": "common.conflict.output_root_outside_results",
	"cli_binding_failed":          "common.conflict.cli_binding_failed",
	"request_rejected":            "common.conflict.request_rejected",
	"node_upgrade_not_needed":     "common.conflict.node_upgrade_not_needed",
	"context_speed_preparing":     "common.conflict.context_speed_preparing",
	"delete_target_changed":       "common.conflict.delete_target_changed",
	"engine_update_not_available": "common.conflict.engine_update_not_available",
	"no_orphan_record":            "common.conflict.no_orphan_record",
	"paths_bound":                 "common.conflict.paths_bound",
	"preset_exists":               "common.conflict.preset_exists",
	"workspace_busy":              "err.workspace_busy",
	"sweep_active":                "sweep.conflict.active",
	"sweep_services_running":      "sweep.conflict.services_running",
	"sweep_not_interrupted":       "sweep.conflict.not_interrupted",
}

func conflictReasonLabel(reason string) string {
	return conflictReasonLabelFor("", reason)
}

func conflictReasonLabelFor(locale, reason string) string {
	if key, ok := conflictReasonKeys[reason]; ok {
		return l10n.T(locale, key)
	}
	return ""
}

func warningBanner(c *ui.Context, message string) {
	if message == "" {
		return
	}
	stateBanner(c, stateWarning, remixicon.TriangleAlert, func(foreground ui.Color) {
		prettyText(c, message).Role(ui.RoleStatus).TextColor(foreground)
	})
}

var taskPrepStageKeys = map[string]string{
	"awaiting_service":  "common.task.prep.awaiting_service",
	"switching_service": "common.task.prep.switching_service",
	"starting_engine":   "common.task.prep.starting_engine",
	"binding":           "common.task.prep.binding",
}

func taskLabel(t core.RunTask) string {
	return taskLabelFor("", t)
}

func taskLabelFor(locale string, t core.RunTask) string {
	if !terminal(t.State) && t.PreparationStage != "" {
		if key, ok := taskPrepStageKeys[t.PreparationStage]; ok {
			return l10n.T(locale, key)
		}
	}
	if t.Exit != nil {
		switch t.Exit.ExitCode {
		case inferyard.ExitComplete:
			return l10n.T(locale, "common.task.exit.complete")
		case inferyard.ExitBlocked:
			return l10n.T(locale, "common.task.exit.blocked")
		case inferyard.ExitIncomplete:
			return l10n.T(locale, "common.task.exit.incomplete")
		case inferyard.ExitToolError:
			return l10n.T(locale, "common.task.exit.tool_error")
		case inferyard.ExitCancelled:
			return l10n.T(locale, "common.task.exit.cancelled")
		}
	}
	if t.State == "starting" && t.Queued {
		return l10n.T(locale, "common.task.queued")
	}
	return stateLabelFor(locale, t.State)
}

var stateLabelKeys = map[string]string{
	"orphaned":          "common.state.orphaned",
	"":                  "common.missing",
	"stopped":           "common.state.stopped",
	"stopping":          "common.state.stopping",
	"starting":          "common.state.starting",
	"running":           "common.state.running",
	"cancelling":        "common.state.cancelling",
	"done":              "common.state.done",
	"failed":            "common.state.failed",
	"cancelled":         "common.state.cancelled",
	"downloading":       "common.state.downloading",
	"complete":          "common.state.complete",
	"partial":           "common.state.partial",
	"dirty":             "common.state.dirty",
	"pending":           "common.state.pending",
	"completed":         "common.state.completed",
	"invalid":           "common.state.invalid",
	"probe":             "common.state.probe",
	"warmup":            "common.state.warmup",
	"baseline":          "common.state.baseline",
	"formal":            "common.state.formal",
	"scoring":           "common.state.scoring",
	"residual":          "common.state.residual",
	"finalizing":        "common.state.finalizing",
	"candidate_missing": "common.state.candidate_missing",
	"bound_missing":     "common.state.bound_missing",
	"run_missing":       "common.state.run_missing",
	"run_incomplete":    "common.state.run_incomplete",
	"run_complete":      "common.state.run_complete",
	"preflight_missing": "common.state.preflight_missing",
}

func stateLabel(v string) string {
	return stateLabelFor("", v)
}

func stateLabelFor(locale, v string) string {
	if key, ok := stateLabelKeys[v]; ok {
		return l10n.T(locale, key)
	}
	return v
}
func (s *viewState) historyRuns() []core.RunSummary {
	runs := []core.RunSummary{}
	seen := map[string]bool{}
	add := func(r core.RunSummary) {
		if !seen[r.Path] {
			seen[r.Path] = true
			runs = append(runs, r)
		}
	}
	for _, b := range s.history.Batches {
		for _, r := range b.Runs {
			add(r)
		}
	}
	for _, r := range s.history.StandaloneRuns {
		add(r)
	}
	return runs
}

func formatRate(v float64) string {
	switch {
	case v >= 1048576:
		return fmt.Sprintf("%.2f MiB/s", v/1048576)
	case v >= 1024:
		return fmt.Sprintf("%.1f KiB/s", v/1024)
	default:
		return fmt.Sprintf("%d B/s", int64(v))
	}
}

func groupedInt(v int64) string {
	s := fmt.Sprintf("%d", v)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	for i := range len(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
