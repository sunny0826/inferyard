package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
)

func (s *viewState) renderStarterActionBar(c *ui.Context, st *downloadsUIState, chosen starterOption, contextMode string, onCanvas bool) {
	t := tokens(c)
	actionRow := func() {
		ui.Row(c.Key("starter-model-source-row")).Grow(1).MinWidth(0).MinHeight(t.Control.MD).Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			secondaryCaption(c, tr(c, "downloads.starter.model_source")).Shrink(0).SingleLine()
			ui.Box(c).MaxWidthPercent(100).MinWidth(0).AlignItems(ui.Start).Children(func() {
				if chosen.Engine == "polystrata" {
					ui.Box(c.Key("starter-source-polystrata")).Children(func() {
						prev := st.polystrataModelSource
						segmentedControl(c, tr(c, "downloads.starter.polystrata_source_label"), &st.polystrataModelSource, []components.NativeSelectOption[string]{
							{Value: "auto", Label: tr(c, "downloads.source.auto")}, {Value: "modelscope", Label: "ModelScope"}, {Value: "huggingface", Label: "Hugging Face"},
						})
						if st.polystrataModelSource != prev {
							st.setPolystrataModelSource(st.polystrataModelSource)
						}
					})
				} else if !starterOptionHasModelScopeMirror(chosen) {
					inlineBadge(c, "Hugging Face", stateNeutral, badgeOptions{Style: badgeOutline, Size: sizeSM})
				} else {
					ui.Box(c.Key("starter-source-direct")).Children(func() {
						prev := st.modelSource
						segmentedControl(c, tr(c, "downloads.starter.direct_source_label"), &st.modelSource, []components.NativeSelectOption[string]{
							{Value: "modelscope", Label: "ModelScope"}, {Value: "huggingface", Label: "Hugging Face"},
						})
						if st.modelSource != prev {
							st.setDirectModelSource(st.modelSource)
						}
					})
				}
			})
		})
		hWrapCenter(c, t.Density.Tight, func() {
			if contextMode == "dashboard" {
				outlineButton(c, tr(c, "common.action.go_overview")).OnClick(s.openDownloadsWithStarterExpanded)
			}
			s.starterPrimaryCTA(c, st, chosen, contextMode == "dashboard")
		})
	}

	bar := ui.Row(c.Key("starter-action-bar")).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Transition(sizeHeightTransition(c))
	if onCanvas {
		applyMaterial(c, bar.Padding(12, t.Card.PaddingX), materialCard).Children(actionRow)
	} else {
		cardDivider(c)
		bar.Children(actionRow)
	}
}
