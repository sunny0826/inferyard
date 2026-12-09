package pages

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) sidebarHardwareRow(c *ui.Context) {
	t := tokens(c)
	isRemote, node, reg, dev := s.remoteView(), s.activeNode(), s.activeRegistry(), s.activeDevice()
	snapshot, parseError := parseDeviceSnapshot(dev.Snapshot)
	summary := s.hardwareCompactSummary(c, snapshot, parseError)
	if isRemote {
		summary = cmp.Or(s.nodeHardwareLabel(c, node), summary)
		if reg.DiskFreeBytes != nil {
			summary += " · " + trf(c, "nodes.lib.hw_disk_free", "disk", formatDownloadBytes(*reg.DiskFreeBytes))
		}
	}

	scanned := !reg.ScanIncomplete && reg.ModelError == nil
	badges := libraryHardwareBadges(isRemote && !node.Online, scanned, registryTaskAssets(reg))

	dot, kind, highlight := false, stateSuccess, false
	if parseError != nil || (!isRemote && s.device.LastError != nil && !s.suppressOutdatedCLIError(s.device.LastError)) {
		dot, kind, highlight = true, stateDanger, true
	} else if slices.ContainsFunc(badges, func(b hardwareBadge) bool { return b.kind == stateWarning }) {
		dot, kind = true, stateWarning
	}

	hwHint := cmp.Or(hardwarePrimaryBrandHint(snapshot.object("hardware")), summary)
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-hardware-status", label: summary, ariaLabel: tr(c, "library.hw.title") + " · " + summary,
		dot: dot, kind: kind, highlight: highlight, progress: -1, popWidth: c.Theme().Space(96),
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
			s.sidebarHardwarePopoverContent(c, hardwarePopoverSpec{
				isRemote: isRemote, snapshot: snapshot, parseError: parseError,
				summary: summary, badges: badges, close: close,
			})
		},
	})
}

type hardwarePopoverSpec struct {
	isRemote   bool
	snapshot   deviceObject
	parseError error
	summary    string
	badges     []hardwareBadge
	close      func()
}

func (s *viewState) sidebarHardwarePopoverContent(c *ui.Context, spec hardwarePopoverSpec) {
	t := tokens(c)
	hwHint := cmp.Or(hardwarePrimaryBrandHint(spec.snapshot.object("hardware")), spec.summary)
	verticalFadeScroll(c, "library-hw-popover-scroll", 420, tr(c, "library.hw.title"), func() {
		ui.Column(c.Key("library-hw-popover")).FillWidth().MinWidth(0).Gap(t.Density.Row).Children(func() {
			hRow(c, t.Density.Row, func() {
				renderBrandHardwareIcon(c, hwHint, 15, remixicon.Cpu, stateColor(c, stateActive))
				truncTextMiddle(c, spec.summary, t.Type.Body, 700, t.Color.FgPrimary, true).Grow(1)
				if !spec.isRemote {
					s.libraryDeviceRefreshButton(c, tr(c, "device.action.refresh"))
				}
			}).MinWidth(0)
			ui.Row(c.Key("library-hw-badges")).FillWidth().MinWidth(0).MinHeight(t.Control.MD).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				for _, b := range spec.badges {
					smBadge(c, tr(c, b.key), b.kind, badgeSoft)
					if b.action != "" {
						targetPage := b.page
						ghostButton(c, tr(c, b.action)).OnClick(func() { s.navigateTo(targetPage, ""); spec.close() })
					}
				}
			})
			ui.Column(c.Key("library-hw-details")).FillWidth().MinWidth(0).MinHeight(180).Gap(t.Density.Row).
				Transition(sizeHeightTransition(c)).Children(func() {
				if spec.isRemote {
					if hw := nodeHardware(spec.snapshot); len(hw) > 0 && spec.parseError == nil {
						applyMaterial(c, ui.Column(c).FillWidth().MinWidth(0).Gap(t.Density.Tight).Padding(t.Density.Row, t.Density.Stack), materialSunken).Children(func() {
							deviceHardwareRows(c, hw)
						})
					}
				} else {
					s.libraryHardwareDetails(c, spec.snapshot, spec.parseError)
				}
			})
		})
	})
}

func (s *viewState) hardwareCompactSummary(c *ui.Context, snapshot deviceObject, parseError error) string {
	if snapshot == nil || parseError != nil {
		return tr(c, "library.hw.title")
	}
	hw, missing := snapshot.object("hardware"), tr(c, "common.unknown")
	var parts []string
	if cpu := deviceMeasurementFor(c, hw, "cpu_model", false); cpu != "" && cpu != missing {
		parts = append(parts, cpu)
	}
	if mem := deviceBytesFor(c, hw["memory_total_bytes"]); mem != "" && mem != missing {
		parts = append(parts, mem)
	}
	return cmp.Or(strings.Join(parts, " · "), tr(c, "library.hw.title"))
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
		s.libraryDeviceRefreshButton(c, tr(c, "common.retry"))
		button(c, tr(c, "common.action.go_settings")).OnClick(s.openGeneralSettings)
	})
	if parseError != nil {
		noticeBanner(c, noticeBannerOptions{
			Kind: stateDanger, Message: tr(c, "device.error.unreadable_snapshot"),
			Actions: func() {
				s.libraryDeviceRefreshButton(c, tr(c, "device.action.recollect"))
				button(c, tr(c, "device.action.check_settings")).OnClick(s.openGeneralSettings)
			},
		})
		return
	}
	if snapshot == nil && s.device.LastError == nil && !s.device.Refreshing {
		secondaryCaption(c, tr(c, "library.hw.summary_uncollected"))
	}
}

func (s *viewState) libraryDeviceRefreshButton(c *ui.Context, label string) {
	refreshIconButton(c, label, s.device.Refreshing || s.actionBusy("refresh-device")).Disabled(s.deviceCollectionBlocked()).OnClick(s.refreshDevice)
}

type hardwareBadge struct {
	key, action string
	kind        stateKind
	page        string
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
		badges = append(badges, hardwareBadge{key: "library.hw.missing_engine", action: "library.hw.go_engines", kind: stateWarning, page: "engines"})
	}
	if !assets.model {
		badges = append(badges, hardwareBadge{key: "library.hw.missing_model", action: "common.action.download_model", kind: stateWarning, page: "models"})
	}
	if len(badges) == 0 {
		return []hardwareBadge{{key: "library.hw.ready", kind: stateSuccess}}
	}
	return badges
}

var environmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func quote(s string) string           { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func joinParts(parts []string) string { return strings.Join(parts, " · ") }

func modelTaskAction(c *ui.Context, s *viewState, model core.ModelAsset) {
	if !model.Available {
		return
	}
	var reason string
	switch {
	case s.environmentMissing():
		reason = tr(c, "shell.nav.new_task_hint.env_missing")
	case s.busy:
		reason = tr(c, "models.action.blocked.busy")
	case s.roundWorkActive():
		reason = tr(c, "models.action.benchmark_blocked_hint")
	}
	if modelRowButtonClicked(c, cardGhostIconButton, remixicon.Gauge, tr(c, "models.action.benchmark_with_model"), model.Name, reason) {
		if eng := s.resolveCompatibleEngineForModel(model.Name); eng != "" {
			s.newBenchmarkWithSelection(eng, model.Name)
		} else {
			s.newBenchmark()
		}
	}
}

func modelRowButtonClicked(c *ui.Context, render func(*ui.Context, func() *ui.SVG, string) ui.Element, icon func() *ui.SVG, label, modelName, reason string) bool {
	renderButton := func() ui.Element { return render(c, icon, "").Label(label + " · " + modelName) }
	if reason != "" {
		iconButtonWithTooltip(c, reason, func() ui.Element { return renderButton().Disabled(true) })
		return false
	}
	btn := renderButton()
	studioTooltipVisual(c, btn, label)
	return btn.Clicked()
}

func (s *viewState) engineBadgeState(engine core.EngineAsset) (string, stateKind) {
	switch s.eligibility(engine.Name).State {
	case core.EngineCheckEligible:
		return l10n.TR("engine.badge.eligible"), stateSuccess
	case core.EngineCheckChecking:
		return l10n.TR("engine.badge.checking"), stateActive
	case core.EngineCheckIneligible:
		return l10n.TR("common.unavailable"), stateDanger
	default:
		return l10n.TR("engine.badge.unknown"), stateNeutral
	}
}

func (s *viewState) engineStateLine(engine core.EngineAsset) string {
	parts := appendNonEmpty(nil, engine.Family)
	declLabel := l10n.TR("engine.detail.installation_decl")
	if engine.Kind == "local_installation" && !strings.Contains(engine.Source, declLabel) {
		parts = append(parts, declLabel)
	}
	parts = appendNonEmpty(parts, engine.Source)
	el := s.eligibility(engine.Name)
	switch el.State {
	case core.EngineCheckEligible:
		if len(parts) == 0 {
			parts = append(parts, l10n.TR("engine.detail.verified"))
		}
	case core.EngineCheckChecking:
		parts = append(parts, l10n.TR("engine.detail.checking"))
	case core.EngineCheckIneligible:
		if el.Release != "" {
			parts = append(parts, l10n.TRf("engine.detail.ineligible_release", "reason", human(el.Reason), "release", el.Release))
		} else {
			parts = append(parts, l10n.TRf("common.unavailable_reason", "reason", human(el.Reason)))
		}
	default:
		if !s.checks.Supported {
			parts = append(parts, l10n.TR("engine.detail.unverified_cli_old"))
		} else if el.Reason != "" {
			parts = append(parts, l10n.TRf("engine.detail.unverified_reason", "reason", human(el.Reason)))
		} else {
			parts = append(parts, l10n.TR("engine.badge.unknown"))
		}
		if s.checks.Supported && el.Detail != "" {
			parts = append(parts, el.Detail)
		}
	}
	return joinParts(parts)
}

func (s *viewState) engineFit() string {
	if !s.checks.Supported && len(s.registry.Engines) > 0 {
		return l10n.TR("common.cli_outdated_verify_hint")
	}
	eligible, ineligible := 0, 0
	for _, e := range s.registry.Engines {
		switch s.eligibility(e.Name).State {
		case core.EngineCheckEligible:
			eligible++
		case core.EngineCheckIneligible:
			ineligible++
		}
	}
	key := pick(s.checks.Checking > 0, "engine.fit.checking", "engine.fit.summary")
	return l10n.TRf(key, "eligible", strconv.Itoa(eligible), "ineligible", strconv.Itoa(ineligible))
}

func (s *viewState) refreshAssetsAction() {
	if s.refreshing || s.busy || s.service == nil {
		return
	}
	s.refreshing = true
	_ = s.service.RefreshAssets()
	_ = s.service.RefreshDevice()
	go s.service.VerifyEngines()
	go s.refresh(true)
}
