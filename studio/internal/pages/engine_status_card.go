package pages

import (
	"cmp"
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

type engineInfoRow struct {
	label, value string
	tabular      bool
}

func engineStateKind(state string) stateKind {
	switch state {
	case "running":
		return stateSuccess
	case "starting", "stopping":
		return stateActive
	case "failed":
		return stateDanger
	case "orphaned":
		return stateWarning
	default:
		return stateNeutral
	}
}

func validLoopbackURL(raw string) (string, bool) {
	if raw == "" || !isLoopbackURL(raw) {
		return "", false
	}
	return raw, true
}

func webUIInfoForURL(state core.EngineState, u string, ok bool) (url string, canOpen bool, disabledReason string) {
	if !ok {
		return "", false, ""
	}
	if state.WebUIDisabled {
		return u, false, l10n.TR("engine.webui.disabled")
	}
	if state.Family == "mlx-lm" {
		return u, false, l10n.TR("engine.webui.api_only")
	}
	return u, state.State == "running", ""
}

func engineWebUIInfo(state core.EngineState) (string, bool, string) {
	u, ok := validLoopbackURL(state.Endpoint)
	return webUIInfoForURL(state, u, ok)
}

var engineFamilyTitles = map[string]string{
	"llama-cpp": "llama.cpp", "polystrata": "PolyStrata", "strata": "Strata",
	"mlx-lm": "mlx-lm", "vllm": "vLLM", "ninfer": "NInfer", "lmstudio": "LM Studio",
}

func engineFamilyTitle(family, adapter string) string {
	if title, ok := engineFamilyTitles[family]; ok {
		return title
	}
	if adapter == "prism_llama_server_v1" || adapter == "llama_cpp_b11146_v1" {
		return "llama.cpp"
	}
	return adapter
}

func formatContextTokens(n int64) string {
	if n <= 0 {
		return ""
	}
	if n >= 1024 && n%1024 == 0 {
		return fmt.Sprintf("%dK", n/1024)
	}
	return groupedInt(n)
}

func (s *viewState) selectedEngineFamily() string {
	if e := s.selectedEngineAsset(); e != nil {
		return e.Family
	}
	return ""
}

func (s *viewState) engineCardSummary() []engineInfoRow {
	state := s.engineState
	family, adapter, execName := state.Family, state.Adapter, displayName(state.Executable)
	modelRaw, contextSize, candidateRaw := state.Model, state.ContextSize, state.Candidate

	if !engineLocked(state.State) && state.State != "orphaned" {
		pendingCandidate := s.managedEngineCandidate()
		candidateRaw = cmp.Or(candidateRaw, pendingCandidate)
		useStartup := s.startup.Family != "" || s.startup.Adapter != "" || s.startup.Path != "" || s.startup.ModelPath != "" || s.startup.ContextSize > 0
		if useStartup && (s.candidate == "" || pendingCandidate == "" || s.candidate == pendingCandidate) {
			family, adapter = cmp.Or(family, s.startup.Family), cmp.Or(adapter, s.startup.Adapter)
			if execName == "" && s.startup.Path != "" {
				execName = displayName(s.startup.Path)
			}
			modelRaw = cmp.Or(modelRaw, s.startup.ModelPath)
			if contextSize <= 0 {
				contextSize = s.startup.ContextSize
			}
		}
		if family == "" && s.engine != "" {
			family = s.selectedEngineFamily()
		}
		modelRaw = cmp.Or(modelRaw, s.model)
	}

	var rows []engineInfoRow
	familyTitle := engineFamilyTitle(family, adapter)
	var engineParts []string
	if familyTitle != "" {
		engineParts = append(engineParts, familyTitle)
	}
	if execName != "" && execName != familyTitle {
		engineParts = append(engineParts, execName)
	}
	if len(engineParts) == 0 && !engineLocked(state.State) && state.State != "orphaned" && s.engine != "" {
		engineParts = append(engineParts, s.engine)
	}
	if len(engineParts) > 0 {
		rows = append(rows, engineInfoRow{label: l10n.TR("common.engine"), value: strings.Join(engineParts, " · ")})
	}
	if modelName := displayName(modelRaw); modelName != "" {
		rows = append(rows, engineInfoRow{label: l10n.TR("common.model"), value: modelName})
	}
	ctxStr := formatContextTokens(contextSize)
	switch {
	case ctxStr != "" && state.Pid > 0:
		rows = append(rows, engineInfoRow{label: l10n.TR("common.params"), value: l10n.TRf("engine.info.context_pid", "context", ctxStr, "pid", fmt.Sprintf("%d", state.Pid)), tabular: true})
	case ctxStr != "":
		rows = append(rows, engineInfoRow{label: l10n.TR("common.context"), value: ctxStr, tabular: true})
	case state.Pid > 0:
		rows = append(rows, engineInfoRow{label: l10n.TR("engine.info.process"), value: fmt.Sprintf("PID %d", state.Pid), tabular: true})
	}
	if state.Origin == core.EngineOriginStandalone {
		rows = append(rows, engineInfoRow{label: l10n.TR("common.source"), value: engineOriginLabel(state.Origin)})
	} else if candidateRaw != "" {
		rows = append(rows, engineInfoRow{label: l10n.TR("engine.info.config"), value: displayName(candidateRaw)})
	}
	return rows
}

func (s *viewState) engineStatusPanel(c *ui.Context, runActive bool, close func()) {
	t, state := tokens(c), s.engineState
	label := cmp.Or(state.State, "stopped")
	kind, rows, statusText := engineStateKind(label), s.engineCardSummary(), stateLabel(label)
	headerOpts := engineHeaderOptions{statusText: statusText, kind: kind}
	setAction := func(actionLabel, action string, busy, disabled bool, tooltip string, onClick func()) {
		headerOpts.action = &engineHeaderActionOptions{
			statusText: statusText, actionLabel: actionLabel, kind: kind,
			action: action, busy: busy, disabled: disabled, tooltip: tooltip,
		}
		headerOpts.onClick = onClick
	}
	switch state.State {
	case "starting", "running", "stopping":
		stopDisabled := !s.stopEnabled(true, runActive)
		stopTip := tr(c, pick(!stopDisabled, "engine.tooltip.click_stop", pick(runActive, "engine.tooltip.stop_busy_run", "engine.tooltip.stopping")))
		setAction(tr(c, "shell.header.stop_engine.label"), "stop", state.State == "stopping", stopDisabled, stopTip, func() {
			s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopEngine, id: "header"})
			close()
		})
	case "orphaned":
	default:
		if state.Origin == core.EngineOriginStandalone {
			isRetry := state.State == "failed"
			headerPreparing := false
			if target, ok := s.headerStandaloneModel(); ok {
				headerPreparing = s.standalone.isPreparing(target.Name)
			}
			blockReason := s.standaloneStartBlockReason()
			setAction(tr(c, pick(isRetry, "common.retry", "engine.action.start")), "start", headerPreparing,
				blockReason != "" || s.serveProbing || s.busy || headerPreparing,
				cmp.Or(blockReason, tr(c, "engine.tooltip.click_start")), func() {
					s.openStandaloneFromHeader(isRetry)
					close()
				})
		} else {
			startDisabled := !s.canStartManagedEngine()
			startTip := tr(c, pick(s.managedEngineCandidate() == "", "engine.tooltip.need_candidate", pick(startDisabled, "engine.tooltip.cannot_start", "engine.tooltip.click_start")))
			setAction(tr(c, "engine.action.start"), "start", s.actionBusy("start-engine"), startDisabled, startTip, s.startManagedEngine)
		}
	}

	isActive := state.State == "starting" || state.State == "running" || state.State == "stopping"
	isIdle := !isActive && state.State != "orphaned"
	ui.Column(c.Key("engine-status-panel")).FillWidth().Gap(t.Density.Stack).Transition(sizeHeightTransition(c)).Children(func() {
		engineCardHeader(c, headerOpts)
		collapseReveal(c, "engine-status-kv", len(rows) > 0, t.Density.Tight, func() {
			applyMaterial(c, ui.Column(c.Key("engine-status-kv-box")).FillWidth().Gap(t.Density.Row).Padding(t.Density.Stack).Transition(sizeHeightTransition(c)), materialSunken).Children(func() {
				for _, row := range rows {
					engineInfoKVRow(c, row.label, row.value, row.tabular)
				}
			})
		})
		collapseReveal(c, "engine-status-endpoint", state.Endpoint != "", t.Density.Tight, func() { s.engineEndpointBar(c, state) })
		collapseReveal(c, "engine-status-progress", state.State == "starting" || state.State == "stopping", t.Density.Tight, func() {
			progressBar(c, -1, tr(c, "engine.status.transitioning"))
		})
		collapseReveal(c, "engine-status-active-log", isActive && state.Origin == core.EngineOriginStandalone && state.LogPath != "", t.Density.Tight, func() {
			outlineIconButton(c, remixicon.FileText, tr(c, "common.action.open_log")).OnClick(func() { s.openEngineCardLog(state.LogPath) })
		})
		collapseReveal(c, "engine-status-run-active", isActive && runActive, t.Density.Tight, func() {
			secondaryCaption(c, tr(c, "engine.notice.stop_after_run")).SingleLine()
		})
		collapseReveal(c, "engine-status-orphaned", state.State == "orphaned", t.Density.Stack, func() {
			compactNotice(c, stateWarning, tr(c, "engine.notice.orphan_unconfirmed"))
			button(c, tr(c, "notif.action.resolve")).FillWidth().OnClick(func() {
				s.navigateTo("services", "")
				close()
			})
		})
		collapseReveal(c, "engine-status-error", isIdle && state.Error != nil, t.Density.Tight, func() { errorView(c, state.Error) })
		collapseReveal(c, "engine-status-failed-log", isIdle && state.State == "failed" && state.LogPath != "", t.Density.Tight, func() {
			outlineIconButton(c, remixicon.FileText, tr(c, "common.action.open_log")).OnClick(func() { s.openEngineCardLog(state.LogPath) })
		})
		collapseReveal(c, "engine-status-need-candidate", isIdle && s.managedEngineCandidate() == "" && state.Origin != core.EngineOriginStandalone, t.Density.Row, func() {
			secondaryCaption(c, tr(c, "engine.notice.need_candidate"))
			button(c, tr(c, "services.empty.go_benchmarks")).FillWidth().OnClick(func() {
				s.openBenchmarksFlow()
				close()
			})
		})
	})
}

type engineHeaderOptions struct {
	statusText string
	kind       stateKind
	action     *engineHeaderActionOptions
	onClick    func()
}

type engineHeaderActionOptions struct {
	statusText, actionLabel, action, tooltip string
	kind                                     stateKind
	busy, disabled                           bool
}

func engineCardHeader(c *ui.Context, opts engineHeaderOptions) {
	t, scale := tokens(c), stateScale(c, opts.kind)
	hCenter(c, t.Density.Row, func() {
		ui.Box(c).Size(30, 30).Radius(t.Radius.Control).AlignItems(ui.Center).Justify(ui.Center).Background(scale.SubtleBg).
			Border(1, pick(c.Preferences().HighContrast, scale.Border, scale.Solid.Alpha(.16))).Children(func() {
			components.Icon(c, remixicon.Server).Size(15, 15).TextColor(scale.Fg)
		})
		heading(c, tr(c, "engine.card.title"), 3).Grow(1).MinWidth(0)
		if opts.action != nil {
			if engineHeaderActionButton(c, *opts.action).Clicked() && opts.onClick != nil {
				opts.onClick()
			}
		} else {
			engineStatusBadge(c, opts.statusText, opts.kind)
		}
	}).FillWidth()
}

func engineStatusBadge(c *ui.Context, text string, kind stateKind) {
	t, scale := tokens(c), stateScale(c, kind)
	ui.Row(c).MinWidth(86).MinHeight(t.Control.SM).AlignItems(ui.Center).Justify(ui.Center).Gap(t.Density.Tight+2).
		Padding(0, 9).Radius(t.Radius.Full).Background(scale.SubtleBg).Label(text).
		Border(1, pick(c.Preferences().HighContrast, scale.Border, scale.Solid.Alpha(.18))).Children(func() {
		ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Background(scale.Solid)
		ui.Text(c, text).FontSize(t.Type.Caption).TextColor(scale.Fg).SingleLine()
	})
}

func engineInfoKVRow(c *ui.Context, key, value string, tabular bool) {
	t := tokens(c)
	hCenter(c, t.Density.Row, func() {
		ui.Box(c).Width(40).Shrink(0).Children(func() { secondaryCaption(c, key).SingleLine() })
		val := ui.Text(c, value).FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
		if tabular {
			val.FontFeatures("tnum")
		}
	}).FillWidth()
}

func (s *viewState) engineEndpointBar(c *ui.Context, state core.EngineState) {
	if state.Endpoint == "" {
		return
	}
	t, theme := tokens(c), c.Theme()
	uiURL, canOpen, disabledReason := engineWebUIInfo(state)
	validURL, hasLoopback := validLoopbackURL(state.Endpoint)
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Padding(theme.Space(1), theme.Space(1.5)).
		Radius(t.Radius.Inset).Background(t.Color.Surface).Border(1, t.Color.BorderDefault).Children(func() {
		if canOpen {
			linkBtn := ui.ButtonBase(c).Grow(1).MinWidth(0).Padding(theme.Space(1.25), theme.Space(1.5)).
				Radius(concentricRadius(t.Radius.Inset, theme.Space(1))).Cursor(ui.CursorPointer).Label(tr(c, "common.action.open_web_ui"))
			applyHoverPressBg(linkBtn, ui.Color{}, t.Color.Info.SubtleBg, t.Color.SurfacePressed, false).Children(func() {
				hCenter(c, t.Density.Tight+2, func() {
					components.Icon(c, remixicon.Globe).Size(14, 14).TextColor(t.Color.Info.Fg)
					ui.Text(c, uiURL).FontSize(t.Type.Caption).FontFeatures("tnum").TextColor(t.Color.Info.Fg).Grow(1).MinWidth(0).SingleLine()
					ui.Row(c).AlignItems(ui.Center).Gap(3).Padding(2, 7).Radius(t.Radius.XS).Background(t.Color.Info.SubtleBg).Shrink(0).Children(func() {
						ui.Text(c, tr(c, "common.action.open_web_ui")).FontSize(t.Type.ShellLabel).Bold().TextColor(t.Color.Info.Fg).SingleLine()
						components.Icon(c, remixicon.ArrowUpRight).Size(12, 12).TextColor(t.Color.Info.Fg)
					})
				}).FillWidth()
			})
			studioTooltip(c, linkBtn, tr(c, "engine.tooltip.open_webui"))
			if linkBtn.Clicked() {
				s.openEngineWebUI(c, uiURL)
			}
		} else {
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(t.Density.Tight+2).Padding(theme.Space(1.25), theme.Space(1.5)).Children(func() {
				components.Icon(c, remixicon.Globe).Size(14, 14).TextColor(t.Color.FgTertiary)
				captionNum(c, loopbackEndpoint(state.Endpoint)).Grow(1).MinWidth(0).SingleLine()
				if disabledReason != "" {
					ui.Text(c, disabledReason).FontSize(t.Type.ShellLabel).TextColor(t.Color.FgTertiary).SingleLine().Shrink(0)
				}
			})
		}
		if hasLoopback {
			ui.Box(c).Width(1).Height(16).Background(t.Color.BorderSubtle)
			iconButton(c, remixicon.Copy, tr(c, "engine.action.copy_endpoint"), components.IconButtonCompact).OnClick(func() { s.copyEngineEndpoint(c, validURL) })
		}
	})
}

func enginePillSolidFill(dark, pressed bool, kind stateKind) ui.Color {
	bp := paletteFor(dark).buttons
	choose := func(tok, tokP ui.Color, l, lp, d, dp string) ui.Color {
		if c := pick(pressed, tokP, tok); c.A > 0 {
			return c
		}
		return ui.Hex(pick(dark, pick(pressed, dp, d), pick(pressed, lp, l)))
	}
	switch kind {
	case stateDanger:
		return choose(bp.dangerSolid, bp.dangerSolidPressed, "#be2436", "#9f1c2c", "#c93647", "#b02c3b")
	case stateActive:
		return choose(ui.Color{}, ui.Color{}, "#255b98", "#255b98", "#2e6db0", "#2e6db0")
	default:
		return choose(bp.engineRunning, bp.engineRunningPressed, "#16794b", "#0f5434", "#208a58", "#197449")
	}
}

func engineHeaderActionButton(c *ui.Context, opts engineHeaderActionOptions) ui.Element {
	return withDisabledTooltip(c, opts.tooltip, func() ui.Element {
		t, theme, scale := tokens(c), c.Theme(), stateScale(c, opts.kind)
		actionText := tr(c, pick(opts.action == "stop", "common.stop", pick(opts.kind == stateDanger, "common.retry", "common.start")))
		wStatus, _ := c.MeasureText(0, ui.Span{Text: opts.statusText, Size: t.Type.Caption, Weight: 700})
		wAction, _ := c.MeasureText(0, ui.Span{Text: actionText, Size: t.Type.Caption, Weight: 700})
		pillMinW := max(float32(86), float32(math.Ceil(float64(max(wStatus, wAction)+12+theme.Space(1.5)+theme.Space(5.25)+4))))
		b := ui.ButtonBase(c).MinWidth(pillMinW).MinHeight(t.Control.SM).Padding(0, theme.Space(3), 0, theme.Space(2.25)).Radius(t.Radius.Full).Label(opts.actionLabel).Disabled(opts.disabled)

		showSpinner := opts.busy
		if opts.action == "start" {
			showSpinner = delayedVisible(c, b, "engine-start-spinner", opts.busy)
		}
		hovered := !b.IsDisabled() && (b.Hovered() || b.Pressed() || b.FocusVisible())
		labelText := pick(hovered, actionText, opts.statusText)

		var bg, border, fg, iconFg ui.Color
		borderWidth := float32(1)
		switch {
		case c.Preferences().HighContrast:
			borderWidth = 1.5
			if b.IsDisabled() {
				bg, border, fg = t.Color.Sunken, t.Color.BorderSubtle, t.Color.FgDisabled
			} else {
				bg, border, fg = t.Color.Surface, scale.Border, t.Color.FgPrimary
				if b.Pressed() {
					bg = t.Color.SurfacePressed
				} else if b.Hovered() {
					bg = t.Color.SurfaceHover
				}
				if hovered {
					border = pick(opts.action == "stop", t.Color.Danger.Solid, t.Color.Success.Solid)
				}
			}
			iconFg = fg
		case opts.action == "stop":
			if b.IsDisabled() {
				bg, border, fg, iconFg = scale.SubtleBg, scale.Solid.Alpha(.16), scale.Fg.Alpha(.58), scale.Solid.Alpha(.55)
			} else {
				fg, iconFg = ui.Hex("#ffffff"), ui.Hex("#ffffff")
				bg = enginePillSolidFill(c.Theme().Dark, b.Pressed(), pick(hovered, stateDanger, opts.kind))
				border = bg
				b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .14))
			}
		default:
			switch {
			case b.IsDisabled():
				bg, border, fg, iconFg = t.Color.Sunken, t.Color.BorderSubtle, t.Color.FgDisabled, t.Color.FgDisabled
			case hovered:
				fg, iconFg = ui.Hex("#ffffff"), ui.Hex("#ffffff")
				bg = enginePillSolidFill(c.Theme().Dark, b.Pressed(), stateSuccess)
				border = bg
				b.Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .14))
			case opts.kind == stateDanger:
				bg, border, fg, iconFg = scale.SubtleBg, scale.Solid.Alpha(.34), scale.Fg, scale.Fg
				b.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .06))
			default:
				bg, border, fg, iconFg = t.Color.Surface, t.Color.BorderStrong, t.Color.FgPrimary, t.Color.Success.Fg
				b.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .07))
			}
		}
		b.Background(bg).Border(borderWidth, border).TextColor(fg).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space(1.5)).Children(func() {
				ui.Box(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					switch {
					case showSpinner:
						dotLoader(c, dots.PatternSpinner, 12, iconFg, trf(c, "engine.action.in_progress", "action", opts.actionLabel))
					case opts.action == "stop" && b.IsDisabled():
						ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Background(iconFg)
					case opts.action == "stop":
						ui.Box(c).Size(8, 8).Radius(2).Background(iconFg)
					default:
						components.Icon(c, remixicon.Play).Size(11, 11).TextColor(iconFg)
					}
				})
				ui.Text(c, labelText).Bold().FontSize(t.Type.Caption).TextColor(fg).SingleLine()
			})
		})
		return b
	})
}
