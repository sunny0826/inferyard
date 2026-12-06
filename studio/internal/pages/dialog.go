package pages

import (
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/icons/remixicon"
)

type drawerOptions struct {
	Label          string
	Title          string
	Width          float32
	GuardClose     bool
	SuspendDismiss bool
	OnCloseAttempt func()
}

func drawer(c *ui.Context, open *bool, options drawerOptions, build func(panel ui.Element)) ui.Element {
	var panel ui.Element
	if !*open {
		ui.Overlay(c, func() {})
		return panel
	}
	t := tokens(c)
	w, _ := c.Size()
	panelWidth := options.Width
	if panelWidth <= 0 {
		panelWidth = c.Theme().Space(130)
	}
	if w > 0 {
		panelWidth = min(panelWidth, max(320, w-48))
	}
	label := options.Label
	if label == "" {
		label = options.Title
	}
	requestClose := func() {
		if options.GuardClose && options.OnCloseAttempt != nil {
			options.OnCloseAttempt()
			return
		}
		*open = false
	}

	requestRecede()
	ui.Overlay(c, func() {
		ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(t.Color.Backdrop).
			Transition(scrimTransition(motionSheet))
		back := ui.Row(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.End).Modal()
		clicked := back.Clicked()
		escape := back.OverlayShortcut(0, ui.KeyEscape)
		if !options.SuspendDismiss && (clicked || escape) {
			requestClose()
		}
		back.Children(func() {
			panel = applyShadow(
				ui.Column(c).Lang(uiLang(c)).Role(ui.RoleDialog).Label(label).
					Width(panelWidth).MaxWidthPercent(92).FillHeight().Shrink(0).
					Padding(t.Card.Padding).Gap(t.Density.CardGap).
					Background(t.Color.Elevated).Border(1, t.Color.BorderDefault).
					TextColor(t.Color.FgPrimary),
				t.Elevation.LG,
			)
			sheetEntrance(c, panel, panelWidth)
			panel.Clicked()
			panel.Children(func() {
				body := ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(t.Density.CardGap)
				contentEntrance(c, body, motionSheet, 8, 0)
				body.Children(func() {
					if options.Title != "" {
						ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
							heading(c, options.Title, 2).Grow(1).MinWidth(0)
							closeBtn := components.Button(c, "", components.ButtonGhost).
								Size(28, 28).Shrink(0).Padding(0).Radius(t.Radius.Control).
								Label(trf(c, "common.drawer.close_title", "title", options.Title))
							closeBtn.Children(func() {
								components.Icon(c, remixicon.X).Size(16, 16).TextColor(t.Color.FgSecondary).Role(ui.RoleNone)
							})
							studioTooltip(c, closeBtn, tr(c, "common.close"))
							if closeBtn.Clicked() {
								requestClose()
							}
						})
					}
					if build != nil {
						build(panel)
					}
				})
			})
		})
	})
	return panel
}

func drawerScrollScaffold(c *ui.Context, scrollKey string, body func(), footer func()) {
	t := tokens(c)
	ui.Scroll(c.Key(scrollKey)).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(body)
	})
	if footer != nil {
		cardDivider(c)
		studioTooltipGroup(c, ui.Row(c).FillWidth().Shrink(0).Wrap().AlignItems(ui.Center).Justify(ui.End).Gap(t.Density.Row), footer)
	}
}

var studioDialogDepth int

func studioDialog(c *ui.Context, open *bool, options components.DialogOptions, build func(panel ui.Element)) ui.Element {
	var panel ui.Element
	if !*open {
		ui.Overlay(c, func() {})
		return panel
	}
	t := tokens(c)
	theme := c.Theme()
	w, h := c.Size()
	inset := options.Inset
	if inset <= 0 {
		inset = 20
	}
	drag := options.WindowDragHeight
	if drag <= 0 {
		drag = sidebar.HeaderHeight(c)
	}
	if options.DisableWindowDrag {
		drag = 0
	}
	drag = min(max(0, drag), max(0, h))
	inset = max(inset, drag)
	nested := studioDialogDepth > 0
	requestRecede()

	k := motionPanel
	tk := k.tokens()
	scrimTr := ui.ElementTransition{
		Duration: k.dur(2 * tk.Fade), ExitDuration: k.dur(tk.Exit), ExitEase: motionEaseIn, Colors: true,
		Enter: &ui.Motion{Opacity: 0}, Exit: &ui.Motion{Opacity: 0},
	}
	panelTr := exitTransition(k, ui.Motion{Opacity: 0, Scale: 0.97, Y: 4})
	if nested {
		scrimTr.Exit, panelTr.Exit = nil, nil
	}
	ui.Overlay(c, func() {
		ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(ui.RGBA(0, 0, 0, .18)).Transition(scrimTr)
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			AlignItems(ui.Center).Padding(inset).Modal()
		clicked := back.Clicked()
		escape := back.OverlayShortcut(0, ui.KeyEscape)
		if clicked && !options.DisableBackdropClose || escape && !options.DisableEscapeClose {
			*open = false
		}
		back.Children(func() {
			ui.Box(c).Grow(1).MinHeight(0)
			panel = applyShadow(
				ui.Column(c).Lang(uiLang(c)).Role(ui.RoleDialog).Label(options.Label).
					Width(theme.Space(110)).MaxWidth(max(0, w-2*inset)).MaxHeight(max(0, h-2*inset)).Shrink(0).
					Padding(t.Density.Section).Gap(t.Density.Stack).Radius(t.Radius.Modal).
					Background(t.Color.Elevated).Border(1, t.Color.BorderDefault).
					TextColor(t.Color.FgPrimary),
				t.Elevation.LG,
			)
			panel.Clicked()
			panel.Children(func() {
				if build != nil {
					studioDialogDepth++
					defer func() { studioDialogDepth-- }()
					build(panel)
				}
			})
			s := float32(tk.StartScale)
			panel.Transition(panelTr)
			entrance{kind: k, y: float32(tk.Offset), sx: s, sy: s,
				move: panelSpring(), fade: k.curve(tk.Fade, ui.EaseOut)}.play(c, panel)
			ui.Box(c).Grow(2).MinHeight(0)
			if drag > 0 {
				ui.Box(c).Absolute().Left(0).Top(0).Right(0).Height(drag).DragWindow()
			}
		})
	})
	return panel
}

func confirmAlertDialog(c *ui.Context, open *bool, label, title, msg, confirmLabel, cancelLabel string, destructive bool) components.DialogResult {
	if cancelLabel == "" {
		cancelLabel = tr(c, "common.cancel")
	}
	return studioAlertDialogStyled(c, open, components.AlertDialogOptions{
		DialogOptions: components.DialogOptions{Label: label},
		Title:         title,
		Message:       msg,
		ConfirmLabel:  confirmLabel,
		CancelLabel:   cancelLabel,
	}, destructive)
}

func studioAlertDialogStyled(c *ui.Context, open *bool, options components.AlertDialogOptions, destructive bool) components.DialogResult {
	result := components.DialogNone
	wasOpen := *open
	opts := options.DialogOptions
	if opts.Label == "" {
		opts.Label = options.Title
	}
	t := tokens(c)
	studioDialog(c, open, opts, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog)
		if options.Title != "" {
			components.Text(c, options.Title).Bold().Balance()
		}
		if options.Message != "" {
			prettyText(c, options.Message).TextColor(t.Color.FgSecondary)
		}
		ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(t.Density.Row).Children(func() {
			if !options.HideCancel && button(c, options.CancelLabel).Clicked() {
				result = components.DialogCancelled
				*open = false
			}
			confirmBtn := primaryButton
			if destructive {
				confirmBtn = solidDangerButton
			}
			if confirmBtn(c, options.ConfirmLabel).Clicked() {
				result = components.DialogConfirmed
				*open = false
			}
		})
	})
	if wasOpen && !*open && result == components.DialogNone {
		result = components.DialogCancelled
	}
	return result
}

func alertDialogScaffold(c *ui.Context, key string, open *bool, title string, widthSpaces float32, body, actions func()) {
	if !*open {
		studioDialog(c, open, components.DialogOptions{Label: title}, nil)
		return
	}
	t := tokens(c)
	studioDialog(c.Key(key), open, components.DialogOptions{Label: title}, func(panel ui.Element) {
		panel.Role(ui.RoleAlertDialog).Width(c.Theme().Space(widthSpaces)).MaxWidthPercent(92).Children(func() {
			vStack(c, t.Density.CardGap, func() {
				heading(c, title, 2)
				if body != nil {
					body()
				}
				cardDivider(c)
				dialogActionsRow(c, actions)
			})
		})
	})
}
