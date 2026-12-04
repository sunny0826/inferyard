package pages

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/icons/remixicon"
)

func (s *viewState) sidebarHardwareRow(c *ui.Context) {
	t := tokens(c)
	isRemote := s.remoteView()
	node := s.activeNode()
	reg := s.activeRegistry()
	dev := s.activeDevice()
	snapshot, parseError := parseDeviceSnapshot(dev.Snapshot)
	summary := s.hardwareCompactSummary(c, snapshot, parseError)
	if isRemote {
		if label := s.nodeHardwareLabel(c, node); label != "" {
			summary = label
		}
		if reg.DiskFreeBytes != nil {
			summary += " · " + trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*reg.DiskFreeBytes))
		}
	}

	scanned := !reg.ScanIncomplete && reg.ModelError == nil
	badges := libraryHardwareBadges(isRemote && !node.Online, scanned, registryTaskAssets(reg))

	dot := false
	kind := stateSuccess
	highlight := false
	if parseError != nil || (!isRemote && s.device.LastError != nil && !s.suppressOutdatedCLIError(s.device.LastError)) {
		dot = true
		kind = stateDanger
		highlight = true
	} else {
		for _, b := range badges {
			if b.kind == stateWarning {
				dot = true
				kind = stateWarning
				break
			}
		}
	}

	hwHint := hardwarePrimaryBrandHint(snapshot.object("hardware"))
	if hwHint == "" {
		hwHint = summary
	}

	s.sidebarStatusRow(c, sidebarStatusSpec{
		key:       "sidebar-hardware-status",
		label:     summary,
		ariaLabel: tr(c, "library.hw.title") + " · " + summary,
		dot:       dot,
		kind:      kind,
		highlight: highlight,
		progress:  -1,
		popWidth:  c.Theme().Space(96),
		leadingWith: func(hovered bool) {
			iconColor := t.Color.FgSecondary
			if highlight {
				iconColor = stateColor(c, kind)
			} else if hovered || s.libraryHwExpanded {
				iconColor = t.Color.FgPrimary
			}
			renderBrandHardwareIcon(c, hwHint, 15, remixicon.Cpu, iconColor)
		},
		open: &s.libraryHwExpanded,
		pop: func(close func()) {
			s.sidebarHardwarePopoverContent(c, isRemote, snapshot, parseError, summary, badges, close)
		},
	})
}

func (s *viewState) sidebarHardwarePopoverContent(
	c *ui.Context,
	isRemote bool,
	snapshot deviceObject,
	parseError error,
	summary string,
	badges []hardwareBadge,
	close func(),
) {
	t := tokens(c)
	hwHint := hardwarePrimaryBrandHint(snapshot.object("hardware"))
	if hwHint == "" {
		hwHint = summary
	}
	ui.Column(c.Key("library-hw-popover")).FillWidth().Gap(t.Density.Row).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			renderBrandHardwareIcon(c, hwHint, 15, remixicon.Cpu, stateColor(c, stateActive))
			ui.Text(c, summary).Bold().FontSize(t.Type.Body).FontFeatures("tnum").Grow(1).MinWidth(0).SingleLine()
			if !isRemote {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.refresh"))
			}
		})
		ui.Row(c.Key("library-hw-badges")).FillWidth().MinHeight(t.Control.MD).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
			for _, b := range badges {
				inlineBadge(c, tr(c, b.key), b.kind, badgeOptions{Size: sizeSM})
				if b.action != "" {
					tab := b.tab
					ghostButton(c, tr(c, b.action)).OnClick(func() {
						s.libraryTab = tab
						s.navigateTo("library", "")
						close()
					})
				}
			}
		})
		ui.Column(c.Key("library-hw-details")).FillWidth().MinHeight(180).Gap(t.Density.Row).
			Transition(sizeHeightTransition(c)).Children(func() {
			if isRemote {
				if hw := nodeHardware(snapshot); len(hw) > 0 && parseError == nil {
					applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
						deviceHardwareRows(c, hw)
					})
				}
			} else {
				s.libraryHardwareDetails(c, snapshot, parseError)
			}
		})
	})
}

func (s *viewState) hardwareCompactSummary(c *ui.Context, snapshot deviceObject, parseError error) string {
	if snapshot == nil || parseError != nil {
		return tr(c, "library.hw.title")
	}
	hw := snapshot.object("hardware")
	missing := tr(c, "device.missing")
	var parts []string
	if cpu := deviceMeasurementFor(c, hw, "cpu_model", false); cpu != "" && cpu != missing {
		parts = append(parts, cpu)
	}
	if mem := deviceBytesFor(c, hw["memory_total_bytes"]); mem != "" && mem != missing {
		parts = append(parts, mem)
	}
	if len(parts) == 0 {
		return tr(c, "library.hw.title")
	}
	return strings.Join(parts, " · ")
}

func (s *viewState) libraryHardwareDetails(c *ui.Context, snapshot deviceObject, parseError error) {
	if snapshot != nil && parseError == nil {
		t := tokens(c)
		applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
			deviceHardwareRows(c, snapshot.object("hardware"))
		})
	}
	deviceErr := s.device.LastError
	if s.suppressOutdatedCLIError(deviceErr) {
		deviceErr = nil
	}
	errorRecoveryBanner(c, deviceErr, func() {
		s.libraryDeviceRefreshButton(c, tr(c, "device.action.retry"))
		if button(c, tr(c, "device.action.open_settings")).Clicked() {
			s.openGeneralSettings()
		}
	})
	if parseError != nil {
		noticeBanner(c, noticeBannerOptions{
			Kind:    stateDanger,
			Message: tr(c, "device.error.unreadable_snapshot"),
			Actions: func() {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.recollect"))
				button(c, tr(c, "device.action.check_settings")).OnClick(func() { s.openGeneralSettings() })
			},
		})
		return
	}
	if snapshot == nil && s.device.LastError == nil && !s.device.Refreshing {
		t := tokens(c)
		ui.Text(c, tr(c, "library.hw.summary_uncollected")).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
	}
}

func (s *viewState) libraryDeviceRefreshButton(c *ui.Context, label string) {
	refreshIconButton(c, label, s.device.Refreshing || s.actionBusy("refresh-device")).Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
}

type hardwareBadge struct {
	key, action string
	kind        stateKind
	tab         int
}

func libraryHardwareBadges(offline, scanned bool, assets taskAssets) []hardwareBadge {
	if offline {
		return []hardwareBadge{{key: "nodes.lib.hw_cached", kind: stateNeutral}}
	}
	if !scanned {
		return nil
	}
	var badges []hardwareBadge
	if !assets.engine {
		badges = append(badges, hardwareBadge{key: "library.hw.missing_engine", action: "library.hw.go_engines", kind: stateWarning, tab: libraryTabEngines})
	}
	if !assets.model {
		badges = append(badges, hardwareBadge{key: "library.hw.missing_model", action: "library.hw.go_models", kind: stateWarning, tab: libraryTabModels})
	}
	if len(badges) == 0 {
		return []hardwareBadge{{key: "library.hw.ready", kind: stateSuccess}}
	}
	return badges
}
