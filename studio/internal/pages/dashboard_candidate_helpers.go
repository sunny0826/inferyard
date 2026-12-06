package pages

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (w *viewState) modelMetadata(name string) string {
	for _, m := range w.registry.Models {
		if m.Name != name {
			continue
		}
		parts := []string{}
		if m.Architecture != "" {
			parts = append(parts, l10n.TRf("dashboard.model_meta.arch", "arch", m.Architecture))
		}
		if m.SizeBytes != nil {
			parts = append(parts, l10n.TRf("dashboard.model_meta.size_gib", "gib", fmt.Sprintf("%.1f", float64(*m.SizeBytes)/(1<<30))))
		}
		return strings.Join(parts, " · ")
	}
	return ""
}

func bundleDescription(bundle inferyard.BundleProgress) string {
	if text := inferyard.ResolveLocalizedText(bundle.Description, l10n.CurrentLocale()); text != "" {
		return text
	}
	switch bundle.Bundle {
	case inferyard.DefaultBundleCore:
		return l10n.TR("dashboard.bundle.desc_core")
	case inferyard.DefaultBundlePelican:
		return l10n.TR("dashboard.bundle.desc_pelican")
	default:
		return ""
	}
}

func (s *viewState) renderBundlePicker(c *ui.Context, keyPrefix, requiredSlotKey string, bundles []inferyard.BundleProgress, showPhase bool, selectedCount int) {
	t := tokens(c)
	cols := min(2, max(1, len(bundles)))
	if compactLayout(c) {
		cols = 1
	}
	ui.Field(c, tr(c, "common.task_set"), func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
			for _, b := range bundles {
				bundle := b
				checked := s.selectedBundles[bundle.Bundle]
				tile := ui.Row(c.Key(keyPrefix + bundle.Bundle)).FillWidth().AlignItems(ui.Center).
					Gap(t.Density.Row).Padding(t.Density.Stack).Radius(t.Radius.Control)
				bg, border := t.Color.Sunken, t.Color.BorderSubtle
				if checked {
					bg = t.Color.Surface
					if c.Theme().Dark {
						bg = t.Color.Elevated
					}
					applyAccentBorderOverlay(tile, t.Color.Accent, t.Radius.Control)
				} else {
					if tile.Hovered() {
						bg, border = t.Color.SurfaceHover, t.Color.BorderStrong
					}
					tile.Border(1, border)
				}
				tile.Background(bg)
				var cbChanged bool
				tile.Children(func() {
					cb := components.Checkbox(c, &checked, bundle.Bundle)
					if cb.Changed() {
						cbChanged = true
						s.selectedBundles[bundle.Bundle] = checked
					}
					if description := bundleDescription(bundle); description != "" {
						ui.Text(c, "· "+description).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary).MinWidth(0).SingleLine()
					}
					if showPhase {
						ui.Box(c).Grow(1)
						phaseKind := stateNeutral
						switch bundle.Phase {
						case "run_complete":
							phaseKind = stateSuccess
						case "run_incomplete":
							phaseKind = stateWarning
						}
						inlineBadge(c, stateLabel(bundle.Phase), phaseKind, badgeOptions{Size: sizeSM, Style: badgeSoft})
					}
				})
				if tile.Clicked() && !cbChanged {
					s.selectedBundles[bundle.Bundle] = !checked
				}
			}
		})
	})
	ui.Box(c.Key(requiredSlotKey)).FillWidth().MinHeight(captionLineHeight(c)).Children(func() {
		if selectedCount == 0 {
			ui.Text(c, tr(c, "dashboard.candidate.select_bundle_required")).FontSize(t.Type.Caption).TextColor(stateColor(c, stateWarning))
		}
	})
}

func (s *viewState) bundleSelection(c *ui.Context) {
	checked := s.checkedBundles()
	if s.progress == nil {
		return
	}
	s.renderBundlePicker(c, "bundle-card-", "bundle-required-slot", s.progress.Bundles, true, len(checked))
}

func bundleStatusBadgeMinWidth(c *ui.Context, bundle string) float32 {
	t := tokens(c)
	return dotBadgeMinWidth(c, t.Type.Caption, 6+t.Density.Tight,
		bundle+" · "+stateLabel("run_complete"),
		bundle+" · "+stateLabel("run_incomplete"),
		bundle+" · "+stateLabel("bound_missing"),
		bundle+" · "+stateLabel("running"),
		trf(c, "dashboard.bundle.failed_badge", "bundle", bundle),
	)
}

func blockedPlan(b inferyard.BundleProgress) bool {
	args, e := inferyard.SplitCommand(emptyText(b.NextCommand))
	return e == nil && slices.Contains(args, "--plan")
}

func (s *viewState) verifyTaskEngines() {
	if s.service == nil || (s.win == nil && s.updateWindow == nil) || s.engineVerifyPending {
		return
	}
	unchecked := s.hasUncheckedRegistryEngine()
	if !unchecked && (s.win == nil || s.task.stage != "prepare_candidate" || s.busy || s.refreshing) {
		return
	}
	now := time.Now()
	if !unchecked && !s.task.lastVerify.IsZero() && now.Sub(s.task.lastVerify) < 5*time.Second {
		return
	}
	s.task.lastVerify = now
	s.engineVerifyPending = true
	go func() {
		s.service.VerifyEngines()
		s.updateView(func() {
			s.engineVerifyPending = false
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			s.checks = s.service.EngineChecks()
		})
	}()
}

func (s *viewState) checkWorkspaceDevice() {
	if s.progress == nil || s.progress.DevicePreflight.Status != "missing" || s.busy || s.ready.CLI.Status != "ok" || s.needsTaskAssets() {
		return
	}
	if s.simulate(previewCheckDevice) || s.service == nil {
		return
	}
	request, ok := s.takeWorkspaceDeviceRequest()
	if !ok {
		return
	}
	s.guideWork(func() (string, *core.ApiError) {
		r, e := s.service.WizardExecute(s.ctx, request)
		if e != nil {
			return "", e
		}
		if missingModelResult(r) {
			return "", nil
		}
		if r.ExitCode != 0 {
			return "", wizardFailure(r)
		}
		return l10n.TR("dashboard.toast.device_check_done"), nil
	})
}

func (s *viewState) taskBundles() []inferyard.BundleProgress {
	if s.progress == nil {
		return nil
	}
	if len(s.task.bundles) == 0 {
		return s.progress.Bundles
	}
	return selectedProgress(s.progress, s.task.bundles).Bundles
}

func (s *viewState) takeWorkspaceDeviceRequest() (core.WizardRequest, bool) {
	if s.progress == nil || s.progress.DevicePreflight.Status != "missing" || s.deviceChecked == s.progress.Workspace {
		return core.WizardRequest{}, false
	}
	s.deviceChecked = s.progress.Workspace
	return core.WizardRequest{Command: s.nextCommand(), ModelName: ""}, true
}
