package pages

import (
	"fmt"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/l10n"
	"math"
)

func heading(c *ui.Context, title string, level int) ui.Element {
	scale := tokens(c).Type
	size := scale.Section
	if level == 1 {
		size = scale.PageTitle
	} else if level == 2 {
		size = scale.CardTitle
	}
	return ui.Text(c, title).Bold().FontSize(size).Role(ui.RoleHeading).Level(level).Balance()
}

func section(c *ui.Context, title string, fn func()) {
	ui.Column(c).Gap(tokens(c).Density.CardGap).Children(func() { heading(c, title, 3); fn() })
}

func configuredValue(value string) string {
	if value == "" {
		return l10n.TR("common.not_configured")
	}
	return value
}

type buttonIconSide int

const (
	buttonIconNone buttonIconSide = iota
	buttonIconLeading
	buttonIconTrailing
)

func applyButtonOpticalPaddingWithMetrics(b ui.Element, m tactileButtonMetrics, side buttonIconSide) ui.Element {
	switch side {
	case buttonIconLeading:
		return b.Padding(0, m.PaddingX, 0, m.IconPaddingX)
	case buttonIconTrailing:
		return b.Padding(0, m.IconPaddingX, 0, m.PaddingX)
	default:
		return b.Padding(0, m.PaddingX)
	}
}

func applyButtonOpticalPadding(b ui.Element, _ designTokens, size controlSize, side buttonIconSide) ui.Element {
	base := tactileButtonBaseLabelSize
	switch size {
	case sizeSM:
		base = 12
	case sizeLG:
		base = 16
	}
	return applyButtonOpticalPaddingWithMetrics(b, tactileButtonMetricsForLabel(base), side)
}

func sizedIconLabelButton(c *ui.Context, variant components.ButtonVariant, size controlSize, side buttonIconSide, icon func() *ui.SVG, label string) ui.Element {
	m := tactileButtonMetricsFor(c, size)
	if variant == components.ButtonLink {
		vt := tactileButtonTokensFor(variant, c.Theme().Dark)
		b := styleButtonSize(c, ui.ButtonBase(c).Role(ui.RoleButton).Cursor(ui.CursorPointer), size).
			Padding(0, m.ArrowNudgeX+2*m.U, 0, 2*m.U).Label(label)
		labelColor, underlineColor, hovered, pressed := applyTactileButtonMaterial(c, b, vt, m)
		var lead func() *ui.SVG
		if side == buttonIconLeading {
			lead = icon
		}
		renderTactileTextButtonContent(c, b, m, label, lead, labelColor, underlineColor, hovered, pressed)
		return b
	}
	b := applyButtonVariantStyle(c, styleButtonSize(c, components.Button(c, "", variant), size), variant, size).Label(label)
	applyButtonOpticalPaddingWithMetrics(b, m, side)
	iconSlot := func() {
		ui.Box(c).Size(m.IconSize, m.IconSize).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			components.Icon(c, icon).Size(m.IconSize, m.IconSize).Role(ui.RoleNone)
		})
	}
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(m.IconGap).Children(func() {
			if side == buttonIconLeading {
				iconSlot()
			}
			ui.Text(c, label).FontSize(m.LabelSize).FontWeight(600).SingleLine()
			if side == buttonIconTrailing {
				iconSlot()
			}
		})
	})
	return b
}

func iconLabelButton(c *ui.Context, variant components.ButtonVariant, side buttonIconSide, icon func() *ui.SVG, label string) ui.Element {
	return sizedIconLabelButton(c, variant, sizeMD, side, icon, label)
}

func leadingIconButton(c *ui.Context, variant components.ButtonVariant, icon func() *ui.SVG, label string) ui.Element {
	return iconLabelButton(c, variant, buttonIconLeading, icon, label)
}

func trailingIconButton(c *ui.Context, variant components.ButtonVariant, label string, icon func() *ui.SVG) ui.Element {
	return iconLabelButton(c, variant, buttonIconTrailing, icon, label)
}

func button(c *ui.Context, label string) ui.Element {
	return sizedButton(c, components.ButtonSecondary, sizeMD, label)
}

func primaryButton(c *ui.Context, label string) ui.Element {
	return sizedButton(c, components.ButtonPrimary, sizeMD, label)
}

func dangerButtonSized(c *ui.Context, size controlSize, label string) ui.Element {
	theme := c.Theme()
	t := tokens(c)
	m := tactileButtonMetricsFor(c, size)
	danger := t.State.Danger
	b := styleButtonSize(c, components.Button(c, label, components.ButtonOutline), size)
	bp := paletteFor(theme.Dark).buttons
	restBg := theme.Surface.Mix(danger, .10)
	hovBg := theme.Surface.Mix(danger, .18)
	prsBg := theme.Surface.Mix(danger, .28)
	bdr := danger.Alpha(.7)
	fg := danger.Mix(theme.Text, .2)
	if bp.dangerBg.A > 0 && !c.Preferences().HighContrast {
		restBg, hovBg, prsBg, bdr, fg = bp.dangerBg, bp.dangerHover, bp.dangerPressed, bp.dangerBorder, bp.dangerFg
	}
	vt := tactileLightTintedTokens(restBg, hovBg, prsBg, bdr, bdr, bdr, fg, theme.Dark)
	applyTactileButtonMaterial(c, b, vt, m)
	return b
}

func dangerButton(c *ui.Context, label string) ui.Element {
	return dangerButtonSized(c, sizeMD, label)
}

func solidDangerButton(c *ui.Context, label string) ui.Element {
	t := tokens(c)
	dark := c.Theme().Dark
	m := tactileButtonMetricsFor(c, sizeMD)
	bp := paletteFor(dark).buttons
	b := styleButtonSize(c, components.Button(c, label, components.ButtonPrimary), sizeMD)
	bg := bp.dangerSolid
	if bg.A == 0 {
		bg = t.Color.Danger.Solid
	}
	hov := bp.dangerSolidHover
	if hov.A == 0 {
		hov = bg
	}
	prs := bp.dangerSolidPressed
	if prs.A == 0 {
		prs = bg
	}
	vt := tactileSolidVariantTokens(bg, hov, prs, ui.Hex("#ffffff"), dark)
	applyTactileButtonMaterial(c, b, vt, m)
	return b
}

func quietDangerButton(c *ui.Context, label string) ui.Element {
	theme := c.Theme()
	t := tokens(c)
	m := tactileButtonMetricsFor(c, sizeMD)
	danger := t.State.Danger
	bp := paletteFor(theme.Dark).buttons
	b := styleButtonSize(c, components.Button(c, label, components.ButtonOutline), sizeMD)
	fg := danger.Mix(theme.Text, .18)
	if bp.dangerFg.A > 0 && !c.Preferences().HighContrast {
		fg = bp.dangerFg
	}
	baseSec := tactileSecondaryTokens(theme.Dark)
	hovBg := theme.Surface.Mix(danger, .08)
	prsBg := theme.Surface.Mix(danger, .16)
	hovBorder := danger.Alpha(.42)
	prsBorder := danger.Alpha(.58)
	if bp.dangerBg.A > 0 && !c.Preferences().HighContrast {
		hovBg = bp.dangerBg
		hovBorder = bp.dangerBorder
	}
	if bp.dangerPressed.A > 0 && !c.Preferences().HighContrast {
		prsBg = bp.dangerPressed
		prsBorder = bp.dangerBorder
	}
	vt := tactileLightTintedTokens(baseSec.Rest.FaceTo, hovBg, prsBg, baseSec.Rest.Edge, hovBorder, prsBorder, fg, theme.Dark)
	vt.Rest.FaceFrom = baseSec.Rest.FaceFrom
	vt.Rest.FaceTo = baseSec.Rest.FaceTo
	if c.Preferences().HighContrast {
		vt.Rest.Edge, vt.Hover.Edge, vt.Pressed.Edge = danger, danger, danger
	}
	applyTactileButtonMaterial(c, b, vt, m)
	return b
}

func activitySpinner(c *ui.Context, label string) ui.Element {
	return dotLoader(c, dots.PatternOrbit, 16, tokens(c).Color.Active.Solid, label)
}

func compactLayout(c *ui.Context) bool {
	width, _ := c.Size()
	return width < 1050 || c.Preferences().TextScale > 1
}

func progressValue(done int64, total *int64) float64 {
	if total == nil || *total <= 0 || done < 0 || done > *total {
		return -1
	}
	return float64(done) / float64(*total)
}

func progressBar(c *ui.Context, value float64, label string) ui.Element {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		value = -1
	} else if value > 1 {
		value = -1
	}
	t := tokens(c)
	reduced := c.Preferences().ReduceMotion
	borderColor := t.Color.BorderSubtle
	trackColor := t.Color.Sunken
	fillColor := t.Color.Active.Solid
	if value >= 1 {
		fillColor = t.Color.Success.Solid
	}
	sheenColor := fillColor.Mix(ui.RGB(255, 255, 255), .24)
	e := ui.Box(c).Height(c.Theme().Space(2)).FillWidth().Role(ui.RoleProgress).Range(0, 1, value).Label(label)
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		rad := r.H / 2
		if r.H >= 5 {
			p.Fill(r, borderColor, rad)
			inner := ui.Rect{X: r.X + 1, Y: r.Y + 1, W: max(0, r.W-2), H: max(0, r.H-2)}
			p.Fill(inner, trackColor, inner.H/2)
		} else {
			p.Fill(r, borderColor, rad)
		}
		x, w := r.X, r.W*float32(value)
		if value < 0 {
			phase := 0.25
			if !reduced {
				p.AnimationFrame()
				phase = float64(p.Now().UnixMilli()%1400) / 1400
			}
			w = r.W * 0.32
			x = r.X + (r.W-w)*float32((1-math.Cos(phase*2*math.Pi))/2)
		} else if value > 0 && value < 1 {
			w = min(r.W, max(r.H, w))
		}
		if w > 0 {
			p.Clip(r, rad, func() {
				fillRect := ui.Rect{X: x, Y: r.Y, W: w, H: r.H}
				p.Fill(fillRect, fillColor, rad)
				if !reduced && value > 0 && value < 1 && w >= 24 {
					p.AnimationFrame()
					phase := float32(p.Now().UnixMilli()%1800) / 1800
					bandW := max(18, w*0.35)
					bandX := x - bandW + (w+bandW*2)*phase
					p.Clip(fillRect, rad, func() {
						p.Fill(ui.Rect{X: bandX, Y: r.Y, W: bandW, H: r.H}, sheenColor, rad)
					})
				}
			})
		}
	})
	return e
}

func errorAnnouncement(e *core.ApiError) string {
	return resolveErrorHeadlineText(e)
}

func (s *viewState) submissionFailed(e *core.ApiError) {
	s.submissionFailedOnPage(s.selected, e)
}

func (s *viewState) submissionFailedOnPage(originPage string, e *core.ApiError) {
	s.failure = e
	s.failurePage = originPage
	delete(s.announcedErrors, errorAnnouncement(e))
}

func (s *viewState) consumeFeedback(c *ui.Context) {
	s.flushToasts(c)
	s.announceChanges(c)
}

func (s *viewState) announceChanges(c *ui.Context) {
	cur := canonicalPageID(s.selected)
	page := cur
	if page == "benchmarks" && s.detailID != "" {
		page += "/" + s.detailID
	}
	if page != s.announcedPage {
		title := tr(c, "shell.page.run_detail")
		if s.detailID == "" || cur != "benchmarks" {
			if cur == "settings" {
				title = tr(c, "nav.settings")
			} else {
				for _, n := range navigation {
					if n.id == cur {
						title = tr(c, n.labelKey)
					}
				}
			}
		}
		c.Announce(title)
		s.announcedPage = page
	}
	errors := []string{}
	if s.failure == nil {
		errors = append(errors, s.refreshFailure)
	}
	add := func(e *core.ApiError) {
		if e != nil {
			errors = append(errors, errorAnnouncement(e))
		}
	}
	add(s.failure)
	if s.cliUpgradeErrorVisible() {
		add(s.cliUpgrade.Error)
	}
	switch cur {
	case "services":
		add(s.engineState.Error)
	case "overview", "models", "engines":
		if !s.suppressOutdatedCLIError(s.device.LastError) {
			add(s.device.LastError)
		}
		if _, err := parseDeviceSnapshot(s.device.Snapshot); err != nil {
			errors = append(errors, tr(c, "shell.announce.device_snapshot_unreadable"))
		}
		for _, d := range s.downloads {
			add(d.Error)
		}
	case "benchmarks":
		if s.detailID != "" {
			add(s.detailError)
			if s.detail != nil {
				add(s.detail.Task.Error)
			}
		} else {
			add(s.historyError)
			for _, task := range s.tasks {
				add(task.Error)
			}
		}
	case "reports":
		add(s.historyError)
		add(s.reportsError)
	}
	if s.progress != nil && (cur == "benchmarks" && s.detailID == "") {
		for _, bundle := range s.progress.Bundles {
			if bundle.BlockedReason != nil && bundle.Phase != "run_incomplete" {
				errors = append(errors, trf(c, "shell.announce.bundle_blocked", "bundle", bundle.Bundle, "reason", human(*bundle.BlockedReason)))
			}
		}
	}
	current := map[string]bool{}
	for _, message := range errors {
		if message == "" || current[message] {
			continue
		}
		current[message] = true
		if !s.announcedErrors[message] {
			c.Announce(message)
		}
	}
	s.announcedErrors = current
}

func runColor(c *ui.Context, task core.RunTask) ui.Color {
	if task.Queued && task.State == "starting" {
		return stateColor(c, stateNeutral)
	}
	if task.Exit != nil {
		switch task.Exit.ExitCode {
		case 0:
			return stateColor(c, stateSuccess)
		case 2, 3:
			return stateColor(c, stateWarning)
		case 4:
			return stateColor(c, stateDanger)
		case 130:
			return stateColor(c, stateNeutral)
		}
	}
	switch task.State {
	case "starting", "running", "cancelling":
		return stateColor(c, stateActive)
	case "failed":
		return stateColor(c, stateDanger)
	}
	return stateColor(c, stateNeutral)
}

func progressTotal(total *int64) string {
	if total == nil || *total <= 0 {
		return "—"
	}
	return fmt.Sprint(*total)
}
