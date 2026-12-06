package pages

import (
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) polystrataInstallHeaderAction(c *ui.Context, task core.DownloadTask) {
	if s.destructiveActionWithTrigger(c, destructiveOption{
		kind:         destructiveCancelDownload,
		id:           task.TaskId,
		label:        tr(c, "downloads.polystrata.cancel_install"),
		confirmLabel: tr(c, "downloads.polystrata.cancel_install_confirm"),
		dismissLabel: tr(c, "downloads.polystrata.resume_install"),
		prompt:       tr(c, "downloads.polystrata.cancel_install_prompt"),
		disabled:     s.busy,
	}, true, func(open bool) ui.Element {
		return polystrataInstallStatusButton(c, open, s.busy)
	}) {
		if s.simulate(previewCancelDownload{id: task.TaskId}) {
			return
		}
		s.workDownload(func() (string, *core.ApiError) {
			_, e := s.service.CancelDownload(task.TaskId)
			return l10n.TR("downloads.polystrata.toast.cancel_requested"), e
		})
	}
}

func polystrataInstallStatusButton(c *ui.Context, confirmOpen, disabled bool) ui.Element {
	t := tokens(c)
	theme := c.Theme()
	cancelText := tr(c, "downloads.polystrata.cancel_install")
	installText := tr(c, "downloads.badge.installing")
	wCancel, _ := c.MeasureText(0, ui.Span{Text: cancelText, Size: t.Type.Caption, Weight: 700})
	wInstall, _ := c.MeasureText(0, ui.Span{Text: installText, Size: t.Type.Caption, Weight: 700})
	pillMinW := max(float32(100), float32(math.Ceil(float64(max(wCancel, wInstall)+12+theme.Space(1.5)+theme.Space(5.25)+4))))
	b := ui.ButtonBase(c).Shrink(0).MinWidth(pillMinW).MinHeight(t.Control.SM).Padding(0, theme.Space(3), 0, theme.Space(2.25)).Radius(t.Radius.Full).Label(cancelText)
	b.Disabled(disabled)

	showCancel := !disabled && (b.Hovered() || b.Pressed() || b.FocusVisible() || confirmOpen)
	var bg, border, fg ui.Color
	borderWidth := float32(1)
	if c.Preferences().HighContrast {
		borderWidth = 1.5
	}

	if showCancel {
		danger := t.Color.Danger
		fg = danger.Fg
		border = danger.Border
		bg = danger.SubtleBg
		if b.Pressed() {
			bg = t.Color.Surface.Mix(danger.Solid, .20)
			border = danger.Solid
		}
		if c.Preferences().HighContrast {
			bg = t.Color.Surface
			border = danger.Solid
		}
	} else {
		active := t.Color.Active
		pulse := float32(0.5)
		if !disabled && !c.Preferences().ReduceMotion {
			phase := b.Loop("polystrata-install-pulse", 1800*time.Millisecond, ui.Linear)
			pulse = float32((math.Sin(float64(phase)*2*math.Pi) + 1) / 2)
		}
		fg = active.Fg
		bg = t.Color.Surface.Mix(active.Solid, 0.08+0.07*pulse)
		border = active.Solid.Alpha(0.20 + 0.24*pulse)
		if disabled {
			fg = active.Fg.Alpha(.65)
			bg = active.SubtleBg
			border = active.Border
		} else if c.Preferences().HighContrast {
			bg = t.Color.Surface
			border = active.Solid
		}
	}

	b.Background(bg).Border(borderWidth, border).TextColor(fg)
	b.Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Gap(theme.Space(1.5)).Children(func() {
			if showCancel {
				components.Icon(c, remixicon.X).Size(12, 12).TextColor(fg).Role(ui.RoleNone)
				ui.Text(c, cancelText).Bold().FontSize(t.Type.Caption).TextColor(fg).SingleLine()
			} else {
				dotLoader(c, dots.PatternSpinner, 12, fg, tr(c, "downloads.polystrata.installing_label"))
				ui.Text(c, installText).Bold().FontSize(t.Type.Caption).TextColor(fg).SingleLine()
			}
		})
	})
	if !confirmOpen && !disabled {
		studioTooltip(c, b, tr(c, "downloads.polystrata.click_cancel_tooltip"))
	}
	return b
}

func (s *viewState) polystrataInstallLogSection(c *ui.Context, taskID, logPath string) {
	t := tokens(c)
	container := ui.Column(c.Key("polystrata-live-log-" + taskID)).FillWidth().Gap(t.Density.Tight)
	open := ui.Local(container, "open", func() bool { return false })
	container.Children(func() {
		labelText := tr(c, "downloads.polystrata.log.view")
		if *open {
			labelText = tr(c, "downloads.polystrata.log.hide")
		}
		toggle := morphingLabelButton(c, "polystrata-log-toggle-"+taskID, components.ButtonGhost, sizeSM, labelText).
			AlignSelf(ui.Start)
		if toggle.Clicked() {
			*open = !*open
		}
		collapseReveal(c, "polystrata-live-log-body-"+taskID, *open, 0, func() {
			snippet := s.readDownloadLogSnippet(taskID, logPath)
			ui.Column(c).FillWidth().Gap(t.Density.Tight).
				Padding(t.Density.Row, t.Density.Stack).
				Radius(t.Radius.SM).
				Background(t.Color.Sunken).
				Border(1, t.Color.BorderSubtle).
				Children(func() {
					ui.Row(c).FillWidth().MinHeight(24).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(t.Density.Row).Children(func() {
						logBase := filepath.Base(logPath)
						logEl := ui.Text(c, logBase).FontSize(max(11, t.Type.Caption-1)).TextColor(t.Color.FgTertiary).MinWidth(0).SingleLine()
						studioTooltipIfTruncated(c, logEl, logBase, logBase, max(11, t.Type.Caption-1), false)
						if snippet != "" {
							copyBtn := ui.ButtonBase(c).Shrink(0).MinHeight(24).Padding(t.Density.Hairline, t.Density.Tight).Radius(t.Radius.XS).Label(tr(c, "downloads.polystrata.log.copy_label"))
							applyHoverPressBg(copyBtn, ui.Color{}, t.Color.SurfaceHover, t.Color.SurfacePressed, false)
							copyFg := hoverPressColor(copyBtn, t.Color.FgTertiary, t.Color.FgSecondary, t.Color.FgSecondary, false)
							copyBtn.Children(func() {
								ui.Row(c).AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
									components.Icon(c, remixicon.Copy).Size(11, 11).TextColor(copyFg).Role(ui.RoleNone)
									ui.Text(c, tr(c, "common.copy")).FontSize(max(11, t.Type.Caption-1)).TextColor(copyFg).SingleLine()
								})
							})
							if copyBtn.Clicked() {
								s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_log"), snippet)
							}
						}
					})
					ui.Scroll(c).FillWidth().Height(168).Children(func() {
						if snippet == "" {
							prettyText(c, tr(c, "downloads.polystrata.log.empty")).FontSize(t.Type.Caption).TextColor(t.Color.FgTertiary)
							return
						}
						ui.Text(c, snippet).Selectable().
							FontSize(max(11, t.Type.Caption-0.5)).
							FontFeatures("tnum").
							TextColor(t.Color.FgSecondary)
					})
				})
		})
	})
}

func (s *viewState) readDownloadLogSnippet(taskID, logPath string) string {
	if s.preview != nil {
		return s.preview.downloadLogTail(taskID)
	}
	return readLogTail(logPath, 4096)
}

func polystrataRuntimeNetworkFailure(task core.DownloadTask) bool {
	if task.Kind != "polystrata" || task.State != "failed" || task.Error == nil {
		return false
	}
	failureStage, _ := task.Error.Details["failure_stage"].(string)
	inRuntimeStage := task.Stage == "downloading_runtime" ||
		failureStage == "downloading_runtime" ||
		failureStage == "download_open" ||
		failureStage == "download_body" ||
		slices.Contains(task.Error.Limitations, "engine_acquire_incomplete")
	if !inRuntimeStage {
		return false
	}
	cause, _ := task.Error.Details["failure_cause"].(string)
	return cause == "connection_error" || cause == "network_timeout"
}

func polystrataRuntimeProxyHint(task core.DownloadTask, proxyConfigured bool) string {
	if !polystrataRuntimeNetworkFailure(task) {
		return ""
	}
	if !proxyConfigured {
		return l10n.TR("downloads.polystrata.proxy_hint.unconfigured")
	}
	return l10n.TR("downloads.polystrata.proxy_hint.configured")
}

func (s *viewState) polystrataRuntimeProxyGuidance(c *ui.Context, task core.DownloadTask) {
	proxyConfigured := strings.TrimSpace(emptyText(s.settings.Settings.DownloadProxy)) != ""
	hint := polystrataRuntimeProxyHint(task, proxyConfigured)
	collapseReveal(c, "polystrata-proxy-guidance-reveal-"+task.TaskId, hint != "", 0, func() {
		t := tokens(c)
		applyMaterial(c, ui.Column(c.Key("polystrata-proxy-guidance-"+task.TaskId)).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
			ui.Text(c, hint).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			outlineButton(c, tr(c, "downloads.polystrata.proxy_hint.action")).Label(trf(c, "downloads.polystrata.proxy_hint.action_label", "taskId", task.TaskId)).OnClick(func() {
				s.openGeneralSettings()
			})
		})
	})
}

func resolveEnginePlatform(saved, host string, platforms []string) string {
	for _, candidate := range []string{saved, host, "any"} {
		if candidate != "" && slices.Contains(platforms, candidate) {
			return candidate
		}
	}
	return platforms[0]
}

func isCUDAEngineBuild(b core.EnginePlatformBuild) bool {
	return strings.Contains(strings.ToLower(b.Variant), "cuda") ||
		strings.Contains(strings.ToLower(b.Profile), "cuda")
}

func hardwareHasNVIDIAGPU(hw deviceObject) bool {
	for _, raw := range hw.object("gpu").list("devices") {
		gpu := deviceItem(raw)
		vendor := strings.ToLower(strings.TrimSpace(gpu.valueWithMissing("vendor", "")))
		name := strings.ToLower(strings.TrimSpace(gpu.valueWithMissing("name", "")))
		if vendor == "nvidia" || hasAnySubstring(name, "nvidia", "geforce", "rtx", "quadro", "tesla") {
			return true
		}
	}
	return false
}

func nodePrefersCUDA(node core.NodeSnapshot) bool {
	if hasAnySubstring(strings.ToLower(node.Record.HardwareSummary), "nvidia", "geforce", "rtx", "quadro", "tesla") {
		return true
	}
	if snap, err := parseDeviceSnapshot(node.DeviceSnapshot.Snapshot); err == nil && snap != nil {
		return hardwareHasNVIDIAGPU(nodeHardware(snap))
	}
	return false
}

func (s *viewState) localPrefersCUDA() bool {
	if rec, ok := core.ParseStarterRecommendation(s.device.Snapshot); ok && rec.Backend == "cuda" {
		return true
	}
	if snap, err := parseDeviceSnapshot(s.device.Snapshot); err == nil && snap != nil {
		return hardwareHasNVIDIAGPU(nodeHardware(snap))
	}
	return false
}

func (s *viewState) isCatalogEngineBuildInstalled(famID string, rel core.EngineRelease, build core.EnginePlatformBuild, hostPlatform string) bool {
	if !s.isCatalogEngineReleaseInstalled(famID, rel) {
		return false
	}
	if famID != "llama-cpp" || len(rel.BuildsForPlatform(hostPlatform)) <= 1 {
		return true
	}
	wantCUDA := isCUDAEngineBuild(build)
	wantVer := normalizeCatalogEngineVersion(rel.Version)
	for _, eng := range s.registry.Engines {
		matchFam := eng.Family == famID || (eng.Family == "" && strings.Contains(strings.ToLower(eng.Name), "llama"))
		if !matchFam {
			continue
		}
		el := s.eligibility(eng.Name)
		verMatch := wantVer == "" ||
			normalizeCatalogEngineVersion(eng.Version) == wantVer ||
			normalizeCatalogEngineVersion(el.Version) == wantVer ||
			(el.State == core.EngineCheckEligible && normalizeCatalogEngineVersion(el.Release) == wantVer) ||
			strings.Contains(strings.ToLower(eng.Name), wantVer)
		if !verMatch {
			continue
		}
		gotCUDA := strings.Contains(strings.ToLower(eng.Distribution), "cuda") ||
			strings.Contains(strings.ToLower(eng.Path), "cuda") ||
			strings.Contains(strings.ToLower(eng.Name), "cuda")
		if gotCUDA == wantCUDA {
			return true
		}
	}
	return false
}

func (s *viewState) shouldShowLocalCatalogFamily(st *downloadsUIState, fam core.EngineFamilyCatalog, hostReleases []core.EngineRelease, hostPlatform string) bool {
	if !s.isEngineFamilyInstalled(fam.ID) {
		return true
	}
	rel := resolveEngineReleaseForInstall(st.selectedRelease[fam.ID], hostReleases, hostPlatform)
	builds := rel.BuildsForPlatform(hostPlatform)
	if len(builds) <= 1 {
		return false
	}
	for _, b := range builds {
		if (b.CanDirectDownloadOn(hostPlatform) || b.CanManagedVenvInstallOn(hostPlatform)) &&
			!s.isCatalogEngineBuildInstalled(fam.ID, rel, b, hostPlatform) {
			return true
		}
	}
	return false
}

func remoteNonInstallableBadge(c *ui.Context, mode core.EngineAcquireMode) string {
	if mode == core.EngineAcquireManagedSetup {
		return tr(c, "nodes.lib.cli_setup_badge")
	}
	return core.AcquireModeLabel(mode)
}

func nodeEnginesRoot(node core.NodeSnapshot, platform string) string {
	for _, root := range nodeAssetScan(node).Roots {
		if root.Kind == "engines" && strings.TrimSpace(root.Path) != "" {
			return strings.TrimRight(strings.TrimSpace(root.Path), `\/`)
		}
	}
	if strings.HasPrefix(platform, "windows/") {
		return `$HOME\.inferyard\node\workspace\engines`
	}
	return `$HOME/.inferyard/node/workspace/engines`
}

func remoteEngineInstallCommand(node core.NodeSnapshot, build core.EnginePlatformBuild, platform string) string {
	cmd := strings.TrimSpace(build.InstallCommand)
	if cmd == "" {
		return ""
	}
	root := nodeEnginesRoot(node, platform)
	sep := "/"
	if strings.HasPrefix(platform, "windows/") || strings.Contains(root, `\`) {
		sep = `\`
	}
	target := root + sep + "polystrata"
	if strings.ContainsAny(target, " \t$()") {
		target = `"` + target + `"`
	}
	for _, placeholder := range []string{`--out .\polystrata`, `--out ./polystrata`} {
		if strings.Contains(cmd, placeholder) {
			return strings.Replace(cmd, placeholder, "--out "+target, 1)
		}
	}
	return cmd
}

func pickEngineBuildForPlatform(st *downloadsUIState, familyID string, rel core.EngineRelease, platform string) core.EnginePlatformBuild {
	return pickEngineBuildForPlatformPref(st, familyID, rel, platform, false)
}

func pickEngineBuildForPlatformPref(st *downloadsUIState, familyID string, rel core.EngineRelease, platform string, preferCUDA bool) core.EnginePlatformBuild {
	builds := rel.BuildsForPlatform(platform)
	if len(builds) == 0 {
		return rel.Builds[0]
	}
	return pickEngineBuildForIDPref(st.selectedBuild[familyID], builds, preferCUDA)
}

func pickEngineBuildForIDPref(wantID string, builds []core.EnginePlatformBuild, preferCUDA bool) core.EnginePlatformBuild {
	for _, b := range builds {
		if b.ID == wantID {
			return b
		}
	}
	if preferCUDA {
		for _, b := range builds {
			if isCUDAEngineBuild(b) {
				return b
			}
		}
	}
	return builds[0]
}

func engineReleaseOptionLabel(rel core.EngineRelease) string {
	label := rel.Version + " · " + core.DistributionLabel(rel.Distribution) + " · " + core.ChannelLabel(rel.Channel)
	if rel.Recommended {
		return l10n.TRf("downloads.engine_drawer.release_recommended", "label", label)
	}
	return label
}

func engineReleaseLink(family core.EngineFamilyCatalog, rel core.EngineRelease) string {
	if rel.ReleaseURL != "" {
		return rel.ReleaseURL
	}
	if family.ReleasesURL != "" {
		return family.ReleasesURL
	}
	return family.HomepageURL
}

func engineChannelState(ch core.ReleaseChannel) stateKind {
	switch ch {
	case core.ReleaseStable, core.ReleaseLatest:
		return stateSuccess
	case core.ReleasePreRelease:
		return stateWarning
	default:
		return stateNeutral
	}
}
