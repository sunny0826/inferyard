package pages

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/l10n"
)

type cliRecoverySnapshot struct {
	valid          bool
	epoch          uint64
	cliGen         uint64
	ready          core.Readiness
	cliUpgrade     core.CLIUpgradeState
	checks         core.EngineCheckOverview
	serveSupported bool
}

func eventsMayRecoverCLI(events []core.Event, reset bool) bool {
	if reset {
		return true
	}
	for _, ev := range events {
		switch ev.Type {
		case "sync.reset":
			return true
		case "cli.upgrade":
			var payload struct {
				CLIUpgrade core.CLIUpgradeState `json:"cli_upgrade"`
			}
			if json.Unmarshal(ev.Data, &payload) == nil && payload.CLIUpgrade.State == core.CLIUpgradeIdle {
				return true
			}
		}
	}
	return false
}

func (s *viewState) captureCLIRecoverySnapshot() cliRecoverySnapshot {
	if s == nil || s.preview != nil || s.service == nil || (s.ctx != nil && s.ctx.Err() != nil) {
		return cliRecoverySnapshot{}
	}
	epoch, cliGen, ready := s.settingsSequence(), s.service.CLIGeneration(), s.service.Readiness()
	if ready.CLI.Status != "ok" {
		return cliRecoverySnapshot{}
	}
	return cliRecoverySnapshot{
		valid: true, epoch: epoch, cliGen: cliGen, ready: ready,
		cliUpgrade: s.service.CLIUpgradeStatus(), checks: s.service.EngineChecks(),
		serveSupported: s.service.ServeSupported(s.nodeContext()),
	}
}

func clearOutdatedErr(err **core.ApiError) {
	if *err != nil && (*err).Code == "cli_outdated" {
		*err = nil
	}
}

func (s *viewState) applyCLIRecoverySnapshot(snap cliRecoverySnapshot) {
	if !snap.valid || (s.ctx != nil && s.ctx.Err() != nil) {
		return
	}
	s.appliedCLIGen = max(s.appliedCLIGen, snap.cliGen)
	wasNotOK := s.ready.CLI.Status != "ok"
	if s.refreshBatchCurrent(snap.epoch) {
		s.ready = snap.ready
	} else {
		s.ready.CLI = snap.ready.CLI
	}
	clearOutdatedErr(&s.device.LastError)
	clearOutdatedErr(&s.registry.ModelError)
	for i := range s.nodes.snapshots {
		if s.nodes.snapshots[i].Record.NodeID != core.LocalNodeID {
			continue
		}
		clearOutdatedErr(&s.nodes.snapshots[i].DeviceSnapshot.LastError)
		clearOutdatedErr(&s.nodes.snapshots[i].AssetsSnapshot.AssetsError)
		if ver := strings.TrimPrefix(strings.TrimSpace(emptyText(snap.ready.CLI.Version)), "v"); ver != "" {
			s.nodes.snapshots[i].Record.CLIVersion = ver
		}
		s.nodes.snapshots[i].CLIUpgrade = snap.cliUpgrade
		break
	}
	if wasNotOK || !s.checks.Supported {
		s.checks = snap.checks
	}
	s.serveSupported, s.serveProbing = snap.serveSupported, false
	s.applyCLIUpgradeState(snap.cliUpgrade)
	if wasNotOK {
		if s.failure != nil && s.failure.Code == "cli_outdated" {
			s.failure, s.failurePage = nil, ""
		}
		if s.win != nil && s.progress == nil && s.benchFlowOpen {
			s.hydrating = true
		}
		cliKey := emptyText(snap.ready.CLI.Path) + "|" + emptyText(snap.ready.CLI.Version) + "|" + snap.ready.CLI.Status
		if cliKey != s.discoveryCLI {
			s.discoveryCLI, s.discoveryLoaded = cliKey, false
		}
	}
}

func cliOutdatedSummary(version *string) string {
	cur := strings.TrimSpace(emptyText(version))
	req := strings.TrimPrefix(strings.TrimSpace(core.Version), "v")
	if req == "dev" {
		req = ""
	}
	switch {
	case cur != "" && req != "":
		return l10n.TRf("core.cli.err.outdated_with_required", "current", cur, "required", req)
	case cur != "":
		return l10n.TRf("core.cli.err.outdated_with_current", "current", cur)
	default:
		return l10n.TR("core.cli.err.outdated")
	}
}

func (s *viewState) upgradeCLI() {
	if s.simulate(previewPrepareEnvironment) || s.service == nil || s.cliAutoUpgradeActive() {
		return
	}
	s.cliInstallStatus, s.cliUpgradeDismissedSeq = "", 0
	s.workAs("upgrade-cli", func() (string, *core.ApiError) {
		defer s.updateView(func() { s.cliInstallStatus = "" })
		_, e := s.service.UpgradeCLI(s.ctx, func(message string) {
			s.updateView(func() { s.cliInstallStatus = message })
		})
		if e != nil {
			st := s.service.CLIUpgradeStatus()
			s.updateView(func() { s.applyCLIUpgradeState(st) })
			return "", nil
		}
		snap := s.captureCLIRecoverySnapshot()
		s.updateView(func() { s.applyCLIRecoverySnapshot(snap) })
		return l10n.TR("onboarding.cli.upgraded"), nil
	})
}

func (s *viewState) effectiveCLIUpgradeMessage(c *ui.Context) string {
	return cmp.Or(strings.TrimSpace(s.cliUpgrade.Message), strings.TrimSpace(s.cliInstallStatus), tr(c, "onboarding.cli.upgrading_status"))
}

func (s *viewState) renderSetupProgressStatus(c *ui.Context, key, labelKey string, showProgress bool, elapsed time.Duration) {
	t := tokens(c)
	ui.Column(c.Key(key)).FillWidth().MinHeight(44).Gap(t.Density.Tight).Transition(sizeHeightTransition(c)).Children(func() {
		if showProgress {
			progressBar(c, -1, tr(c, labelKey))
			if elapsed >= loadingSlowThreshold {
				ui.Text(c, tr(c, "onboarding.setup.slow_notice")).TextColor(c.Theme().TextMuted)
			}
		}
		if s.cliInstallStatus != "" {
			hRow(c, t.Density.Row, func() {
				if showProgress {
					dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
				}
				ui.Text(c, s.cliInstallStatus)
			})
		}
	})
}

func (s *viewState) setupGuide(c *ui.Context) {
	t := tokens(c)
	onlyCLIOutdated := s.ready.CLI.Status == "outdated" && s.ready.Workspace.Initialized && s.ready.Results.Exists && s.ready.Models.Exists
	if onlyCLIOutdated {
		bound := s.service != nil && s.service.BoundPaths() != nil
		if !bound && s.cliAutoUpgradeActive() {
			card(c, tr(c, "onboarding.cli.upgrading_card"), func() {
				host := ui.Column(c.Key("auto-upgrade-cli")).FillWidth().Gap(t.Density.Row)
				_, elapsed := delayedElapsed(c, host, "auto-upgrade-cli", true)
				host.Children(func() {
					hRow(c, t.Density.Row, func() {
						dotLoader(c, dots.PatternOrbit, 14, t.Color.Active.Solid, "")
						ui.Text(c, s.effectiveCLIUpgradeMessage(c)).TextColor(c.Theme().TextMuted)
					})
					ui.Column(c.Key("auto-upgrade-cli-status")).FillWidth().MinHeight(44).Gap(t.Density.Tight).
						Transition(sizeHeightTransition(c)).Children(func() {
						progressBar(c, -1, tr(c, "onboarding.cli.upgrade_progress"))
						if elapsed >= loadingSlowThreshold {
							ui.Text(c, tr(c, "onboarding.setup.slow_notice")).TextColor(c.Theme().TextMuted)
						}
					})
				})
			})
			return
		}
		upgrading := s.actionBusy("upgrade-cli")
		card(c, tr(c, "onboarding.cli.upgrade_card"), func() {
			ui.Text(c, cliOutdatedSummary(s.ready.CLI.Version)).TextColor(c.Theme().TextMuted)
			var showProgress bool
			var elapsed time.Duration
			if bound {
				ui.Text(c, tr(c, "onboarding.cli.bound_notice")).TextColor(c.Theme().TextMuted)
			} else {
				row := ui.Row(c.Key("upgrade-cli-actions")).Wrap().AlignItems(ui.Center).Gap(t.Density.Row)
				showProgress, elapsed = delayedElapsed(c, row, "upgrade-cli", upgrading)
				row.Children(func() {
					primaryActionButton(c, tr(c, "onboarding.cli.upgrade_button"), upgrading).Disabled(s.busy).OnClick(s.upgradeCLI)
					button(c, tr(c, "common.action.go_settings")).Disabled(s.busy).OnClick(s.openGeneralSettings)
				})
			}
			s.renderSetupProgressStatus(c, "upgrade-cli-status", "onboarding.cli.upgrade_progress", showProgress, elapsed)
		})
		return
	}
	card(c, tr(c, "onboarding.setup.title"), func() {
		ui.Text(c, tr(c, "onboarding.setup.steps_summary")).TextColor(c.Theme().TextMuted)
		compactNoticeReveal(c, "setup-cli-outdated", s.ready.CLI.Status == "outdated" && !s.cliAutoUpgradeActive() && !s.cliUpgradeErrorVisible(), t.Density.Tight, stateWarning, cliOutdatedSummary(s.ready.CLI.Version))
		preparing := s.actionBusy("prepare-env")
		row := ui.Row(c.Key("setup-actions")).Wrap().AlignItems(ui.Center).Gap(t.Density.Row)
		showProgress, elapsed := delayedElapsed(c, row, "prepare-env", preparing)
		row.Children(func() {
			primaryActionButton(c, tr(c, "onboarding.setup.prepare_button"), preparing).Disabled(s.busy).OnClick(s.prepareEnvironment)
			button(c, tr(c, "common.action.go_settings")).Disabled(s.busy).OnClick(s.openGeneralSettings)
		})
		s.renderSetupProgressStatus(c, "setup-progress-status", "onboarding.setup.progress_label", showProgress, elapsed)
	})
}
