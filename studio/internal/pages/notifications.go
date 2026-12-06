package pages

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

const (
	maxVisibleScreenNotifications       = 3
	defaultNotificationScreenDuration   = 6 * time.Second
	attentionNotificationScreenDuration = 8 * time.Second
	pausedNotificationMinRemaining      = 500 * time.Millisecond
)

type notificationAction struct {
	Label   string
	OnClick func()
}

type studioNotification struct {
	ID               string
	Key              string
	Title            string
	Body             string
	Kind             stateKind
	CreatedAt        time.Time
	AutoDismissAfter time.Duration
	NeedsDecision    bool
	VisibleOnScreen  bool
	Handled          bool
	Read             bool
	Announced        bool
	Secondary        *notificationAction
	Primary          *notificationAction
	screenElapsed    time.Duration
	screenLastTick   time.Time
}

func (n *studioNotification) screenDuration() time.Duration {
	if n.AutoDismissAfter > 0 {
		return n.AutoDismissAfter
	}
	if n.NeedsDecision || n.Kind == stateDanger || n.Kind == stateWarning {
		return attentionNotificationScreenDuration
	}
	return defaultNotificationScreenDuration
}

type notificationCenter struct {
	items             []*studioNotification
	nextID            uint64
	tappedExpanded    bool
	hoverExpanded     bool
	hoverSuppressed   bool
	engagedInExpanded bool
	wasStackHovered   bool
	wasStackFocused   bool
	hoverEnteredAt    time.Time
	focusEnteredAt    time.Time
	graceStartedAt    time.Time
	screenPaused      bool
	bellOpen          bool
	lastWindowTitle   string
}

func (nc *notificationCenter) collapseStack() {
	nc.tappedExpanded = false
	nc.hoverExpanded = false
	nc.engagedInExpanded = false
	nc.graceStartedAt = time.Time{}
}

func (nc *notificationCenter) resetStackExpansion() {
	nc.collapseStack()
	nc.hoverSuppressed = false
	nc.wasStackHovered = false
	nc.wasStackFocused = false
	nc.hoverEnteredAt = time.Time{}
	nc.focusEnteredAt = time.Time{}
}

func (s *viewState) notifications() *notificationCenter {
	if s.notifs == nil {
		s.notifs = &notificationCenter{}
	}
	return s.notifs
}

func (s *viewState) pushNotification(n studioNotification) {
	nc := s.notifications()
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	if n.Key != "" {
		for _, existing := range nc.items {
			if existing.Key == n.Key && !existing.Handled {
				existing.Title = n.Title
				existing.Body = n.Body
				existing.Kind = n.Kind
				existing.CreatedAt = n.CreatedAt
				existing.AutoDismissAfter = n.AutoDismissAfter
				existing.NeedsDecision = n.NeedsDecision
				existing.Primary = n.Primary
				existing.Secondary = n.Secondary
				existing.VisibleOnScreen = true
				existing.Read = false
				existing.Announced = false
				existing.screenElapsed = 0
				existing.screenLastTick = time.Time{}
				s.syncWindowTitle()
				return
			}
		}
	}
	nc.nextID++
	if n.ID == "" {
		n.ID = fmt.Sprintf("notif-%d", nc.nextID)
	}
	n.VisibleOnScreen = true
	n.screenElapsed = 0
	n.screenLastTick = time.Time{}
	nc.items = append([]*studioNotification{&n}, nc.items...)
	if len(nc.items) > 40 {
		nc.items = nc.items[:40]
	}
	s.syncWindowTitle()
}

func markNotificationDone(item *studioNotification) {
	item.VisibleOnScreen = false
	item.screenLastTick = time.Time{}
	item.Read = true
	item.Handled = true
}

func (s *viewState) dismissNotification(id string) {
	nc := s.notifications()
	for _, item := range nc.items {
		if item.ID == id {
			markNotificationDone(item)
			break
		}
	}
	s.syncWindowTitle()
}

func (s *viewState) clearNotifications(screenOnly bool) {
	nc := s.notifications()
	for _, item := range nc.items {
		if !screenOnly || item.VisibleOnScreen {
			markNotificationDone(item)
		}
	}
	nc.resetStackExpansion()
	nc.screenPaused = false
	s.syncWindowTitle()
}

func (s *viewState) markAllNotificationsRead() { s.clearNotifications(false) }

func (nc *notificationCenter) advanceScreenTimers(now time.Time, maxVisible int, paused bool) time.Duration {
	if maxVisible <= 0 {
		maxVisible = maxVisibleScreenNotifications
	}
	screen := nc.screenItems()
	if len(screen) == 0 {
		nc.resetStackExpansion()
		nc.screenPaused = false
		return 0
	}
	visible := screen
	var hidden []*studioNotification
	if len(visible) > maxVisible {
		hidden = visible[maxVisible:]
		visible = visible[:maxVisible]
	}
	for _, item := range hidden {
		if !nc.screenPaused && !item.screenLastTick.IsZero() {
			if delta := now.Sub(item.screenLastTick); delta > 0 {
				item.screenElapsed += delta
			}
		}
		item.screenLastTick = time.Time{}
		if item.screenElapsed >= item.screenDuration() {
			item.VisibleOnScreen = false
		}
	}
	if paused {
		for _, item := range visible {
			if !nc.screenPaused && !item.screenLastTick.IsZero() {
				if delta := now.Sub(item.screenLastTick); delta > 0 {
					item.screenElapsed += delta
					if dur := item.screenDuration(); item.screenElapsed >= dur {
						item.screenElapsed = max(0, dur-pausedNotificationMinRemaining)
					}
				}
			}
			item.screenLastTick = time.Time{}
		}
		nc.screenPaused = true
		return 0
	}

	nc.screenPaused = false
	for _, item := range visible {
		if item.screenLastTick.IsZero() {
			item.screenLastTick = now
		} else {
			if delta := now.Sub(item.screenLastTick); delta > 0 {
				item.screenElapsed += delta
			}
			item.screenLastTick = now
		}
		if item.screenElapsed >= item.screenDuration() {
			item.VisibleOnScreen = false
			item.screenLastTick = time.Time{}
		}
	}

	remainingScreen := nc.screenItems()
	if len(remainingScreen) == 0 {
		nc.resetStackExpansion()
		return 0
	}
	if len(remainingScreen) > maxVisible {
		remainingScreen = remainingScreen[:maxVisible]
	}
	var nextWake time.Duration
	for _, item := range remainingScreen {
		if item.screenLastTick.IsZero() {
			item.screenLastTick = now
		}
		rem := item.screenDuration() - item.screenElapsed
		if rem <= 0 {
			item.VisibleOnScreen = false
			item.screenLastTick = time.Time{}
			continue
		}
		if nextWake == 0 || rem < nextWake {
			nextWake = rem
		}
	}
	return nextWake
}

func (nc *notificationCenter) screenItems() []*studioNotification {
	out := []*studioNotification{}
	for _, item := range nc.items {
		if item.VisibleOnScreen && !item.Handled {
			out = append(out, item)
		}
	}
	return out
}

func (nc *notificationCenter) inboxItems() []*studioNotification {
	out := []*studioNotification{}
	for _, item := range nc.items {
		if !item.Handled {
			out = append(out, item)
		}
	}
	return out
}

func (nc *notificationCenter) unreadCount() int {
	count := 0
	for _, item := range nc.items {
		if !item.Read && !item.Handled {
			count++
		}
	}
	return count
}

func (s *viewState) baseWindowTitle() string {
	if s.windowTitle != "" {
		return s.windowTitle
	}
	return "InferYard Studio"
}

func (s *viewState) syncWindowTitle() {
	nc := s.notifications()
	title := s.baseWindowTitle()
	if s.preview == nil {
		if n := nc.unreadCount(); n > 0 {
			title = fmt.Sprintf("(%d) %s", n, title)
		}
	}
	if title == nc.lastWindowTitle {
		return
	}
	nc.lastWindowTitle = title
	if s.win != nil {
		s.win.SetTitle(title)
	}
}

func (s *viewState) shouldSuppressOSNotification(event core.Event) bool {
	if s.win == nil || !s.win.IsFocused() {
		return false
	}
	cur := canonicalPageID(s.selected)
	switch event.Type {
	case "report.created":
		return cur == "reports" || cur == "benchmarks"
	case "run.state":
		return cur == "benchmarks"
	case "download.state":
		return cur == "overview" || cur == "models" || cur == "engines"
	case "engine.state":
		return cur == "overview" || cur == "services" || cur == "benchmarks"
	default:
		return false
	}
}

func (s *viewState) notificationBell(c *ui.Context, maxCanvasWidth float32) {
	t := tokens(c)
	theme := c.Theme()
	nc := s.notifications()
	unread := nc.unreadCount()
	label := tr(c, "notif.title")
	if unread > 0 {
		label = trf(c, "notif.bell_unread", "count", unread)
	}
	c.Key("notification-bell")
	ui.Column(c).Shrink(0).Children(func() {
		anchor := ui.ButtonBase(c).Size(sidebarFooterIconSize, sidebarFooterIconSize).
			Radius(t.Radius.Control).AlignItems(ui.Center).Justify(ui.Center).Label(label)
		var face ui.Color
		resolved := false
		anchor.Draw(func(p *ui.Painter, r ui.Rect) {
			if !resolved {
				resolved = true
				switch {
				case anchor.Pressed():
					face = theme.Text.Alpha(0.14)
				case nc.bellOpen:
					face = theme.Text.Alpha(0.10)
				case anchor.Hovered():
					face = theme.Text.Alpha(0.08)
				}
			}
			if face.A > 0 {
				p.Fill(r, face, t.Radius.Control)
			}
		})
		anchor.Children(func() {
			iconColor := t.Color.FgSecondary
			if unread > 0 || nc.bellOpen || anchor.Hovered() {
				iconColor = t.Color.FgPrimary
			}
			components.Icon(c, remixicon.Bell).Size(15, 15).TextColor(iconColor).Role(ui.RoleNone)
			if unread > 0 {
				countText := fmt.Sprintf("%d", unread)
				if unread > 99 {
					countText = "99+"
				}
				badgeBg := paletteFor(theme.Dark).buttons.dangerSolid
				if badgeBg.A == 0 {
					badgeBg = t.Color.Danger.Solid
				}
				ui.Box(c).Absolute().Top(1).Right(1).MinWidth(14).Height(14).Padding(0, 3).Radius(t.Radius.Full).
					Background(badgeBg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, countText).FontSize(theme.Rem(.68)).Bold().FontFeatures("tnum").TextColor(ui.Hex("#ffffff")).SingleLine()
				})
			}
		})
		if anchor.Clicked() {
			next := !nc.bellOpen
			s.closeSidebarPopoversExcept(&nc.bellOpen)
			nc.bellOpen = next
		}
		if !nc.bellOpen {
			studioTooltip(c, anchor, label)
		}
		popWidth := float32(344)
		if maxCanvasWidth > 0 {
			popWidth = min(popWidth, max(float32(200), maxCanvasWidth))
		}
		studioPopover(c, anchor, &nc.bellOpen, popoverMotion{kind: motionSubmenu, width: popWidth}, func(panel ui.Element) {
			panel.AttachTo(anchor, ui.AnchorTopRight, ui.AnchorBottomLeft).
				Margin(0, 0, 0, t.Density.Stack).
				Padding(0).Gap(0).
				Width(popWidth).MaxWidthPercent(100).Label(tr(c, "notif.list_label"))
			popoverBody(c, panel, func() {
				s.notificationInboxPanel(c)
			})
		})
	})
}

func (s *viewState) notificationInboxPanel(c *ui.Context) {
	t := tokens(c)
	inbox := s.notifications().inboxItems()
	ui.Column(c.Key("notif-inbox-panel")).FillWidth().MinHeight(140).Transition(sizeHeightTransition(c)).Children(func() {
		ui.Row(c).FillWidth().MinHeight(t.Control.SM).AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Density.Stack, t.Density.Section).Children(func() {
			ui.Text(c, tr(c, "notif.title")).Bold().FontSize(t.Type.Body).TextColor(t.Color.FgPrimary).
				Role(ui.RoleHeading).Level(3).Grow(1).SingleLine()
			if len(inbox) > 0 && inlineButton(c, components.ButtonGhost, tr(c, "notif.mark_all_read")).Clicked() {
				s.markAllNotificationsRead()
			}
		})
		cardDivider(c)
		if len(inbox) == 0 {
			ui.Column(c).FillWidth().AlignItems(ui.Center).Justify(ui.Center).
				Padding(t.Density.Page, t.Density.Section).Gap(t.Density.Row).Children(func() {
				ui.Box(c).Size(36, 36).Radius(t.Radius.Full).Background(t.Color.Sunken).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					components.Icon(c, remixicon.Bell).Size(16, 16).TextColor(t.Color.FgTertiary).Role(ui.RoleNone)
				})
				ui.Text(c, tr(c, "notif.empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
			return
		}
		ui.Scroll(c.Key("notif-inbox-scroll")).FillWidth().MaxHeight(380).Children(func() {
			inboxCardRadius := concentricRadius(t.Radius.Surface, t.Density.Row)
			listHost := ui.Column(c.Key("notif-inbox-list")).FillWidth().Padding(t.Density.Row).Gap(t.Density.Row)
			items := beginStaggerList(c, listHost, 0)
			listHost.Children(func() {
				for _, item := range inbox {
					item := item
					items.item("inbox-"+item.ID, func() {
						ui.Box(c).FillWidth().Padding(t.Density.Stack).Radius(inboxCardRadius).
							Background(t.Color.Surface).Border(1, t.Color.BorderSubtle).Children(func() {
							s.notificationCardInner(c, item, false)
						})
					})
				}
				items.end()
			})
		})
	})
}

func relativeNotificationTimeFor(locale string, at time.Time) string {
	if at.IsZero() {
		return l10n.T(locale, "notif.time.just_now")
	}
	diff := time.Since(at)
	switch {
	case diff < time.Minute:
		return l10n.T(locale, "notif.time.just_now")
	case diff < time.Hour:
		return l10n.Tf(locale, "common.time.minutes_ago", "count", int(diff.Minutes()))
	case diff < 24*time.Hour:
		return l10n.Tf(locale, "common.time.hours_ago", "count", int(diff.Hours()))
	default:
		return at.Format("01-02 15:04")
	}
}
