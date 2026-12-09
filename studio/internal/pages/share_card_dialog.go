package pages

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/dots"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/l10n"
)

type shareCardDialogState struct {
	open, rendering, exporting bool
	spec                       shareCardSpec
	opts                       shareCardOptions
	renderSeq                  uint64
	renderErr                  string
	pngBytes                   []byte
	preview                    *ui.Bitmap
	imgW, imgH                 int
}

type shareCardSink interface {
	CopyPNG(pngBytes []byte) error
	SavePNG(win *mygo.Window, title, defaultName string, pngBytes []byte) (savedPath string, cancelled bool, err error)
}

type osShareCardSink struct{}

func (osShareCardSink) CopyPNG(pngBytes []byte) error {
	if len(pngBytes) == 0 {
		return errors.New("empty image")
	}
	return mygo.Clipboard.WriteImage(pngBytes)
}

func (osShareCardSink) SavePNG(win *mygo.Window, title, defaultName string, pngBytes []byte) (string, bool, error) {
	if len(pngBytes) == 0 {
		return "", false, errors.New("empty image")
	}
	dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent: win, Title: title, DefaultPath: defaultName,
		Filters: []mygo.FileFilter{{Name: "PNG", Extensions: []string{"png"}}},
	})
	if err != nil || dest == "" {
		return "", err == nil, err
	}
	if filepath.Ext(dest) == "" {
		dest += ".png"
	}
	if err := writeFileAtomic(dest, pngBytes, 0o644); err != nil {
		return "", false, err
	}
	return dest, false, nil
}

func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".inferyard-card-*.tmp")
	if err != nil {
		return err
	}
	tmpPath, cleanup := tmp.Name(), true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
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
	dark, loc := false, l10n.CurrentLocale()
	if c != nil {
		dark, loc = c.Theme().Dark, contextLocale(c)
	}
	s.shareCard = &shareCardDialogState{
		open: true, spec: spec,
		opts: shareCardOptions{
			Template: spec.DefaultTemplate, Ratio: shareCardDefaultRatio, ThemeMode: core.ThemeSystem,
			Accent: activeAccentFor(c), StudioDark: dark, Locale: loc,
		},
	}
	s.triggerShareCardRender()
}

func (s *viewState) closeShareCard() {
	if s.shareCard != nil {
		s.shareCard.open, s.shareCard.pngBytes, s.shareCard.preview, s.shareCard.rendering, s.shareCard.exporting = false, nil, nil, false, false
	}
}

func (s *viewState) runShareCardAsync(work func() func()) {
	if s.win == nil && s.updateWindow == nil {
		if apply := work(); apply != nil {
			apply()
		}
		return
	}
	go func() {
		if apply := work(); apply != nil {
			s.updateView(apply)
		}
	}()
}

func (s *viewState) triggerShareCardRender() {
	st := s.shareCard
	if st == nil || !st.open {
		return
	}
	st.renderSeq++
	seq, spec, opts := st.renderSeq, st.spec, st.opts
	st.rendering, st.renderErr = true, ""
	s.runShareCardAsync(func() func() {
		pngBytes, img, err := renderShareCardPNG(spec, opts)
		var bmp *ui.Bitmap
		var w, h int
		if err == nil && img != nil {
			bmp, w, h = ui.NewBitmap(img), img.Bounds().Dx(), img.Bounds().Dy()
		}
		return func() {
			if s.shareCard != st || !st.open || st.renderSeq != seq {
				return
			}
			st.rendering = false
			if err != nil {
				st.renderErr, st.pngBytes, st.preview = err.Error(), nil, nil
				return
			}
			st.pngBytes, st.preview, st.imgW, st.imgH = pngBytes, bmp, w, h
		}
	})
}

func (s *viewState) runShareCardExport(c *ui.Context, work func(sink shareCardSink, data []byte, loc string) (statusToast, errToast string)) {
	st := s.shareCard
	if st == nil || st.exporting || len(st.pngBytes) == 0 {
		return
	}
	sink, data, loc := s.activeShareCardSink(), st.pngBytes, contextLocale(c)
	if s.win != nil || s.updateWindow != nil {
		st.exporting = true
	}
	s.runShareCardAsync(func() func() {
		statusMsg, errMsg := work(sink, data, loc)
		return func() {
			if s.shareCard == st {
				st.exporting = false
			}
			if errMsg != "" {
				s.enqueueErrorToast(errMsg)
			} else if statusMsg != "" {
				s.enqueueStatusToast(statusMsg)
			}
		}
	})
}

func (s *viewState) copyShareCardImage(c *ui.Context) {
	s.runShareCardExport(c, func(sink shareCardSink, data []byte, loc string) (string, string) {
		if err := sink.CopyPNG(data); err != nil {
			return "", l10n.T(loc, "share_card.toast.copy_failed")
		}
		return l10n.T(loc, "share_card.toast.copied"), ""
	})
}

func (s *viewState) saveShareCardImage(c *ui.Context) {
	st := s.shareCard
	if st == nil {
		return
	}
	defaultName, win := cmp.Or(st.spec.SuggestedFilename, "inferyard-benchmark.png"), s.win
	s.runShareCardExport(c, func(sink shareCardSink, data []byte, loc string) (string, string) {
		saved, cancelled, err := sink.SavePNG(win, l10n.T(loc, "share_card.dialog.save_title"), defaultName, data)
		if err != nil {
			return "", l10n.T(loc, "share_card.toast.save_failed")
		}
		if cancelled {
			return "", ""
		}
		return l10n.Tf(loc, "share_card.toast.saved", "name", filepath.Base(saved)), ""
	})
}

var shareCardTemplateKeys = [...]string{
	shareTemplateQwenGrid: "share_card.template.qwen_grid", shareTemplatePareto: "share_card.template.pareto",
	shareTemplateSingle: "share_card.template.single", shareTemplateLeaderboard: "share_card.template.leaderboard",
}

func shareCardTemplateLabelKey(tpl shareCardTemplate) string {
	if int(tpl) < len(shareCardTemplateKeys) {
		return shareCardTemplateKeys[tpl]
	}
	return shareCardTemplateKeys[shareTemplateQwenGrid]
}

type shareCardDialogMetrics struct {
	modalW, previewH float32
}

func (s *viewState) shareCardDialog(c *ui.Context) {
	st := s.shareCard
	open, title := st != nil && st.open, tr(c, "share_card.action.export")
	if !open {
		studioDialog(c.Key("share-card-dialog"), &open, components.DialogOptions{Label: title}, nil)
		return
	}
	curAccent, curDark, curLoc := activeAccentFor(c), c.Theme().Dark, contextLocale(c)
	if st.opts.Accent != curAccent || st.opts.StudioDark != curDark || st.opts.Locale != curLoc {
		st.opts.Accent, st.opts.StudioDark, st.opts.Locale = curAccent, curDark, curLoc
		s.triggerShareCardRender()
	}

	winW, winH := c.Size()
	metrics := shareCardDialogMetrics{
		modalW:   min(float32(980), max(float32(320), winW-64)),
		previewH: min(float32(520), max(float32(260), winH-250)),
	}
	studioDialog(c.Key("share-card-dialog"), &open, components.DialogOptions{Label: title}, func(panel ui.Element) {
		panel.Width(metrics.modalW).MaxWidthPercent(94).Children(func() {
			s.shareCardDialogScaffold(c, st, &open, title, metrics)
		})
	})
	if !open {
		s.closeShareCard()
	}
}

func (s *viewState) shareCardDialogScaffold(c *ui.Context, st *shareCardDialogState, open *bool, title string, metrics shareCardDialogMetrics) {
	t := tokens(c)
	ready := len(st.pngBytes) > 0 && !st.rendering && !st.exporting
	design.DialogScrollScaffold(c, "share-card-dialog-scroll",
		func() {
			hCenter(c, t.Density.Row, func() {
				truncText(c, title, t.Type.CardTitle, 650, t.Color.FgPrimary, false)
				if st.imgW > 0 && st.imgH > 0 {
					smBadge(c, trf(c, "share_card.dialog.size_badge", "width", st.imgW, "height", st.imgH), stateNeutral, badgeSoft)
				}
				ui.Spacer(c)
				if outlineIconButton(c, remixicon.X, tr(c, "common.close")).Clicked() {
					*open = false
				}
			}).FillWidth().MinWidth(0)
		},
		func() {
			buildStage := func() { renderShareCardStage(c, st, metrics.previewH) }
			buildControls := func() { s.renderShareCardControls(c, st) }
			if metrics.modalW < 740 {
				vStack(c, t.Density.Stack, func() {
					buildStage()
					buildControls()
				})
				return
			}
			ui.Row(c).FillWidth().MinWidth(0).AlignItems(ui.Start).Gap(t.Density.Section).Children(func() {
				ui.Box(c).Grow(1).MinWidth(0).Children(buildStage)
				ui.Box(c).Width(230).Shrink(0).Children(buildControls)
			})
		},
		func() {
			if button(c, tr(c, "common.cancel")).Clicked() {
				*open = false
			}
			ui.Spacer(c)
			button(c, tr(c, "share_card.dialog.save")).Disabled(!ready).OnClick(func() { s.saveShareCardImage(c) })
			primaryButton(c, tr(c, "share_card.dialog.copy")).Disabled(!ready).OnClick(func() { s.copyShareCardImage(c) })
		},
	)
}

func renderShareCardStage(c *ui.Context, st *shareCardDialogState, previewH float32) {
	t := tokens(c)
	applyMaterial(c, ui.Box(c).FillWidth().Height(previewH).Radius(t.Radius.Control).
		AlignItems(ui.Center).Justify(ui.Center).Padding(18), materialSunken).Children(func() {
		switch {
		case st.preview != nil:
			bmp := st.preview
			ui.Box(c).Fill().Draw(func(p *ui.Painter, r ui.Rect) {
				bw, bh := ui.ImageSize(bmp)
				if bw <= 0 || bh <= 0 || r.W <= 0 || r.H <= 0 {
					return
				}
				scale := min(r.W/bw, r.H/bh)
				dw, dh := bw*scale, bh*scale
				dst := ui.Rect{X: r.X + (r.W-dw)/2, Y: r.Y + (r.H-dh)/2, W: dw, H: dh}
				p.Shadow(dst, 10, 0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.16))
				p.Clip(dst, 10, func() { p.Image(bmp, dst, ui.Contain) })
			})
		case st.rendering:
			hCenter(c, t.Density.Row, func() {
				dotLoader(c, dots.PatternOrbit, 16, t.Color.Accent, "")
				prettyText(c, tr(c, "share_card.dialog.rendering")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
		case st.renderErr != "":
			prettyText(c, tr(c, "share_card.dialog.render_failed")).FontSize(t.Type.Caption).TextColor(t.Color.Danger.Fg)
		}
	})
}

func (s *viewState) renderShareCardControls(c *ui.Context, st *shareCardDialogState) {
	t, changed := tokens(c), false
	vStack(c, t.Density.Section, func() {
		if len(st.spec.AllowedTemplates) > 1 && renderShareCardTemplatePicker(c, st) {
			changed = true
		}
		prevRatio, prevTheme := st.opts.Ratio, st.opts.ThemeMode
		shareCardSegmented(c, tr(c, "share_card.field.ratio"), &st.opts.Ratio, []shareCardSegOpt[shareCardRatio]{
			{Label: tr(c, "share_card.ratio.landscape"), Value: shareRatioLandscape},
			{Label: tr(c, "share_card.ratio.portrait"), Value: shareRatioPortrait},
		})
		shareCardSegmented(c, tr(c, "common.appearance"), &st.opts.ThemeMode, []shareCardSegOpt[string]{
			{Label: tr(c, "share_card.theme.follow"), Value: core.ThemeSystem},
			{Label: tr(c, "common.theme.light"), Value: core.ThemeLight},
			{Label: tr(c, "common.theme.dark"), Value: core.ThemeDark},
		})
		if st.opts.Ratio != prevRatio || st.opts.ThemeMode != prevTheme {
			changed = true
		}
		if strings.TrimSpace(st.spec.Hardware) != "" {
			vStack(c, t.Density.Tight+2, func() {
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

func renderShareCardTemplatePicker(c *ui.Context, st *shareCardDialogState) bool {
	t, prevTpl := tokens(c), st.opts.Template
	vStack(c, t.Density.Tight+2, func() {
		balancedText(c, tr(c, "share_card.field.template")).FontSize(t.Type.Caption).FontWeight(600).TextColor(t.Color.FgSecondary)
		ui.RadioGroup(c.Key("share-card-template"), func() {
			for _, tpl := range st.spec.AllowedTemplates {
				active, label := st.opts.Template == tpl, tr(c, shareCardTemplateLabelKey(tpl))
				item := ui.RadioBase(c, &st.opts.Template, tpl).FillWidth().MinWidth(0).Height(t.Control.SM).Radius(t.Radius.Control).
					Padding(0, 10).AlignItems(ui.Center).Justify(ui.Start).Label(label)
				switch {
				case active:
					item.Background(t.Color.AccentSelection).Border(1, pick(c.Preferences().HighContrast, t.Color.Accent, t.Color.Accent.Alpha(0.45)))
				case item.Pressed():
					item.Background(t.Color.SurfacePressed).Border(1, t.Color.BorderStrong)
				case item.Hovered():
					item.Background(t.Color.SurfaceHover).Border(1, t.Color.BorderDefault)
				default:
					item.Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle)
				}
				var txt ui.Element
				item.Children(func() {
					txt = ui.Text(c, label).FontSize(t.Type.Caption).Grow(1).MinWidth(0).SingleLine().TextColor(pick(active, t.Color.Accent, t.Color.FgPrimary))
					if active {
						txt.FontWeight(650)
					}
				})
				tooltipOnParentIfTruncated(c, item, txt, label, t.Type.Caption, pick(active, 650, 400))
			}
		}).FillWidth().Gap(t.Density.Tight).Label(tr(c, "share_card.field.template"))
	})
	return st.opts.Template != prevTpl
}

type shareCardSegOpt[T comparable] struct {
	Label string
	Value T
}

func shareCardSegmented[T comparable](c *ui.Context, title string, selected *T, options []shareCardSegOpt[T]) {
	t, idx := tokens(c), 0
	for i, opt := range options {
		if opt.Value == *selected {
			idx = i
			break
		}
	}
	vStack(c, t.Density.Tight+2, func() {
		balancedText(c, title).FontSize(t.Type.Caption).FontWeight(600).TextColor(t.Color.FgSecondary)
		seg := ui.SegmentedBase(c, &idx, len(options))
		itemR := concentricRadius(t.Radius.Control, 2)
		seg.Track.FillWidth().AlignItems(ui.Center).Gap(2).Padding(2).Radius(t.Radius.Control).
			Background(t.Color.Sunken).Border(1, t.Color.BorderSubtle).Label(title).Children(func() {
			for i, opt := range options {
				active := i == idx
				item := seg.Segment(i).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Justify(ui.Center).Padding(5, 6).Radius(itemR).Label(opt.Label)
				applySegmentedItemBg(c, item, active, false)
				item.Children(func() {
					ui.Box(c).MinWidth(boldStableWidth(c, opt.Label, t.Type.Caption)).AlignItems(ui.Center).Children(func() {
						lbl := ui.Text(c, opt.Label).FontSize(t.Type.Caption).SingleLine().TextColor(pick(active, t.Color.FgPrimary, t.Color.FgSecondary))
						if active {
							lbl.FontWeight(600)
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
