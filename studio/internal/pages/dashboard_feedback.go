package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func human(code string) string {
	if msg, ok := humanKnown(code); ok {
		return msg
	}
	return l10n.TRf("err.unknown_code", "code", code)
}

func humanKnown(code string) (string, bool) {
	return humanKnownFor("", code)
}

func (s *viewState) guideWork(fn func() (string, *core.ApiError)) {
	s.guideWorkAs("", fn)
}

func (s *viewState) guideWorkAs(action string, fn func() (string, *core.ApiError)) {
	if s.busy {
		return
	}
	s.workAs(action, func() (string, *core.ApiError) {
		message, e := fn()
		if e != nil {
			mapped := *e
			headline, matched := resolveErrorHeadline(e)
			if matched && strings.TrimSpace(stringDetail(e.Details, "detail")) == "" && !isBoilerplateErrorMessage(e.Code, e.Message, e.Details) {
				details := make(map[string]any, len(e.Details)+1)
				for k, v := range e.Details {
					details[k] = v
				}
				details["detail"] = strings.TrimSpace(e.Message)
				mapped.Details = details
			}
			mapped.Message = headline
			return "", &mapped
		}
		return message, nil
	})
}

func (s *viewState) feedback(c *ui.Context) {
	t := tokens(c)
	if s.failure != nil && s.failurePage != "" && s.failurePage != s.selected {
		s.failure = nil
		s.failurePage = ""
	}
	showFailure := s.failure != nil && !s.stepOwnsError(s.failure)
	collapseReveal(c, "feedback-failure-banner", showFailure, t.Density.Tight, func() {
		errorRecoveryBanner(c, s.failure, func() {
			if s.failure.Code == "workspace_artifact_unreadable" {
				s.cleanWorkspaceArtifactsButton(c)
			}
			if outlineIconButton(c, remixicon.X, tr(c, "dashboard.feedback.close")).Clicked() {
				s.failure = nil
				s.failurePage = ""
			}
		})
	})
	collapseReveal(c, "feedback-refresh-failure", s.failure == nil && s.refreshFailure != "", t.Density.Tight, func() {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Size:    bannerCompact,
			Message: s.refreshFailure,
			Actions: func() {
				if s.refreshFailureCode == "workspace_artifact_unreadable" {
					s.cleanWorkspaceArtifactsButton(c)
				}
				refreshIconButton(c, tr(c, "common.retry"), s.refreshing).OnClick(s.refreshAction)
				if outlineIconButton(c, remixicon.X, tr(c, "dashboard.feedback.close")).Clicked() {
					s.refreshFailure = ""
					s.refreshFailureCode = ""
				}
			},
		})
	})
	s.cliUpgradeBanner(c)
}

func (s *viewState) applyCLIUpgradeState(next core.CLIUpgradeState) {
	if next.State == "" {
		return
	}
	if s.cliUpgrade.State == "" || next.Seq >= s.cliUpgrade.Seq {
		s.cliUpgrade = next
		if next.State != core.CLIUpgradeFailed {
			s.cliUpgradeDismissedSeq = 0
		}
	}
}

func (s *viewState) cliAutoUpgradeActive() bool {
	return s.cliUpgrade.State == core.CLIUpgradeChecking || s.cliUpgrade.State == core.CLIUpgradeUpgrading
}

func (s *viewState) suppressOutdatedCLIError(e *core.ApiError) bool {
	return e != nil && e.Code == "cli_outdated" && (s.cliAutoUpgradeActive() || s.cliUpgradeErrorVisible())
}

func (s *viewState) cliUpgradeErrorVisible() bool {
	if s.cliUpgrade.State != core.CLIUpgradeFailed || s.cliUpgrade.Error == nil {
		return false
	}
	if s.cliUpgrade.Seq != 0 && s.cliUpgradeDismissedSeq == s.cliUpgrade.Seq {
		return false
	}
	if s.cliUpgrade.Seq == 0 && s.cliUpgradeDismissedSeq != 0 {
		return false
	}
	return true
}

func (s *viewState) cliUpgradeErrorMessage(c *ui.Context, e *core.ApiError) string {
	if e == nil {
		return ""
	}
	if e.Code == "cli_upgrade_failed" {
		return tr(c, "core.install.err.auto_upgrade_failed")
	}
	detail := resolveErrorHeadlineText(e)
	return trf(c, "onboarding.cli.auto_upgrade_failed", "error", detail)
}

func (s *viewState) cliUpgradeBanner(c *ui.Context) {
	t := tokens(c)
	showErr := s.cliUpgradeErrorVisible()
	collapseReveal(c, "cli-upgrade-error-banner", showErr, t.Density.Tight, func() {
		headline := s.cliUpgradeErrorMessage(c, s.cliUpgrade.Error)
		errorRecoveryBannerWithHeadline(c, "", headline, s.cliUpgrade.Error, func() {
			upgrading := s.actionBusy("upgrade-cli") || s.cliAutoUpgradeActive()
			if primaryActionButton(c, tr(c, "common.retry"), upgrading).Disabled(s.busy || upgrading).Clicked() {
				s.upgradeCLI()
			}
			if s.selected != "settings" {
				if button(c, tr(c, "common.action.go_settings")).Disabled(s.busy).Clicked() {
					s.openGeneralSettings()
				}
			}
			if ghostButton(c, tr(c, "dashboard.feedback.close")).Clicked() {
				if s.cliUpgrade.Seq != 0 {
					s.cliUpgradeDismissedSeq = s.cliUpgrade.Seq
				} else {
					s.cliUpgradeDismissedSeq = 1
				}
			}
		})
	})
	bound := s.service != nil && s.service.BoundPaths() != nil
	curPage := canonicalPageID(s.selected)
	showOutdated := !showErr && bound && s.loaded && s.ready.CLI.Status == "outdated" && !((curPage == "benchmarks" && s.detailID == "") || curPage == "services")
	compactNoticeReveal(c, "cli-outdated-banner", showOutdated, t.Density.Tight, stateWarning, cliOutdatedSummary(s.ready.CLI.Version))
}

func (s *viewState) engineFailureKey() string {
	if s.engineState.State != "failed" {
		return ""
	}
	code := ""
	if s.engineState.Error != nil {
		code = s.engineState.Error.Code
	}
	return fmt.Sprintf("%s|%d|%s|%s", s.engineState.State, s.engineState.Pid, s.engineState.Endpoint, code)
}

func (s *viewState) engineFailureBlocks() bool {
	key := s.engineFailureKey()
	return key != "" && key != s.engineFailureCleared
}

func (s *viewState) stepDiagnosis() (cause *core.ApiError, failed bool) {
	step := s.step()
	if step < 2 || step > 4 || s.awaitingLocalService() {
		return nil, false
	}
	if s.bindFailure != nil {
		return s.bindFailure, true
	}
	if s.task.failure != nil {
		return s.task.failure, true
	}
	if step >= 3 && s.engineFailureBlocks() {
		return s.engineState.Error, true
	}
	return nil, false
}

func (s *viewState) awaitingLocalService() bool {
	for _, task := range s.tasks {
		if task.AwaitingService && !terminal(task.State) {
			return true
		}
	}
	return false
}

func (s *viewState) stepFailed() bool {
	_, failed := s.stepDiagnosis()
	return failed
}

func (s *viewState) activeTaskFailure() *core.ApiError {
	cause, _ := s.stepDiagnosis()
	return cause
}

func (s *viewState) stepOwnsError(e *core.ApiError) bool {
	if e == nil || canonicalPageID(s.selected) != "benchmarks" || s.detailID != "" {
		return false
	}
	if s.awaitingLocalService() {
		return s.handoffFailure == e
	}
	cause, _ := s.stepDiagnosis()
	if cause == nil || cause.Code != e.Code {
		return false
	}
	return cause.Message == e.Message || cause.Message == "" || e.Message == ""
}

func (s *viewState) handoffOwnsError(task core.RunTask) bool {
	return task.Error != nil && s.handoffFailure != nil && task.Error.Code == s.handoffFailure.Code
}

func (s *viewState) stepOwnsTaskError(task core.RunTask) bool {
	if task.Error == nil || canonicalPageID(s.selected) != "benchmarks" || s.detailID != "" {
		return false
	}
	if s.handoffOwnsError(task) {
		return true
	}
	cause, failed := s.stepDiagnosis()
	return failed && cause != nil && cause.Code == task.Error.Code && terminal(task.State)
}

func (s *viewState) dashboardTaskNotices() []core.RunTask {
	active := s.running() != nil || s.isPreparingBenchmark()
	var notices []core.RunTask
	for _, task := range s.tasks {
		if task.Kind == "context_speed" || emptyText(task.RunPath) != "" || (task.Queued && task.Bundle != nil && task.Error == nil) {
			continue
		}
		if (task.State == "failed" || (terminal(task.State) && task.Error != nil)) && (active || s.supersededTask(task)) {
			continue
		}
		if !s.stepOwnsTaskError(task) {
			notices = append(notices, task)
		}
	}
	return notices
}

func (s *viewState) supersededTask(task core.RunTask) bool {
	bundle := emptyText(task.Bundle)
	if !s.busy && s.task.stage != "" && bundle != "" {
		if current := s.currentRoundTask(bundle); current != nil && current.TaskId != task.TaskId {
			return true
		}
	}
	created, err := time.Parse(time.RFC3339Nano, task.CreatedAt)
	if bundle == "" || err != nil {
		return false
	}
	for _, other := range s.tasks {
		if other.Kind != "context_speed" && emptyText(other.Bundle) == bundle {
			if stamp, err := time.Parse(time.RFC3339Nano, other.CreatedAt); err == nil && stamp.After(created) {
				return true
			}
		}
	}
	return false
}
