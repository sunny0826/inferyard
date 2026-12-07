package pages

import (
	"cmp"
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

type queueActivity struct{ running, waiting int }

func (q queueActivity) active() bool { return q.running+q.waiting > 0 }

func (s *viewState) queueActivity() queueActivity {
	q, speedListed, localSpeed := queueActivity{}, false, s.localSpeedCurrent()
	for _, task := range s.tasks {
		if terminal(task.State) {
			continue
		}
		if task.Queued || task.State == "queued" {
			q.waiting++
		} else {
			q.running++
		}
		speedListed = speedListed || (localSpeed != nil && task.TaskId == localSpeed.id)
	}
	if !speedListed && localSpeed != nil && localSpeed.active() {
		if localSpeed.stage == speedQueued {
			q.waiting++
		} else {
			q.running++
		}
	}
	return q
}

const sidebarFooterIconSize float32 = 30

type sidebarStatusSpec struct {
	key         string
	label       string
	ariaLabel   string
	badgeText   string
	dot         bool
	dotPulse    bool
	kind        stateKind
	highlight   bool
	progress    float64
	popWidth    float32
	leading     func()
	leadingWith func(hovered bool)
	onClick     func()
	open        *bool
	pop         func(close func())
}

func (s *viewState) closeSidebarPopoversExcept(keep *bool) {
	for _, flag := range []*bool{
		&s.sidebarEnvOpen, &s.libraryHwExpanded, &s.sidebarServiceOpen, &s.sidebarQueueOpen,
		&s.sidebarDownloadOpen, &s.nodes.tunnelsOpen, &s.notifications().bellOpen,
	} {
		if flag != keep {
			*flag = false
		}
	}
}

func (s *viewState) sidebarStatusArea(c *ui.Context) {
	s.sidebarEnvironmentRow(c)
	s.sidebarHardwareRow(c)
	s.sidebarServiceRow(c)
	s.sidebarQueueRow(c)
	s.sidebarDownloadRow(c)
	s.sidebarTunnelRow(c)
}

func (s *viewState) sidebarServiceRow(c *ui.Context) {
	if s.remoteView() {
		s.sidebarRemoteServiceRow(c)
		return
	}
	t, q := tokens(c), s.queueActivity()
	active, exited := s.activeManagedServices(), s.effectiveExitedNotices()
	state := cmp.Or(s.engineState.State, "stopped")
	if len(active) > 0 {
		state = active[0].State
	} else if (state == "stopped" || state == "failed") && len(s.pendingStandalonePreparations()) > 0 {
		state = "starting"
	}
	exitedAlert := len(exited) > 0 && len(active) == 0
	kind, label, highlight := engineStateKind(state), tr(c, "sidebar.status.service_idle"), false
	var onClick func()
	if exitedAlert {
		kind, highlight = stateDanger, true
		label = pick(len(exited) > 1, trf(c, "sidebar.status.services_exited_count", "count", len(exited)), tr(c, "sidebar.status.service_exited"))
		onClick = func() { s.navigateTo("services", "") }
	} else if len(active) > 1 {
		kind, label = stateSuccess, trf(c, "sidebar.status.services_running_count", "count", len(active))
	} else {
		switch state {
		case "running":
			label = tr(c, "sidebar.status.service_running")
		case "starting":
			label = tr(c, "sidebar.status.service_starting")
		case "stopping":
			label = tr(c, "sidebar.status.service_stopping")
		case "orphaned":
			label, highlight = tr(c, "sidebar.status.service_orphaned"), true
		case "failed":
			label, highlight = tr(c, "sidebar.status.service_failed"), true
		}
	}
	aria := pick(exitedAlert || len(active) > 1, label, trf(c, "shell.header.engine_label", "status", stateLabelFor(contextLocale(c), state)))
	runningLike := len(active) > 0 || state == "running" || state == "starting" || state == "stopping"
	animated := !exitedAlert && runningLike
	badgeText := ""
	if exitedAlert && len(exited) > 1 {
		badgeText = fmt.Sprintf("%d", len(exited))
	} else if !exitedAlert && len(active) > 1 {
		badgeText = fmt.Sprintf("%d", len(active))
	}
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-engine-status", label: label, ariaLabel: aria, badgeText: badgeText,
		dot: !exitedAlert && badgeText == "" && runningLike, dotPulse: animated,
		kind: kind, highlight: highlight, progress: -1, popWidth: c.Theme().Space(92), onClick: onClick,
		leadingWith: func(hovered bool) {
			if exitedAlert || state == "failed" || state == "orphaned" {
				components.Icon(c, remixicon.CircleAlert).Size(15, 15).TextColor(stateColor(c, kind)).Role(ui.RoleNone)
				return
			}
			components.Icon(c, remixicon.Server).Size(15, 15).TextColor(pick(hovered || runningLike, t.Color.FgPrimary, t.Color.FgSecondary)).Role(ui.RoleNone)
		},
		open: &s.sidebarServiceOpen,
		pop: func(close func()) {
			if len(active) > 1 || (len(active) == 1 && active[0].Origin == core.EngineOriginStandalone) {
				s.sidebarManagedServicesPopover(c, active, q.active(), close)
			} else {
				s.engineStatusPanel(c, q.active(), close)
			}
			button(c, tr(c, "sidebar.status.open_services")).AlignSelf(ui.Start).OnClick(func() { s.navigateTo("services", ""); close() })
		},
	})
}

func (s *viewState) sidebarManagedServicesPopover(c *ui.Context, active []core.EngineState, runActive bool, close func()) {
	t := tokens(c)
	vStack(c, t.Density.Row, func() {
		heading(c, trf(c, "sidebar.popover.title", "count", len(active)), 3)
		listHost := ui.Column(c.Key("sidebar-svc-list")).FillWidth().Gap(t.Density.Row)
		items := beginStaggerList(c, listHost, 0)
		listHost.Children(func() {
			for _, svc := range active {
				items.item("sidebar-svc-"+serviceKey(svc), func() {
					modelName := s.serviceModelTitle(c, svc)
					uiURL, canOpen, _ := serviceWebUIInfo(svc)
					_, hasEndpoint := serviceEndpointDisplay(svc)
					applyMaterial(c, ui.Column(c).FillWidth().Padding(t.Density.Row).Gap(t.Density.Tight), materialSunken).Children(func() {
						hRow(c, t.Density.Tight, func() {
							ui.Text(c, modelName).Bold().FontSize(t.Type.Caption).Grow(1).MinWidth(0).SingleLine()
							if svc.LANAccess {
								smBadge(c, tr(c, "services.card.badge.lan"), stateWarning, badgeSoft)
							}
							if svc.Port > 0 {
								captionNum(c, fmt.Sprintf(":%d", svc.Port)).SingleLine()
							}
						})
						studioTooltipGroup(c, ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
							if canOpen {
								outlineIconButton(c, remixicon.ExternalLink, tr(c, "common.web_ui")).
									Label(tr(c, "common.web_ui") + " · " + modelName).OnClick(func() { s.openEngineWebUI(c, uiURL) })
							}
							if hasEndpoint {
								outlineIconButton(c, remixicon.Copy, tr(c, "common.copy")).
									Label(tr(c, "common.copy") + " · " + modelName).OnClick(func() { s.copyServiceEndpoint(c, svc) })
							}
							ui.Box(c).Grow(1)
							dangerIconButton(c, remixicon.Square, tr(c, "common.stop")).
								Label(tr(c, "common.stop") + " · " + modelName).Disabled(!s.serviceStopEnabled(svc, runActive)).
								OnClick(func() {
									if svc.ServiceID != "" {
										s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopService, id: svc.ServiceID})
									} else {
										s.pendingDestructive = s.destructiveRequestFor(destructiveOption{kind: destructiveStopEngine, id: "header"})
									}
									close()
								})
						})
					})
				})
			}
			items.end()
		})
	})
}

func (s *viewState) sidebarQueueRow(c *ui.Context) { s.sidebarQueueRowFor(c, s.remoteView()) }

func (s *viewState) sidebarQueueRowFor(c *ui.Context, remote bool) {
	var running, waiting int
	var activeTasks []core.RunTask
	online := true
	if remote {
		node := s.activeNode()
		online = node.Online
		for _, job := range node.Jobs {
			if terminal(job.Task.State) {
				continue
			}
			activeTasks = append(activeTasks, job.Task)
			if job.Task.Queued || job.Task.State == "queued" {
				waiting++
			} else {
				running++
			}
		}
		if len(activeTasks) == 0 {
			return
		}
	} else {
		q := s.queueActivity()
		if !q.active() && !s.busy {
			return
		}
		running, waiting = q.running, q.waiting
		for _, task := range s.tasks {
			if !terminal(task.State) {
				activeTasks = append(activeTasks, task)
			}
		}
	}
	label := tr(c, "sidebar.status.queue_preparing")
	if total := running + waiting; total > 0 {
		if waiting > 0 {
			label = trf(c, "sidebar.status.queue_running_waiting", "running", running, "waiting", waiting)
		} else {
			label = trf(c, "sidebar.status.queue_running", "running", running)
		}
	}
	badgeText := pick(running+waiting > 0, fmt.Sprintf("%d", running+waiting), "")
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: pick(remote, "sidebar-remote-queue-status", "sidebar-queue-status"), label: label, ariaLabel: label,
		badgeText: badgeText, kind: stateActive, progress: -1,
		leading: func() { sidebarQueueLeading(c, (online && running > 0) || (!remote && s.busy)) },
		open:    &s.sidebarQueueOpen,
		pop: func(close func()) {
			t := tokens(c)
			vStack(c, t.Density.Row, func() {
				hRow(c, t.Density.Row, func() {
					heading(c, tr(c, "shell.header.task_queue"), 3).Grow(1).MinWidth(0)
					smBadge(c, label, stateActive, badgeSoft)
				})
				queueList := ui.Column(c.Key("sidebar-queue-list")).FillWidth().Gap(t.Density.Tight)
				qItems := beginStaggerList(c, queueList, 0)
				queueList.Children(func() {
					for _, raw := range activeTasks {
						task := raw
						qItems.item("sidebar-queue-"+task.TaskId, func() {
							isRunning := online && !task.Queued && task.State != "queued"
							title := ""
							if remote {
								task = s.effectiveLiveTask(s.enrichTaskForDisplay(task))
								title = benchmarkTaskTitle(c, task)
							} else if task.Bundle != nil {
								title = *task.Bundle
							} else {
								title = tr(c, "common.context_speed")
							}
							applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
								Padding(t.Density.Inset, t.Density.Row), materialSunken).Children(func() {
								queueTaskIndicator(c, isRunning)
								ui.Text(c, title+" · "+taskLabelFor(contextLocale(c), task)).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
							})
						})
					}
					qItems.end()
				})
				outlineButton(c, tr(c, "sidebar.status.open_benchmarks")).AlignSelf(ui.Start).OnClick(func() { s.navigateTo("benchmarks", ""); close() })
			})
		},
	})
}

func (s *viewState) sidebarDownloadRow(c *ui.Context) {
	n := s.activeDownloadCount()
	if n <= 0 {
		return
	}
	label, pct := trf(c, "sidebar.status.downloads_active", "count", n), s.activeDownloadProgress()
	tip := label
	if pct >= 0 {
		tip = fmt.Sprintf("%s · %d%%", label, int(pct*100))
	}
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-download-status", label: tip, ariaLabel: label,
		badgeText: fmt.Sprintf("%d", n), kind: stateActive, progress: pct,
		leading: func() {
			components.Icon(c, remixicon.Download).Size(15, 15).TextColor(stateColor(c, stateActive)).Role(ui.RoleNone)
		},
		open: &s.sidebarDownloadOpen,
		pop: func(close func()) {
			ui.Text(c, label)
			button(c, tr(c, "sidebar.status.open_models")).AlignSelf(ui.Start).OnClick(func() { s.navigateTo("models", ""); close() })
		},
	})
}

func (s *viewState) activeDownloadProgress() float64 {
	var total, done int64
	hasBytes := false
	for _, task := range s.downloads {
		if task.State == "downloading" && task.TotalBytes != nil && *task.TotalBytes > 0 {
			hasBytes = true
			total += *task.TotalBytes
			done += task.DownloadedBytes
		}
	}
	if !hasBytes || total <= 0 {
		return -1
	}
	return max(0.0, min(1.0, float64(done)/float64(total)))
}

func (s *viewState) sidebarStatusRow(c *ui.Context, sp sidebarStatusSpec) {
	t, theme, scale := tokens(c), c.Theme(), stateScale(c, sp.kind)
	aria, tip := cmp.Or(sp.ariaLabel, sp.label), cmp.Or(sp.label, sp.ariaLabel)
	isOpen := sp.open != nil && *sp.open
	anchor := ui.Box(c.Key(sp.key)).Size(sidebarFooterIconSize, sidebarFooterIconSize).
		Radius(t.Radius.Control).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
		Transition(collapseTransition(c)).Role(ui.RoleButton).Focusable().Label(aria)
	activeHover := anchor.Hovered() || anchor.Pressed() || isOpen
	switch {
	case anchor.Pressed():
		anchor.Background(t.Color.SurfacePressed)
	case sp.highlight:
		anchor.Background(scale.SubtleBg)
	case activeHover:
		anchor.Background(t.Color.SurfaceHover)
	}
	if anchor.Clicked() {
		if sp.onClick != nil {
			s.closeSidebarPopoversExcept(nil)
			sp.onClick()
		} else if sp.open != nil && sp.pop != nil {
			next := !*sp.open
			s.closeSidebarPopoversExcept(sp.open)
			*sp.open = next
		}
	}
	anchor.Children(func() {
		if sp.leadingWith != nil {
			sp.leadingWith(activeHover)
		} else if sp.leading != nil {
			sp.leading()
		}
		if sp.badgeText != "" {
			badgeBg := stateScale(c, sp.kind).Solid
			if badgeBg.A == 0 {
				badgeBg = stateColor(c, sp.kind)
			}
			ui.Box(c).Absolute().Top(1).Right(1).MinWidth(14).Height(14).Padding(0, 3).Radius(t.Radius.Full).
				Background(badgeBg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, sp.badgeText).FontSize(theme.Rem(.68)).Bold().FontFeatures("tnum").TextColor(solidContrastFg(badgeBg)).SingleLine()
			})
		} else if sp.dot {
			dotBox := ui.Box(c).Absolute().Top(4).Right(4).Size(7, 7).Radius(t.Radius.Full).Background(stateColor(c, sp.kind))
			if sp.dotPulse && motionAnimated(c) {
				phase := dotBox.Loop(sp.key+"-pulse", motionDuration(c, statusDotPulseDuration), ui.Linear)
				dotBox.Opacity(.55 + .45*float32((math.Sin(float64(phase)*2*math.Pi)+1)/2))
			}
		}
		if sp.progress >= 0 {
			ui.Box(c).Absolute().Left(4).Right(4).Bottom(2).Children(func() { progressBar(c, sp.progress, sp.label).Height(2) })
		}
	})
	if !isOpen {
		studioTooltip(c, anchor, tip)
	}
	if sp.open != nil && sp.pop != nil {
		width := sp.popWidth
		if width <= 0 {
			width = theme.Space(78)
		}
		studioPopover(c, anchor, sp.open, popoverMotion{kind: motionSubmenu, width: width}, func(panel ui.Element) {
			panel.AttachTo(anchor, ui.AnchorTopRight, ui.AnchorBottomLeft).Margin(0, 0, 0, t.Density.Stack).
				Width(width).MaxWidthPercent(100).Label(trf(c, "shell.header.status_panel_label", "label", aria))
			popoverBody(c, panel, func() { sp.pop(func() { *sp.open = false }) })
		})
	}
}
