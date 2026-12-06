package pages

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func modelTaskAction(c *ui.Context, s *viewState, model core.ModelAsset) {
	if !model.Available {
		return
	}
	label := tr(c, "models.action.benchmark_with_model")
	var reason string
	switch {
	case s.environmentMissing():
		reason = tr(c, "shell.nav.new_task_hint.env_missing")
	case s.busy:
		reason = tr(c, "models.action.blocked.busy")
	case s.roundWorkActive():
		reason = tr(c, "models.action.benchmark_blocked_hint")
	}
	if modelRowButtonClicked(c, cardGhostIconButton, remixicon.Gauge, label, model.Name, reason) {
		if eng := s.resolveCompatibleEngineForModel(model.Name); eng != "" {
			s.newBenchmarkWithSelection(eng, model.Name)
		} else {
			s.newBenchmark()
		}
	}
}

func modelRowButtonClicked(c *ui.Context, render func(*ui.Context, func() *ui.SVG, string) ui.Element, icon func() *ui.SVG, label, modelName, reason string) bool {
	name := label + " · " + modelName
	renderButton := func() ui.Element {
		return render(c, icon, "").Label(name)
	}
	if reason != "" {
		iconButtonWithTooltip(c, reason, func() ui.Element {
			return renderButton().Disabled(true)
		})
		return false
	}
	btn := renderButton()
	studioTooltipVisual(c, btn, label)
	return btn.Clicked()
}

func (s *viewState) engineBadgeState(engine core.EngineAsset) (string, stateKind) {
	switch s.eligibility(engine.Name).State {
	case core.EngineCheckEligible:
		return l10n.TR("engine.badge.eligible"), stateSuccess
	case core.EngineCheckChecking:
		return l10n.TR("engine.badge.checking"), stateActive
	case core.EngineCheckIneligible:
		return l10n.TR("common.unavailable"), stateDanger
	default:
		return l10n.TR("engine.badge.unknown"), stateNeutral
	}
}

func (s *viewState) engineStateLine(engine core.EngineAsset) string {
	parts := []string{}
	if engine.Family != "" {
		parts = append(parts, engine.Family)
	}
	declLabel := l10n.TR("engine.detail.installation_decl")
	if engine.Kind == "local_installation" && !strings.Contains(engine.Source, declLabel) {
		parts = append(parts, declLabel)
	}
	if engine.Source != "" {
		parts = append(parts, engine.Source)
	}
	el := s.eligibility(engine.Name)
	switch el.State {
	case core.EngineCheckEligible:
		if len(parts) == 0 {
			parts = append(parts, l10n.TR("engine.detail.verified"))
		}
	case core.EngineCheckChecking:
		parts = append(parts, l10n.TR("engine.detail.checking"))
	case core.EngineCheckIneligible:
		if el.Release != "" {
			parts = append(parts, l10n.TRf("engine.detail.ineligible_release", "reason", human(el.Reason), "release", el.Release))
		} else {
			parts = append(parts, l10n.TRf("common.unavailable_reason", "reason", human(el.Reason)))
		}
	default:
		if !s.checks.Supported {
			parts = append(parts, l10n.TR("engine.detail.unverified_cli_old"))
		} else if el.Reason != "" {
			parts = append(parts, l10n.TRf("engine.detail.unverified_reason", "reason", human(el.Reason)))
		} else {
			parts = append(parts, l10n.TR("engine.badge.unknown"))
		}
		if s.checks.Supported && el.Detail != "" {
			parts = append(parts, el.Detail)
		}
	}
	return joinParts(parts)
}

func joinParts(parts []string) string {
	out := ""
	for i, part := range parts {
		if i > 0 {
			out += " · "
		}
		out += part
	}
	return out
}

func (s *viewState) engineFit() string {
	if !s.checks.Supported && len(s.registry.Engines) > 0 {
		return l10n.TR("common.cli_outdated_verify_hint")
	}
	eligible, ineligible := 0, 0
	for _, e := range s.registry.Engines {
		switch s.eligibility(e.Name).State {
		case core.EngineCheckEligible:
			eligible++
		case core.EngineCheckIneligible:
			ineligible++
		}
	}
	if s.checks.Checking > 0 {
		return l10n.TRf("engine.fit.checking", "eligible", strconv.Itoa(eligible), "ineligible", strconv.Itoa(ineligible))
	}
	return l10n.TRf("engine.fit.summary", "eligible", strconv.Itoa(eligible), "ineligible", strconv.Itoa(ineligible))
}

func (s *viewState) refreshAssetsAction() {
	if s.simulate(previewReload) {
		return
	}
	if s.refreshing || s.busy || s.service == nil {
		return
	}
	s.refreshing = true
	_ = s.service.RefreshAssets()
	_ = s.service.RefreshDevice()
	go s.service.VerifyEngines()
	go s.refresh(true)
}
