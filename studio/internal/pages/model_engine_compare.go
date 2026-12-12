package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
)

func (s *viewState) modelEngineDialog(c *ui.Context) {
	st := &s.modelLibrary
	title := tr(c, "models.card.compare")
	var m core.ModelAsset
	var ch modelEngineChoices
	if st.compareOpen {
		m, _ = s.findModelAsset(st.compareKey.name)
		if !m.Available || s.modelEngineKey(m) != st.compareKey || s.selected != "models" || s.modelsTab != modelsTabInstalled {
			st.compareOpen = false
		} else {
			ch = s.modelEngineChoices(m, s.modelEngineInventory(s.activeRegistry().Engines))
			if len(ch.ready)+len(ch.install) == 0 {
				st.compareOpen = false
			}
		}
	}
	studioDialog(c.Key("compare-model-engines"), &st.compareOpen, components.DialogOptions{Label: title}, func(panel ui.Element) {
		if len(ch.ready)+len(ch.install) == 0 {
			return
		}
		selected, _ := s.cardEngine(m, ch)
		panel.Width(c.Theme().Space(122)).MaxWidthPercent(92).Children(func() {
			design.DialogScrollScaffold(c, "model-engine-comparison", func() {
				heading(c, title, 2)
				secondaryCaption(c, m.Name).MaxLines(2)
			}, func() {
				for i, e := range ch.ready {
					s.compareEngineRow(c, ch, e, selected.Name == e.Name, i == 0, false)
				}
				for i, e := range ch.install {
					s.compareEngineRow(c, ch, e, false, i == 0 && len(ch.ready) == 0, true)
				}
			}, func() {
				dialogActionsRow(c, func() {
					button(c, tr(c, "common.cancel")).OnClick(func() { st.compareOpen = false })
					primaryButton(c, tr(c, "models.card.follow")).OnClick(func() {
						delete(st.enginePicks, st.compareKey)
						st.compareOpen = false
					})
				})
			})
		})
	})
}

func (s *viewState) compareEngineRow(c *ui.Context, ch modelEngineChoices, e core.EngineAsset, selected, recommended, install bool) {
	t := tokens(c)
	label := modelEngineLabel(e)
	text := label
	if recommended {
		text = trf(c, pick(install, "models.card.recommend_install", "models.card.recommended_engine"), "engine", label)
	}
	row := ui.Column(c.Key("compare-"+e.Name)).FillWidth().MinWidth(0).Gap(t.Density.Tight).
		Padding(t.Density.Stack).Radius(t.Radius.Inset).Border(1, t.Color.BorderDefault).
		Role(ui.RoleButton).Focusable().Label(trf(c, pick(install, "models.card.install_engine", "models.card.select_engine"), "engine", label))
	if selected {
		row.Background(t.Color.AccentSubtleBg).Border(1, stateScale(c, stateInfo).Fg)
	} else if row.Hovered() {
		row.Background(t.Color.SurfaceHover)
	}
	if install {
		row.Disabled(!s.activeNodeOnline() || s.busy)
	}
	row.Children(func() {
		hWrapCenter(c, t.Density.Row, func() {
			renderBrandEngineIcon(c, e.Family, 16, t.Color.FgSecondary)
			ui.Text(c, text).FontSize(t.Type.Body).FontWeight(600).TextColor(pick(selected, stateScale(c, stateInfo).Fg, t.Color.FgPrimary))
			ui.Box(c).Grow(1)
			secondaryCaption(c, tr(c, pick(install, "models.card.needs_install", "downloads.badge.installed")))
		}).FillWidth()
		details := []string{core.EngineDisplayVersion(e), s.engineComputeBackend(e)}
		if rec := ch.speed(e); !install && rec.TokensPerSecond > 0 {
			details = append(details, trf(c, "models.card.measured", "rate", fmt.Sprintf("%.1f", rec.TokensPerSecond)))
		}
		secondaryCaption(c, strings.Join(nonEmptyStrings(details...), " · ")).FontFeatures("tnum")
	})
	if row.Clicked() {
		if install {
			s.openModelEngineInstall(e, ch.releases[e.Name])
		} else {
			setMap(&s.modelLibrary.enginePicks, s.modelLibrary.compareKey, e.Name)
		}
		s.modelLibrary.compareOpen = false
	}
}
