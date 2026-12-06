package pages

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type shareCardDialogState struct {
	open      bool
	spec      shareCardSpec
	opts      shareCardOptions
	renderSeq uint64
	rendering bool
	renderErr string
	pngBytes  []byte
	preview   *ui.Bitmap
	imgW      int
	imgH      int
	exporting bool
}

func (s *viewState) activeShareCardSink() shareCardSink {
	if s.shareCardSink != nil {
		return s.shareCardSink
	}
	return osShareCardSink{}
}

func (s *viewState) shareCardHardwareForNode(nodeID string) string {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" || nodeID == core.LocalNodeID {
		return shareCardHardwareFromDeviceSnapshot(s.device.Snapshot)
	}
	if node, ok := s.findNode(nodeID); ok {
		return shareCardHardwareFromDeviceSnapshot(node.DeviceSnapshot.Snapshot)
	}
	return ""
}

func (s *viewState) openShareCard(c *ui.Context, spec shareCardSpec) {
	if len(spec.Entries) == 0 {
		return
	}
	dark := false
	loc := l10n.CurrentLocale()
	if c != nil {
		dark = c.Theme().Dark
		loc = contextLocale(c)
	}
	st := &shareCardDialogState{
		open: true,
		spec: spec,
		opts: shareCardOptions{
			Template:     spec.DefaultTemplate,
			Ratio:        shareCardDefaultRatio,
			ThemeMode:    core.ThemeSystem,
			Accent:       activeAccent(),
			StudioDark:   dark,
			HideHardware: false,
			Locale:       loc,
		},
	}
	s.shareCard = st
	s.triggerShareCardRender()
}

func (s *viewState) closeShareCard() {
	if s.shareCard == nil {
		return
	}
	s.shareCard.open = false
	s.shareCard.pngBytes = nil
	s.shareCard.preview = nil
	s.shareCard.rendering = false
	s.shareCard.exporting = false
}

func (s *viewState) triggerShareCardRender() {
	st := s.shareCard
	if st == nil || !st.open {
		return
	}
	st.renderSeq++
	seq := st.renderSeq
	spec := st.spec
	opts := st.opts
	st.rendering = true
	st.renderErr = ""

	if s.win == nil && s.updateWindow == nil {
		pngBytes, img, err := renderShareCardPNG(spec, opts)
		st.rendering = false
		if err != nil {
			st.renderErr = err.Error()
			st.pngBytes = nil
			st.preview = nil
			return
		}
		st.pngBytes = pngBytes
		st.preview = ui.NewBitmap(img)
		st.imgW, st.imgH = img.Bounds().Dx(), img.Bounds().Dy()
		return
	}

	go func() {
		pngBytes, img, err := renderShareCardPNG(spec, opts)
		var bmp *ui.Bitmap
		var w, h int
		if err == nil && img != nil {
			bmp = ui.NewBitmap(img)
			w, h = img.Bounds().Dx(), img.Bounds().Dy()
		}
		s.updateView(func() {
			if s.shareCard != st || !st.open || st.renderSeq != seq {
				return
			}
			st.rendering = false
			if err != nil {
				st.renderErr = err.Error()
				st.pngBytes = nil
				st.preview = nil
				return
			}
			st.pngBytes = pngBytes
			st.preview = bmp
			st.imgW, st.imgH = w, h
		})
	}()
}

func (s *viewState) copyShareCardImage(c *ui.Context) {
	st := s.shareCard
	if st == nil || st.exporting || len(st.pngBytes) == 0 {
		return
	}
	sink := s.activeShareCardSink()
	data := st.pngBytes
	loc := contextLocale(c)
	if s.win == nil && s.updateWindow == nil {
		if err := sink.CopyPNG(data); err != nil {
			s.enqueueErrorToast(l10n.T(loc, "share_card.toast.copy_failed"))
			return
		}
		s.enqueueStatusToast(l10n.T(loc, "share_card.toast.copied"))
		return
	}
	st.exporting = true
	go func() {
		err := sink.CopyPNG(data)
		s.updateView(func() {
			if s.shareCard == st {
				st.exporting = false
			}
			if err != nil {
				s.enqueueErrorToast(l10n.T(loc, "share_card.toast.copy_failed"))
				return
			}
			s.enqueueStatusToast(l10n.T(loc, "share_card.toast.copied"))
		})
	}()
}

func (s *viewState) saveShareCardImage(c *ui.Context) {
	st := s.shareCard
	if st == nil || st.exporting || len(st.pngBytes) == 0 {
		return
	}
	sink := s.activeShareCardSink()
	data := st.pngBytes
	loc := contextLocale(c)
	title := l10n.T(loc, "share_card.dialog.save_title")
	defaultName := st.spec.SuggestedFilename
	if defaultName == "" {
		defaultName = "inferyard-benchmark.png"
	}
	win := s.win
	if s.win == nil && s.updateWindow == nil {
		saved, cancelled, err := sink.SavePNG(win, title, defaultName, data)
		if err != nil {
			s.enqueueErrorToast(l10n.T(loc, "share_card.toast.save_failed"))
			return
		}
		if !cancelled {
			s.enqueueStatusToast(l10n.Tf(loc, "share_card.toast.saved", "name", filepath.Base(saved)))
		}
		return
	}
	st.exporting = true
	go func() {
		saved, cancelled, err := sink.SavePNG(win, title, defaultName, data)
		s.updateView(func() {
			if s.shareCard == st {
				st.exporting = false
			}
			if err != nil {
				s.enqueueErrorToast(l10n.T(loc, "share_card.toast.save_failed"))
				return
			}
			if !cancelled {
				s.enqueueStatusToast(l10n.Tf(loc, "share_card.toast.saved", "name", filepath.Base(saved)))
			}
		})
	}()
}

func shareCardTemplateLabelKey(tpl shareCardTemplate) string {
	switch tpl {
	case shareTemplateQwenGrid:
		return "share_card.template.qwen_grid"
	case shareTemplatePareto:
		return "share_card.template.pareto"
	case shareTemplateSingle:
		return "share_card.template.single"
	case shareTemplateLeaderboard:
		return "share_card.template.leaderboard"
	default:
		return "share_card.template.qwen_grid"
	}
}

func (s *viewState) shareCardDialog(c *ui.Context) {
	st := s.shareCard
	open := st != nil && st.open
	title := tr(c, "share_card.dialog.title")
	if !open {
		studioDialog(c.Key("share-card-dialog"), &open, components.DialogOptions{Label: title}, nil)
		return
	}

	curAccent := activeAccent()
	curDark := c.Theme().Dark
	curLoc := contextLocale(c)
	if st.opts.Accent != curAccent || st.opts.StudioDark != curDark || st.opts.Locale != curLoc {
		st.opts.Accent = curAccent
		st.opts.StudioDark = curDark
		st.opts.Locale = curLoc
		s.triggerShareCardRender()
	}

	t := tokens(c)
	winW, winH := c.Size()
	modalW := min(float32(980), max(float32(620), winW-64))
	previewH := min(float32(520), max(float32(300), winH-250))

	studioDialog(c.Key("share-card-dialog"), &open, components.DialogOptions{
		Label: title,
	}, func(panel ui.Element) {
		panel.Width(modalW)
		ui.Column(c).FillWidth().Gap(t.Density.Stack).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				titleEl := ui.Text(c, title).FontWeight(650).FontSize(t.Type.CardTitle).TextColor(t.Color.FgPrimary).MinWidth(0).SingleLine()
				studioTooltipIfTruncated(c, titleEl, title, title, t.Type.CardTitle, true)
				if st.imgW > 0 && st.imgH > 0 {
					sizeLabel := trf(c, "share_card.dialog.size_badge", "width", st.imgW, "height", st.imgH)
					inlineBadge(c, sizeLabel, stateNeutral, badgeOptions{Size: sizeSM, Style: badgeSoft})
				}
				ui.Spacer(c)
				if outlineIconButton(c, remixicon.X, tr(c, "share_card.dialog.close")).Clicked() {
					open = false
				}
			})

			stacked := modalW < 740
			buildStage := func() {
				applyMaterial(c, ui.Box(c).FillWidth().Height(previewH).Radius(t.Radius.Control).
					AlignItems(ui.Center).Justify(ui.Center).Padding(18), materialSunken).Children(func() {
					if st.preview != nil {
						bmp := st.preview
						ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
							bw, bh := ui.ImageSize(bmp)
							if bw <= 0 || bh <= 0 || r.W <= 0 || r.H <= 0 {
								return
							}
							scale := min(r.W/bw, r.H/bh)
							dw, dh := bw*scale, bh*scale
							dst := ui.Rect{
								X: r.X + (r.W-dw)/2,
								Y: r.Y + (r.H-dh)/2,
								W: dw,
								H: dh,
							}
							p.Shadow(dst, 10, 0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.16))
							p.Clip(dst, 10, func() {
								p.Image(bmp, dst, ui.Contain)
							})
						})
					} else if st.rendering {
						ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
							dotLoader(c, dots.PatternOrbit, 16, t.Color.Accent, "")
							prettyText(c, tr(c, "share_card.dialog.rendering")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
						})
					} else if st.renderErr != "" {
						prettyText(c, tr(c, "share_card.dialog.render_failed")).FontSize(t.Type.Caption).TextColor(t.Color.Danger.Fg)
					}
				})
			}

			buildControls := func() {
				changed := false
				ui.Column(c).FillWidth().Gap(t.Density.Section).Children(func() {
					if len(st.spec.AllowedTemplates) > 1 {
						prevTpl := st.opts.Template
						ui.Column(c).FillWidth().Gap(t.Density.Tight + 2).Children(func() {
							balancedText(c, tr(c, "share_card.field.template")).FontSize(t.Type.Caption).FontWeight(600).TextColor(t.Color.FgSecondary)
							ui.RadioGroup(c.Key("share-card-template"), func() {
								for _, tpl := range st.spec.AllowedTemplates {
									active := st.opts.Template == tpl
									label := tr(c, shareCardTemplateLabelKey(tpl))
									item := ui.RadioBase(c, &st.opts.Template, tpl).FillWidth().Height(t.Control.SM).Radius(t.Radius.Control).
										Padding(0, 10).AlignItems(ui.Center).Justify(ui.Start).Label(label)
									switch {
									case active:
										bdr := t.Color.Accent.Alpha(0.45)
										if c.Preferences().HighContrast {
											bdr = t.Color.Accent
										}
										item.Background(t.Color.AccentSelection).Border(1, bdr)
									case item.Pressed():
										item.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
									case item.Hovered():
										item.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
									default:
										item.Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
									}
									item.Children(func() {
										txt := ui.Text(c, label).FontSize(t.Type.Caption).SingleLine()
										if active {
											txt.FontWeight(650).TextColor(t.Color.Accent)
										} else {
											txt.TextColor(t.Color.FgPrimary)
										}
									})
								}
							}).FillWidth().Gap(t.Density.Tight).Label(tr(c, "share_card.field.template"))
						})
						if st.opts.Template != prevTpl {
							changed = true
						}
					}

					prevRatio := st.opts.Ratio
					shareCardSegmented(c, tr(c, "share_card.field.ratio"), &st.opts.Ratio, []shareCardSegOpt[shareCardRatio]{
						{Label: tr(c, "share_card.ratio.landscape"), Value: shareRatioLandscape},
						{Label: tr(c, "share_card.ratio.portrait"), Value: shareRatioPortrait},
					})
					if st.opts.Ratio != prevRatio {
						changed = true
					}

					prevTheme := st.opts.ThemeMode
					shareCardSegmented(c, tr(c, "share_card.field.appearance"), &st.opts.ThemeMode, []shareCardSegOpt[string]{
						{Label: tr(c, "share_card.theme.follow"), Value: core.ThemeSystem},
						{Label: tr(c, "share_card.theme.light"), Value: core.ThemeLight},
						{Label: tr(c, "share_card.theme.dark"), Value: core.ThemeDark},
					})
					if st.opts.ThemeMode != prevTheme {
						changed = true
					}

					if strings.TrimSpace(st.spec.Hardware) != "" {
						ui.Column(c).FillWidth().Gap(t.Density.Tight + 2).Children(func() {
							balancedText(c, tr(c, "share_card.field.privacy")).FontSize(t.Type.Caption).FontWeight(600).TextColor(t.Color.FgSecondary)
							if components.Checkbox(c, &st.opts.HideHardware, tr(c, "share_card.field.hide_hardware")).Changed() {
								changed = true
							}
						})
					}
				})
				if changed {
					s.triggerShareCardRender()
				}
			}

			if stacked {
				ui.Column(c).FillWidth().Gap(t.Density.Stack).Children(func() {
					buildStage()
					buildControls()
				})
			} else {
				ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(t.Density.Section).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Children(buildStage)
					ui.Box(c).Width(230).Shrink(0).Children(buildControls)
				})
			}

			ready := len(st.pngBytes) > 0 && !st.rendering && !st.exporting
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
				if button(c, tr(c, "share_card.dialog.cancel")).Clicked() {
					open = false
				}
				ui.Spacer(c)
				if button(c, tr(c, "share_card.dialog.save")).Disabled(!ready).Clicked() {
					s.saveShareCardImage(c)
				}
				if primaryButton(c, tr(c, "share_card.dialog.copy")).Disabled(!ready).Clicked() {
					s.copyShareCardImage(c)
				}
			})
		})
	})

	if !open {
		s.closeShareCard()
	}
}

type shareCardSegOpt[T comparable] struct {
	Label string
	Value T
}

func shareCardSegmented[T comparable](c *ui.Context, title string, selected *T, options []shareCardSegOpt[T]) {
	t := tokens(c)
	idx := 0
	for i, opt := range options {
		if opt.Value == *selected {
			idx = i
			break
		}
	}
	ui.Column(c).FillWidth().Gap(t.Density.Tight + 2).Children(func() {
		balancedText(c, title).FontSize(t.Type.Caption).FontWeight(600).TextColor(t.Color.FgSecondary)
		seg := ui.SegmentedBase(c, &idx, len(options))
		trackR := t.Radius.Control
		itemR := concentricRadius(trackR, 2)
		seg.Track.FillWidth().AlignItems(ui.Center).Gap(2).Padding(2).Radius(trackR).
			Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(title).Children(func() {
			for i, opt := range options {
				active := i == idx
				item := seg.Segment(i).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).
					Padding(5, 6).Radius(itemR).Label(opt.Label)
				if active {
					bdr := t.Color.BorderSubtle
					if c.Preferences().HighContrast {
						bdr = stateColor(c, stateActive)
					}
					applyShadow(item.Background(t.Color.Surface).Border(1, bdr), t.Elevation.XS)
				} else if item.Pressed() {
					item.Background(t.Color.SurfacePressed).Border(1, ui.Color{})
				} else if item.Hovered() {
					item.Background(t.Color.Surface.Alpha(.6)).Border(1, ui.Color{})
				} else {
					item.Border(1, ui.Color{})
				}
				item.Children(func() {
					ui.Box(c).MinWidth(boldStableWidth(c, opt.Label, t.Type.Caption)).AlignItems(ui.Center).Children(func() {
						lbl := ui.Text(c, opt.Label).FontSize(t.Type.Caption).SingleLine()
						if active {
							lbl.FontWeight(600).TextColor(t.Color.FgPrimary)
						} else {
							lbl.TextColor(t.Color.FgSecondary)
						}
					})
				})
			}
		})
		if seg.Track.Changed() && idx >= 0 && idx < len(options) {
			*selected = options[idx].Value
		}
	})
}
