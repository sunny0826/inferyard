//go:build ui_debug && !release

package pages

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func previewDesignSystemScene(s *viewState) {
	s.downloads, s.selected, s.detailID = nil, "design_system", ""
}

func (p *previewSession) openDesignSystemScene() {
	for i, scene := range previewScenes {
		if scene.labelKey == "preview.scene.design_system" {
			p.loadScene(i)
			return
		}
	}
}

func colorHex(c ui.Color) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func contrastRatio(a, b ui.Color) float64 {
	lum := func(c ui.Color) float64 {
		lin := func(v uint8) float64 {
			s := float64(v) / 255.0
			if s <= 0.03928 {
				return s / 12.92
			}
			return math.Pow((s+0.055)/1.055, 2.4)
		}
		return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
	}
	la, lb := lum(a), lum(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func swatchRim(c *ui.Context) ui.Color {
	alpha := float32(.12)
	if c.Theme().Dark {
		alpha = .18
	}
	return tokens(c).Color.FgPrimary.Alpha(alpha)
}

func inlineHexChip(c *ui.Context, col ui.Color) {
	t := tokens(c)
	ui.Row(c).AlignItems(ui.Center).Gap(5).Children(func() {
		ui.Box(c).Size(10, 10).Radius(3).Shrink(0).Background(col).Border(1, swatchRim(c))
		ui.Text(c, colorHex(col)).FontSize(t.Type.ShellDetail).TextColor(t.Color.FgSecondary).FontFeatures("tnum").SingleLine()
	})
}

func (p *previewSession) designSystemView(c *ui.Context) {
	t := tokens(c)
	spec := studioAccentSpecFor(p.accentMode)
	pal := paletteFor(c, c.Theme().Dark)
	ui.Column(c).Grow(1).MinWidth(0).Fill().Padding(sidebar.HeaderHeight(c), 0, 0, 0).Children(func() {
		ui.Scroll(c.Key("design-system")).Grow(1).Padding(t.Density.Row, t.Density.Page, t.Density.Page, t.Density.Page).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.Section).Children(func() {
				p.dsHeaderCard(c, spec)
				p.dsButtonsAndSurfacesCard(c)
				p.dsStatesAndControlsCard(c)
				p.dsDotsEngineCard(c)
				p.dsTokensAndContrastCard(c, pal)
			})
		})
	})
}

func (p *previewSession) dsHeaderCard(c *ui.Context, spec studioAccentSpec) {
	t, rim, selected := tokens(c), swatchRim(c), core.NormalizeAccent(p.accentMode)
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Stack).Padding(t.Card.Padding), materialCard).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Wrap().Gap(t.Density.Row).Children(func() {
			ui.Column(c).Grow(1).MinWidth(220).Gap(t.Density.Hairline).Children(func() {
				heading(c, tr(c, spec.LabelKey), 2)
				ui.Text(c, tr(c, spec.DescKey)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
			prevTheme := p.themeMode
			ui.Box(c).MinWidth(184).Children(func() {
				previewCompactSegmentedField(c, tr(c, "preview.theme.label"), &p.themeMode, previewThemeOptions(c))
			})
			if p.themeMode != prevTheme {
				p.syncStateTheme()
				p.syncNativeTheme()
			}
		})
		ui.Row(c).FillWidth().Wrap().Gap(t.Density.Row).Children(func() {
			for _, cand := range studioAccentSpecs() {
				active := selected == cand.ID
				chip := ui.Row(c.Key(cand.ID)).AlignItems(ui.Center).MinHeight(32).Gap(t.Density.Row).
					Padding(t.Density.Tight, t.Density.Stack).Radius(t.Radius.Inset).
					Role(ui.RoleButton).Focusable().Label(tr(c, cand.LabelKey))
				if active {
					chip.Background(t.Color.AccentSelection).Border(1, t.Color.Accent)
				} else if chip.Hovered() {
					chip.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderStrong)
				} else {
					chip.Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
				}
				if chip.Clicked() {
					p.selectAccent(cand.ID)
				}
				chip.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(3).Children(func() {
						for _, col := range []ui.Color{cand.Light.Background, cand.Light.Accent, cand.Dark.Background, cand.Dark.Accent} {
							ui.Box(c).Size(10, 10).Radius(t.Radius.Full).Background(col).Border(1, rim)
						}
					})
					fg := t.Color.FgSecondary
					if active {
						fg = t.Color.FgPrimary
					}
					ui.Text(c, tr(c, cand.LabelKey)).FontSize(t.Type.Caption).TextColor(fg).SingleLine()
				})
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Wrap().Gap(t.Density.Row).Children(func() {
			ui.Text(c, tr(c, "preview.ds.jump_hint")).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
			for _, page := range []string{"overview", "services", "models", "engines", "benchmarks", "reports", "settings"} {
				if inlineButton(c, components.ButtonOutline, tr(c, "nav."+page)).Clicked() {
					p.state.selectPage(page)
				}
			}
		})
	})
}

func (p *previewSession) dsButtonsAndSurfacesCard(c *ui.Context) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Stack).Padding(t.Card.Padding), materialCard).Children(func() {
		heading(c, tr(c, "preview.ds.section.buttons"), 2)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			primaryButton(c, tr(c, "dashboard.candidate.start"))
			button(c, tr(c, "preview.ds.btn.secondary"))
			tertiaryButton(c, tr(c, "preview.ds.btn.tertiary"))
			ghostButton(c, tr(c, "preview.ds.btn.ghost"))
			dangerButton(c, tr(c, "preview.ds.btn.danger_soft"))
			solidDangerButton(c, tr(c, "preview.ds.btn.danger_solid"))
			primaryButton(c, tr(c, "preview.ds.btn.primary_disabled")).Disabled(true)
			leadingIconButton(c, components.ButtonPrimary, remixicon.Play, tr(c, "preview.ds.btn.icon_start"))
		})
		cols := 4
		if compactLayout(c) {
			cols = 2
		}
		ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
			for _, layer := range []struct {
				nameKey string
				kind    materialKind
				col     ui.Color
			}{
				{"preview.ds.surface.canvas", materialCanvas, t.Color.Canvas},
				{"preview.ds.surface.sunken", materialSunken, t.Color.Sunken},
				{"preview.ds.surface.card", materialCard, t.Color.Surface},
				{"preview.ds.surface.floating", materialFloating, t.Color.Elevated},
			} {
				box := applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Stack), layer.kind).Radius(t.Radius.Inset)
				if layer.kind == materialCanvas {
					box.Border(1, t.Color.BorderSubtle)
				}
				box.Children(func() {
					ui.Text(c, tr(c, layer.nameKey)).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary)
					inlineHexChip(c, layer.col)
				})
			}
		})
	})
}

func (p *previewSession) dsStatesAndControlsCard(c *ui.Context) {
	t := tokens(c)
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Stack).Padding(t.Card.Padding), materialCard).Children(func() {
		heading(c, tr(c, "preview.ds.section.states"), 2)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			badge(c, tr(c, "preview.ds.state.neutral"), stateNeutral, badgeOptions{Style: badgeSoft})
			badge(c, tr(c, "common.state.running"), stateInfo, badgeOptions{Style: badgeSoft})
			badge(c, tr(c, "common.state.completed"), stateSuccess, badgeOptions{Style: badgeSoft})
			badge(c, tr(c, "preview.ds.state.warning"), stateWarning, badgeOptions{Style: badgeSoft})
			badge(c, tr(c, "common.state.failed"), stateDanger, badgeOptions{Style: badgeSoft})
		})
		noticeBanner(c, noticeBannerOptions{Kind: stateInfo, Size: bannerCompact, Message: tr(c, "preview.ds.banner.info")})
		noticeBanner(c, noticeBannerOptions{Kind: stateDanger, Title: tr(c, "preview.ds.banner.danger_title"), Message: tr(c, "preview.ds.banner.danger")})
		errorRecoveryBannerWithHeadline(c, tr(c, "services.failed.title"), "", &core.ApiError{
			Code:    "engine_exited",
			Message: tr(c, "core.engine.err.exited"),
			Details: map[string]any{
				"log_tail": "strata generate: memory guard: limit 64.0 GiB, available 43.0 GiB\nstrata generate: native_experts.txt: layer 0 blob is 1382400 B but its formats make 884736",
			},
		}, func() {
			outlineIconButton(c, remixicon.FileText, tr(c, "services.card.action.log"))
			primaryIconButton(c, remixicon.RotateCw, tr(c, "services.card.action.retry"))
		})
		progressBar(c, 0.68, tr(c, "preview.ds.progress.active"))
		monoField(c, tr(c, "preview.ds.control.input"), tr(c, "preview.ds.control.input_hint"), "http://127.0.0.1:48857", "", &p.dsInput)
		switchField(c, tr(c, "preview.ds.control.switch"), tr(c, "preview.ds.control.switch_desc"), &p.dsSwitch)
		components.Checkbox(c, &p.dsCheck, tr(c, "preview.ds.control.checkbox"))
	})
}

type dsDotsDemoState struct {
	statusIdx int
	morphIdx  int
	progIdx   int
}

func (p *previewSession) dsDotsEngineCard(c *ui.Context) {
	t := tokens(c)
	cardBox := applyMaterial(c, ui.Column(c.Key("ds-dots-card")).FillWidth().Gap(t.Density.Stack).Padding(t.Card.Padding), materialCard)
	st := ui.Local(cardBox, "ds-dots-demo", func() dsDotsDemoState { return dsDotsDemoState{progIdx: 1} })
	progressSteps := [3]float64{0.25, 0.68, 1.0}
	progVal := progressSteps[max(0, min(st.progIdx, len(progressSteps)-1))]
	morphChoices := []dots.MorphName{dots.MorphFly, dots.MorphWave, dots.MorphSweep, dots.MorphDissolve}
	morphKind := morphChoices[max(0, min(st.morphIdx, len(morphChoices)-1))]
	statusPattern, statusColor := dots.PatternSpinner, t.Color.Active.Solid
	switch st.statusIdx {
	case 1:
		statusPattern, statusColor = dots.PatternCheck, t.Color.Success.Solid
	case 2:
		statusPattern, statusColor = dots.PatternCross, t.Color.Danger.Solid
	}
	cardBox.Children(func() {
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			heading(c, tr(c, "preview.ds.section.dots"), 2).Grow(1)
			segmentedControl(c, tr(c, "preview.ds.dots.state_label"), &st.statusIdx, []components.NativeSelectOption[int]{
				{Value: 0, Label: tr(c, "preview.ds.dots.state_running")},
				{Value: 1, Label: tr(c, "preview.ds.dots.state_done")},
				{Value: 2, Label: tr(c, "common.state.failed")},
			})
			segmentedControl(c, tr(c, "preview.ds.dots.morph_label"), &st.morphIdx, []components.NativeSelectOption[int]{
				{Value: 0, Label: "fly"}, {Value: 1, Label: "wave"}, {Value: 2, Label: "sweep"}, {Value: 3, Label: "dissolve"},
			})
		})
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			dotMatrix(c, dotMatrixOptions{Key: "ds-dots-live-morph", Pattern: statusPattern, Lattice: dots.LatticeCircle, Size: 28, Grid: 7, Color: statusColor, Morph: morphKind, Decorative: true})
			dotMatrix(c, dotMatrixOptions{Key: "ds-dots-progress-ring", Pattern: dots.PatternProgressRing, Lattice: dots.LatticeCircle, Size: 26, Grid: 7, Value: progVal, Color: t.Color.Active.Solid, Decorative: true})
			if inlineButton(c, components.ButtonGhost, tr(c, "preview.ds.dots.step_progress")).Clicked() {
				st.progIdx = (st.progIdx + 1) % len(progressSteps)
			}
			dotMatrix(c, dotMatrixOptions{Key: "ds-dots-spectrum", Pattern: dots.PatternSpectrum, Lattice: dots.LatticeHex, Size: 24, Palette: t.Color.Chart[:4], Decorative: true})
		})
	})
}

func (p *previewSession) dsTokensAndContrastCard(c *ui.Context, pal paletteColors) {
	t := tokens(c)
	dark := c.Theme().Dark
	priTok, secTok := tactilePrimaryTokens(dark), tactileSecondaryTokens(dark)
	checks := []struct {
		labelKey string
		fg, bg   ui.Color
	}{
		{"preview.ds.contrast.body", t.Color.FgPrimary, t.Color.Surface},
		{"preview.ds.contrast.muted", t.Color.FgSecondary, t.Color.Surface},
		{"preview.ds.contrast.primary_btn", priTok.Rest.Label, priTok.Rest.FaceFrom},
		{"preview.ds.contrast.secondary_btn", secTok.Rest.Label, secTok.Rest.FaceTo},
		{"preview.ds.contrast.danger_btn", pal.Buttons.DangerFg, pal.Buttons.DangerBg},
		{"preview.ds.contrast.success_badge", t.Color.Success.Fg, t.Color.Success.SubtleBg},
	}
	applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Stack).Padding(t.Card.Padding), materialCard).Children(func() {
		heading(c, tr(c, "preview.ds.section.audit"), 2)
		cols := 3
		if compactLayout(c) {
			cols = 1
		}
		ui.Grid(c).Columns(cols).Gap(t.Density.Row).Children(func() {
			for _, chk := range checks {
				ratio, kind := contrastRatio(chk.fg, chk.bg), stateSuccess
				if ratio < 4.5 {
					kind = stateWarning
				}
				applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
					ui.Text(c, tr(c, chk.labelKey)).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1)
					badge(c, fmt.Sprintf("%.2f:1 AA", ratio), kind, badgeOptions{Size: sizeSM})
				})
			}
		})
	})
}
