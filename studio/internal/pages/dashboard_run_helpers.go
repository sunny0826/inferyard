package pages

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func (w *viewState) runServiceReady(b inferyard.BundleProgress) bool {
	return w.engineState.State == "running" || (b.NextAction == "run" && b.BoundPath != nil)
}

func (w *viewState) modelMetadata(name string) string {
	for _, m := range w.registry.Models {
		if m.Name != name {
			continue
		}
		var parts []string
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
	cols := pick(compactLayout(c), 1, min(2, max(1, len(bundles))))
	ui.Field(c, tr(c, "common.task_set"), func() {
		ui.Grid(c).FillWidth().Columns(cols).Gap(t.Density.Row).Children(func() {
			for _, bundle := range bundles {
				checked := s.selectedBundles[bundle.Bundle]
				tile := ui.Row(c.Key(keyPrefix + bundle.Bundle)).FillWidth().AlignItems(ui.Center).
					Gap(t.Density.Row).Padding(t.Density.Stack).Radius(t.Radius.Control)
				bg, border := t.Color.Sunken, t.Color.BorderSubtle
				if checked {
					bg = pick(c.Theme().Dark, t.Color.Elevated, t.Color.Surface)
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
					if components.Checkbox(c, &checked, bundle.Bundle).Changed() {
						cbChanged = true
						s.selectedBundles[bundle.Bundle] = checked
					}
					if desc := bundleDescription(bundle); desc != "" {
						secondaryCaption(c, "· "+desc).MinWidth(0).SingleLine()
					}
					if showPhase {
						ui.Box(c).Grow(1)
						smBadge(c, stateLabel(bundle.Phase), bundlePhaseKind(bundle.Phase), badgeSoft)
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
	if checked := s.checkedBundles(); s.progress != nil {
		s.renderBundlePicker(c, "bundle-card-", "bundle-required-slot", s.progress.Bundles, true, len(checked))
	}
}

func bundleStatusBadgeMinWidth(c *ui.Context, bundle string) float32 {
	t := tokens(c)
	return dotBadgeMinWidth(c, t.Type.Caption, 6+t.Density.Tight,
		bundle+" · "+stateLabel("run_complete"), bundle+" · "+stateLabel("run_incomplete"),
		bundle+" · "+stateLabel("bound_missing"), bundle+" · "+stateLabel("running"),
		trf(c, "dashboard.bundle.failed_badge", "bundle", bundle))
}

func blockedPlan(b inferyard.BundleProgress) bool {
	args, e := inferyard.SplitCommand(emptyText(b.NextCommand))
	return e == nil && slices.Contains(args, "--plan")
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
	return core.WizardRequest{Command: s.nextCommand()}, true
}
