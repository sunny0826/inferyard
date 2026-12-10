package pages

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	remixicon "inferyard/studio/internal/icons/kubai"
)

func (s *viewState) modelEvidenceFor(modelName string) (core.ModelEvidenceSummary, bool) {
	if len(s.modelEvidence) == 0 {
		return core.ModelEvidenceSummary{}, false
	}
	key := core.NormalizeModelEvidenceKey(modelName)
	if key == "" {
		return core.ModelEvidenceSummary{}, false
	}
	summary, ok := s.modelEvidence[key]
	return summary, ok && summary.Best != nil
}

func (s *viewState) ensureModelEvidenceLoaded() {
	if s.modelEvidence != nil || s.service == nil || s.modelEvidenceLoading {
		return
	}
	if s.win == nil && s.updateWindow == nil {
		ev := s.service.ModelBenchmarkEvidence()
		if ev == nil {
			ev = map[string]core.ModelEvidenceSummary{}
		}
		s.modelEvidence = ev
		return
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		return
	}
	svc := s.service
	s.modelEvidenceLoading = true
	go func() {
		ev := svc.ModelBenchmarkEvidence()
		if ev == nil {
			ev = map[string]core.ModelEvidenceSummary{}
		}
		s.updateViewIfActive(func() {
			s.modelEvidenceLoading = false
			if s.modelEvidence == nil {
				s.modelEvidence = ev
			}
		})
	}()
}

func matchModelEvidenceSpeed(summary core.ModelEvidenceSummary, wantEngine string) (*core.EngineSpeedRecord, bool) {
	if wantEngine != "" {
		for _, rec := range summary.ByEngine {
			if core.NormalizeEvidenceEngineKey(rec.Engine) == wantEngine {
				cp := rec
				return &cp, true
			}
		}
		return nil, false
	}
	if summary.Best != nil {
		cp := *summary.Best
		return &cp, true
	}
	return nil, false
}

func (s *viewState) bestSpeedForService(svc core.EngineState) (*core.EngineSpeedRecord, bool) {
	candidates := appendNonEmpty(nil, strings.TrimSpace(svc.ModelName), strings.TrimSpace(svc.Model))
	if len(candidates) == 0 {
		return nil, false
	}
	engine := cmp.Or(strings.TrimSpace(svc.Family), strings.TrimSpace(svc.EngineName), strings.TrimSpace(svc.Adapter))
	wantEngine := core.NormalizeEvidenceEngineKey(engine)
	if s.modelEvidence == nil && s.service != nil {
		s.ensureModelEvidenceLoaded()
	}
	for _, model := range candidates {
		summary, ok := s.modelEvidenceFor(model)
		if !ok {
			continue
		}
		return matchModelEvidenceSpeed(summary, wantEngine)
	}
	return nil, false
}

func (s *viewState) renderModelEvidenceInline(c *ui.Context, m core.ModelAsset) bool {
	t := tokens(c)
	summary, ok := s.modelEvidenceFor(m.Name)
	if !ok || summary.Best == nil {
		return false
	}
	best := summary.Best
	bestLabel := trf(c, "models.evidence.best", "engine", best.Engine, "tps", fmt.Sprintf("%.1f", best.TokensPerSecond))
	fullLabel := bestLabel
	if len(summary.ByEngine) > 1 {
		second := summary.ByEngine[1]
		fullLabel = trf(c, "models.evidence.best_compare",
			"engine", best.Engine, "tps", fmt.Sprintf("%.1f", best.TokensPerSecond),
			"otherEngine", second.Engine, "otherTps", fmt.Sprintf("%.1f", second.TokensPerSecond))
	}
	fullBreakdown := fullLabel
	if len(summary.ByEngine) > 2 {
		parts := make([]string, 0, len(summary.ByEngine))
		for _, rec := range summary.ByEngine {
			parts = append(parts, fmt.Sprintf("%s %.1f tok/s", rec.Engine, rec.TokensPerSecond))
		}
		fullBreakdown = strings.Join(parts, ", ")
	}
	host := ui.Box(c).FillWidth().MinWidth(0)
	narrow := compactForWidth(c, containerWidth(c, host, 0), 360)
	displayLabel := fullLabel
	if narrow && len(summary.ByEngine) > 1 {
		displayLabel = fmt.Sprintf("%s +%d", bestLabel, len(summary.ByEngine)-1)
	}
	scale := stateScale(c, stateSuccess)
	fontSize := max(float32(11), t.Type.ShellLabel)
	ariaLabel := trf(c, "models.evidence.open_report_label", "model", modelLabel(m)) + " · " + fullBreakdown
	host.Children(func() {
		btn := components.Button(c, "", components.ButtonGhost).MaxWidthPercent(100).MinWidth(0).MinHeight(22).
			Padding(2, t.Density.Row).Radius(t.Radius.Full).AlignSelf(ui.Start).Label(ariaLabel)
		bg := scale.SubtleBg
		if best.ReportRef != "" && !btn.IsDisabled() {
			switch {
			case btn.Pressed():
				bg = scale.SubtleBg.Mix(scale.Solid, .22)
			case btn.Hovered():
				bg = scale.SubtleBg.Mix(scale.Solid, .12)
			}
		}
		btn.Background(bg).TextColor(scale.Fg)
		if c.Preferences().HighContrast {
			btn.Border(1, scale.Border)
		}
		var txtEl ui.Element
		btn.Children(func() {
			txtEl = truncTextNoFocus(c, displayLabel, fontSize, 500, scale.Fg, true).MaxWidthPercent(100)
		})
		tooltipOnParentIfCut(c, btn, txtEl, displayLabel, fullBreakdown, fontSize)
		if best.ReportRef != "" && btn.Clicked() {
			s.openReport(best.ReportRef)
		}
	})
	return true
}

func serviceMemoryDisplay(c *ui.Context, state core.EngineState) string {
	gb, measured, known := core.ServiceMemoryUsage(state)
	if !known {
		return "—"
	}
	return trf(c, pick(measured, "services.card.metric.memory_measured", "services.card.metric.memory_estimated"), "gb", fmt.Sprintf("%.1f", gb))
}

func exclusivityBadge(c *ui.Context, status string) {
	switch strings.TrimSpace(status) {
	case core.ExclusivityExclusive:
		inlineBadge(c, tr(c, "reports.exclusivity.exclusive"), stateSuccess, badgeOptions{Size: sizeSM})
	case core.ExclusivityExternal:
		inlineBadge(c, tr(c, "reports.exclusivity.external"), stateWarning, badgeOptions{Size: sizeSM})
	}
}

func fetchRemoteReportExclusivity(svc *core.Service, nodeID, reportID string) string {
	if svc == nil {
		return core.ExclusivityUnknown
	}
	if meta, err := svc.RemoteReportMetadata(nodeID, reportID); err == nil {
		if excl := strings.TrimSpace(meta.Exclusivity); excl != "" {
			return excl
		}
	}
	return core.ExclusivityUnknown
}

func (s *viewState) remoteReportExclusivity(ref, nodeID, reportID string) string {
	for _, rep := range s.reportSummaries() {
		if rep.ReportRef == ref && strings.TrimSpace(rep.Exclusivity) != "" {
			return rep.Exclusivity
		}
	}
	if cached, ok := s.nodes.remoteReportExclusivities[ref]; ok {
		return cached
	}
	if s.service == nil {
		return core.ExclusivityUnknown
	}
	if s.win == nil && s.updateWindow == nil {
		status := fetchRemoteReportExclusivity(s.service, nodeID, reportID)
		setMap(&s.nodes.remoteReportExclusivities, ref, status)
		return status
	}
	if !s.nodes.remoteReportExclLoading[ref] && (s.ctx == nil || s.ctx.Err() == nil) {
		svc := s.service
		setMap(&s.nodes.remoteReportExclLoading, ref, true)
		go func() {
			status := fetchRemoteReportExclusivity(svc, nodeID, reportID)
			s.updateViewIfActive(func() {
				delete(s.nodes.remoteReportExclLoading, ref)
				setMap(&s.nodes.remoteReportExclusivities, ref, status)
			})
		}()
	}
	return core.ExclusivityUnknown
}

func (s *viewState) reportExclusivity(ref string) string {
	ref = strings.TrimSpace(ref)
	if nodeID, reportID, remote := remoteReportReferenceParts(ref); remote {
		return s.remoteReportExclusivity(ref, nodeID, reportID)
	}
	if ref == "" {
		return core.ExclusivityUnknown
	}
	keys := []string{ref}
	if base := filepath.Base(ref); base != "" && base != "." && base != "/" {
		keys = append(keys, base)
	}
	for _, k := range keys {
		if status := strings.TrimSpace(s.reportExclusivities[k]); status != "" {
			return status
		}
	}
	return core.ExclusivityUnknown
}

func displayEngineUpdateVersion(eng core.EngineAsset, rawLatest string) string {
	trimmed := strings.TrimSpace(rawLatest)
	if trimmed == "" {
		return ""
	}
	return cmp.Or(core.EngineDisplayVersion(core.EngineAsset{
		Name: eng.Name, Family: eng.Family, Distribution: eng.Distribution, Backend: eng.Backend, Version: trimmed,
	}), trimmed)
}

func (s *viewState) renderEngineUpdateBadge(c *ui.Context, eng core.EngineAsset) {
	upd, ok := s.activeEngineUpdateMap()[eng.Name]
	rawLatest := strings.TrimSpace(upd.LatestVersion)
	if !ok || !upd.HasUpdate || upd.LatestInstalled || rawLatest == "" {
		return
	}
	t := tokens(c)
	dispLatest := displayEngineUpdateVersion(eng, rawLatest)
	availLabel := trf(c, "models.engine.update_available", "version", dispLatest)
	sampleAvail := trf(c, "models.engine.update_available", "version", "v0.0.00")
	updatingLabel := tr(c, "models.engine.action.updating")
	minW := dotBadgeMinWidth(c, c.Theme().Rem(.86), 2*t.Density.Row+2, availLabel, sampleAvail, updatingLabel)
	ui.Box(c.Key("eng-update-badge-" + eng.Name)).Shrink(0).AlignSelf(ui.Center).Transition(collapseTransition(c)).Children(func() {
		if s.activeEngineUpdateTaskActive(eng, upd) {
			inlineBadge(c, updatingLabel, stateActive, badgeOptions{Size: sizeSM, Live: true}).MinWidth(minW)
			return
		}
		badge := inlineBadge(c, availLabel, stateInfo, badgeOptions{Size: sizeSM}).MinWidth(minW)
		if dispLatest != rawLatest {
			studioTooltipVisual(c, badge, rawLatest)
		}
	})
}

func (s *viewState) renderEngineUpdateAction(c *ui.Context, eng core.EngineAsset) {
	upd, ok := s.activeEngineUpdateMap()[eng.Name]
	if !ok || !upd.HasUpdate || upd.LatestInstalled || strings.TrimSpace(upd.LatestVersion) == "" {
		return
	}
	updateLabel := trf(c, "models.engine.action.update_label", "name", eng.Name)
	targetLabel := updateLabel
	if target := strings.TrimSpace(upd.LatestVersion); target != "" {
		targetLabel = trf(c, "models.engine.action.update_to_label", "name", eng.Name, "version", target)
	}
	if s.activeEngineUpdateTaskActive(eng, upd) {
		ui.Box(c).Label(tr(c, "models.engine.action.updating")).Children(func() {
			outlineIconButton(c, remixicon.CircleArrowUp, tr(c, "models.engine.action.updating")).
				Label(updateLabel).Description(targetLabel).Disabled(true)
		})
		return
	}
	if upd.CanOneClickUpdate() {
		ui.Box(c).Label(tr(c, "models.engine.action.one_click_update")).Children(func() {
			primaryIconButton(c, remixicon.CircleArrowUp, tr(c, "models.engine.action.one_click_update")).
				Label(updateLabel).Description(targetLabel).Disabled(s.busy || !s.activeNodeOnline()).
				OnClick(func() { s.updateActiveEngine(eng, upd) })
		})
		return
	}
	isHintCmd := strings.TrimSpace(upd.HintCommand) != ""
	updateIcon := pick(isHintCmd, remixicon.Copy, remixicon.CircleArrowUp)
	tooltipText := tr(c, pick(isHintCmd, "models.engine.action.copy_update_cmd", "models.engine.action.update"))
	ui.Box(c).Label(tooltipText).Children(func() {
		outlineIconButton(c, updateIcon, tooltipText).
			Label(updateLabel).Description(targetLabel).Disabled(s.busy || !s.activeNodeOnline()).OnClick(func() {
			if isHintCmd {
				s.copyDownloadText(c, tr(c, "downloads.copy_subject.install_cmd"), upd.HintCommand)
				return
			}
			if upd.Source == "remote" && strings.TrimSpace(upd.ReleaseID) == "" && strings.TrimSpace(upd.ReleaseURL) != "" {
				s.openDownloadURL(c, eng.Name, upd.ReleaseURL)
				return
			}
			if s.remoteView() {
				st := s.remoteEngineUI()
				if strings.TrimSpace(upd.ReleaseID) != "" {
					st.selectedRelease[upd.Family] = upd.ReleaseID
				}
				delete(st.selectedBuild, upd.Family)
				s.nodes.remoteEngineUpgradeExplicit = true
				s.nodes.remoteEngineUpgradePath = pick(eng.Deletable, eng.Path, "")
				s.nodes.remoteEngineDetails = upd.Family
				return
			}
			s.triggerEngineUpdate(eng, upd)
		})
	})
}

func pickUpdateCatalogRelease(upd core.EngineUpdateInfo, preferred, all []core.EngineRelease) (core.EngineRelease, bool) {
	wantID := strings.TrimSpace(upd.ReleaseID)
	wantVer := cmp.Or(strings.TrimSpace(upd.ReleaseVersion), strings.TrimSpace(upd.LatestVersion))
	for _, list := range [][]core.EngineRelease{preferred, all} {
		if wantID != "" {
			for _, rel := range list {
				if rel.ID == wantID {
					return rel, true
				}
			}
		}
		if wantVer != "" {
			for _, rel := range list {
				if strings.EqualFold(strings.TrimSpace(rel.Version), wantVer) {
					return rel, true
				}
			}
		}
	}
	return core.EngineRelease{}, false
}

func (s *viewState) triggerEngineUpdate(eng core.EngineAsset, upd core.EngineUpdateInfo) {
	familyID := strings.TrimSpace(eng.Family)
	if familyID == "" {
		lower := strings.ToLower(eng.Name)
		for _, pair := range [][2]string{{"polystrata", "polystrata"}, {"llama", "llama-cpp"}, {"omlx", "omlx"}, {"mlx", "mlx-lm"}, {"vllm", "vllm"}} {
			if strings.Contains(lower, pair[0]) {
				familyID = pair[1]
				break
			}
		}
	}
	fam, ok := s.engineCatalogRegistry().FamilyByID(familyID)
	if !ok {
		s.openLocalEngineWizard(familyID)
		return
	}
	st, hostPlatform := s.ensureDownloadsUI(), s.downloadsHostPlatform()
	hostReleases := fam.ReleasesForPlatform(hostPlatform, false)
	if len(hostReleases) == 0 {
		hostReleases = fam.Releases
	}
	if len(hostReleases) == 0 {
		s.openLocalEngineWizard(familyID)
		return
	}
	rel, matched := pickUpdateCatalogRelease(upd, hostReleases, fam.Releases)
	if !matched {
		rel = resolveEngineRelease(st.selectedRelease[fam.ID], hostReleases)
	}
	if rel.Channel != core.ReleaseStable && rel.Channel != core.ReleaseLatest {
		st.drawerStableOnly = false
	}
	st.selectedRelease[fam.ID], st.selectedBuild[fam.ID] = rel.ID, ""
	build := pickEngineBuildForPlatform(st, fam.ID, rel, hostPlatform)
	st.openEngineDrawer(fam.ID, rel.ID, build.Platform, build.ID)
}
