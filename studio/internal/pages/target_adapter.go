package pages

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (s *viewState) activeNodeID() string {
	if s.remoteView() {
		return s.nodes.activeID
	}
	return core.LocalNodeID
}

func (s *viewState) activeNodeOnline() bool {
	if !s.remoteView() {
		return true
	}
	return s.activeNode().Online
}

func (s *viewState) activeRegistry() core.Registry {
	if !s.remoteView() {
		return s.registry
	}
	return core.ProjectNodeRegistry(s.activeNode())
}

func (s *viewState) activeDevice() core.DeviceResponse {
	if !s.remoteView() {
		return s.device
	}
	return s.activeNode().DeviceSnapshot
}

func (s *viewState) activeTargetPlatform() string {
	if !s.remoteView() {
		return core.CurrentPlatform()
	}
	return nodeTargetPlatform(s.activeNode())
}

func (s *viewState) activeStarterRecommendation() core.StarterRecommendation {
	if !s.remoteView() {
		return s.starterRecommendation()
	}
	rec, _ := core.ParseStarterRecommendation(s.activeDevice().Snapshot)
	return rec
}

func (s *viewState) activeEngineUpdatesStatus() core.EngineUpdatesStatus {
	if !s.remoteView() {
		return s.engineUpdateStatus
	}
	nodeID := s.activeNodeID()
	if s.service != nil {
		return s.service.NodeEngineUpdates(nodeID)
	}
	if s.nodes.engineUpdates != nil {
		if st, ok := s.nodes.engineUpdates[nodeID]; ok {
			return st
		}
	}
	return core.EngineUpdatesStatus{State: core.EngineUpdateCheckIdle, Updates: map[string]core.EngineUpdateInfo{}}
}

func (s *viewState) activeEngineUpdateMap() map[string]core.EngineUpdateInfo {
	if !s.remoteView() {
		return s.engineUpdates
	}
	return s.activeEngineUpdatesStatus().Updates
}

func (s *viewState) activeEngineUpdateChecking() bool {
	if !s.remoteView() {
		return s.engineUpdateChecking()
	}
	nodeID := s.activeNodeID()
	if s.nodes.engineUpdatesChecking != nil && s.nodes.engineUpdatesChecking[nodeID] {
		return true
	}
	return s.activeEngineUpdatesStatus().State == core.EngineUpdateCheckChecking
}

func (s *viewState) activeDownloads() []core.RemoteDownloadTask {
	if s.remoteView() {
		node := s.activeNode()
		return visibleRemoteDownloads(node.Downloads, s.nodes.engineUpdateTargets[node.Record.NodeID])
	}
	if len(s.downloads) == 0 {
		return nil
	}
	out := make([]core.RemoteDownloadTask, 0, len(s.downloads))
	for _, dl := range s.downloads {
		if s.isDownloadDismissed(dl) {
			continue
		}
		title := dl.DisplayName
		if title == "" {
			title = dl.OutName
		}
		var total int64
		if dl.TotalBytes != nil {
			total = *dl.TotalBytes
		}
		var speed float64
		if dl.BytesPerSecond != nil {
			speed = *dl.BytesPerSecond
		}
		out = append(out, core.RemoteDownloadTask{
			TaskID:          dl.TaskId,
			Kind:            dl.Kind,
			Title:           title,
			Source:          dl.ModelSource,
			SourceURL:       dl.SourceUrl,
			State:           dl.State,
			DownloadedBytes: dl.DownloadedBytes,
			TotalBytes:      total,
			BytesPerSecond:  speed,
			Percent:         dl.Percent,
			StartedAt:       dl.StartedAt,
			FinishedAt:      dl.FinishedAt,
		})
	}
	return out
}

func (s *viewState) renderActiveDownloadsCard(c *ui.Context) {
	downloads := s.activeDownloads()
	if s.remoteView() {
		node := s.activeNode()
		collapseReveal(c, "active-downloads-card-"+node.Record.NodeID, len(downloads) > 0, 0, func() {
			s.renderRemoteDownloadsCard(c, node, downloads)
		})
		return
	}
	collapseReveal(c, "active-downloads-card-local", len(downloads) > 0, 0, func() {
		t := tokens(c)
		applyMaterial(c, ui.Column(c.Key("library-downloads-card")).FillWidth().Gap(t.Density.Row).Padding(14, t.Card.PaddingX), materialCard).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Tight).Children(func() {
				ui.Text(c, tr(c, "downloads.section.tasks")).Bold().FontSize(t.Type.Section).TextColor(t.Color.FgPrimary).SingleLine()
				inlineBadge(c, strconv.Itoa(len(downloads)), stateNeutral, badgeOptions{Style: badgeSoft, Size: sizeSM})
			})
			cardDivider(c)
			ui.Column(c).FillWidth().Children(func() {
				s.downloadsView(c)
			})
		})
	})
}

func (s *viewState) renderActiveLibraryDrawers(c *ui.Context) {
	if s.remoteView() {
		node := s.activeNode()
		s.remoteModelDrawer(c, node, nodeAssetScan(node))
		s.remoteEngineDrawer(c, node)
		return
	}
	s.standaloneDrawer(c)
	s.standaloneStopDialog(c)
	s.downloadsEngineDrawer(c)
	s.downloadsModelDrawer(c)
}

func (s *viewState) activeEngineUpdateTaskActive(eng core.EngineAsset, upd core.EngineUpdateInfo) bool {
	if !s.remoteView() {
		return s.engineUpdateTaskActive(eng, upd)
	}
	node := s.activeNode()
	nodeID := node.Record.NodeID
	targets := s.nodes.engineUpdateTargets[nodeID]
	sameFamilyCount := 0
	if upd.Action == core.EngineUpdateActionVenv && strings.TrimSpace(eng.Family) != "" {
		for _, other := range s.activeRegistry().Engines {
			if strings.EqualFold(strings.TrimSpace(other.Family), strings.TrimSpace(eng.Family)) {
				sameFamilyCount++
			}
		}
	}
	for _, dl := range node.Downloads {
		if terminal(dl.State) || dl.Kind != "engine" {
			continue
		}
		if targets != nil {
			if owner, tracked := targets[dl.TaskID]; tracked {
				if owner == eng.Name {
					return true
				}
				continue
			}
		}
		if upd.DownloadURL != "" {
			if strings.EqualFold(dl.SourceURL, upd.DownloadURL) {
				return true
			}
			continue
		}
		if upd.Action == core.EngineUpdateActionVenv && sameFamilyCount > 1 {
			continue
		}
		wantTitle := strings.TrimSpace(upd.Family + " " + upd.LatestVersion)
		if wantTitle != "" && strings.EqualFold(strings.TrimSpace(dl.Title), wantTitle) {
			return true
		}
	}
	return false
}

func (s *viewState) checkActiveEngineUpdates() {
	if !s.remoteView() {
		s.checkEngineUpdatesAction()
		return
	}
	node := s.activeNode()
	nodeID := node.Record.NodeID
	if !node.Online || nodeID == "" {
		return
	}
	checkFn := s.nodes.checkEngineUpdatesFn
	if checkFn == nil && s.service != nil {
		checkFn = s.service.CheckNodeEngineUpdates
	}
	if checkFn == nil {
		return
	}
	if s.nodes.engineUpdatesChecking == nil {
		s.nodes.engineUpdatesChecking = map[string]bool{}
	}
	s.nodes.engineUpdatesChecking[nodeID] = true
	s.performRemoteAction("check-node-engine-updates", func() (string, *core.ApiError) {
		status, err := checkFn(s.nodeContext(), nodeID)
		s.updateView(func() {
			if s.nodes.engineUpdatesChecking != nil {
				delete(s.nodes.engineUpdatesChecking, nodeID)
			}
			if s.nodes.engineUpdates == nil {
				s.nodes.engineUpdates = map[string]core.EngineUpdatesStatus{}
			}
			s.nodes.engineUpdates[nodeID] = status
		})
		if err != nil {
			return "", err
		}
		if status.UpdatableCount > 0 {
			return l10n.TRf("models.engine.toast.check_found", "count", status.UpdatableCount), nil
		}
		return l10n.TR("models.engine.toast.check_up_to_date"), nil
	})
}

func (s *viewState) startRemoteEngineUpdateByName(node core.NodeSnapshot, engName string) {
	nodeID := node.Record.NodeID
	if !node.Online || nodeID == "" || strings.TrimSpace(engName) == "" {
		return
	}
	if s.nodes.updateEngineFn == nil && s.service != nil {
		req, err := s.service.BuildNodeEngineUpdateRequest(nodeID, engName)
		if err != nil {
			s.submissionFailed(err)
			return
		}
		s.requestNodeDownloadWithTarget(node, req, engName, nil)
		return
	}
	updateFn := s.nodes.updateEngineFn
	if updateFn == nil {
		return
	}
	s.performRemoteAction("update-node-engine", func() (string, *core.ApiError) {
		task, err := updateFn(s.nodeContext(), nodeID, engName)
		if err != nil {
			return "", err
		}
		s.updateView(func() {
			if task.TaskID != "" {
				if s.nodes.engineUpdateTargets == nil {
					s.nodes.engineUpdateTargets = map[string]map[string]string{}
				}
				if s.nodes.engineUpdateTargets[nodeID] == nil {
					s.nodes.engineUpdateTargets[nodeID] = map[string]string{}
				}
				s.nodes.engineUpdateTargets[nodeID][task.TaskID] = engName
			}
			s.syncNodeState()
		})
		return l10n.TRf("models.engine.toast.update_started", "name", engName), nil
	})
}

func (s *viewState) updateActiveEngine(eng core.EngineAsset, upd core.EngineUpdateInfo) {
	if !s.remoteView() {
		s.startOneClickEngineUpdate(eng, upd)
		return
	}
	s.startRemoteEngineUpdateByName(s.activeNode(), eng.Name)
}

func (s *viewState) resetTargetTransientSelections() {
	s.nodes.catalog, s.nodes.catalogNodeID = nil, ""
	s.nodes.remoteCustomURL = ""
	s.nodes.remoteModelDetails, s.nodes.remoteEngineDetails, s.nodes.remoteEngineUpgradePath = "", "", ""
	s.nodes.remoteEngineUpgradeExplicit = false
	s.nodes.remoteEngineSelection = downloadsUIState{}
	s.nodes.serviceFormOpen = false
	s.nodes.serviceModel, s.nodes.serviceEngine, s.nodes.serviceContext, s.nodes.servicePort = "", "", "", ""
	s.nodes.benchmarkFormOpen = false
	s.nodes.benchmarkConfigs = ""
	s.nodes.cleanNodeConfirm = false
	s.nodes.logOpen = false
	s.nodes.logReqSeq++
	s.cleanArtifactsConfirm = false
	s.serviceParams.open = false
	s.serviceUsage.open = false
	s.extCheckDialog = extConnCheckDialogState{}
	s.standalone.drawerOpen = false
	s.overviewHwExpanded = false
	s.pendingDeletePreset = nil
	s.pendingDestructive = destructiveRequest{}
	s.resumeSource = nil
	s.probeReuseSeq++
	s.probingReuse = false
	if s.sweep != nil {
		s.sweep.confirmServices = nil
	}
	if s.speed != nil && s.speed.current != nil && !s.speed.current.active() {
		s.speed.current = nil
	}
	s.closeOpenedReport()
	s.nodes.compareOpen = false
	s.benchFlowOpen = false
	s.detailID = ""
}

func sanitizeRemoteOutName(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func remoteEngineRequestForTarget(node core.NodeSnapshot, family core.EngineFamilyCatalog, release core.EngineRelease, build core.EnginePlatformBuild, explicitMode bool, explicitReplacePath string) (core.NodeDownloadStartRequest, string, bool) {
	req := remoteEngineRequest(node, family, release, build)
	reg := core.ProjectNodeRegistry(node)
	isNewer := func(installedVer string) bool {
		cmp, ok := core.CompareEngineVersions(installedVer, release.Version)
		return ok && cmp < 0
	}
	if explicitMode {
		explicit := strings.TrimSpace(explicitReplacePath)
		if explicit == "" {
			return req, "", false
		}
		for _, eng := range reg.Engines {
			if eng.Path == explicit && eng.Deletable && isNewer(eng.Version) {
				req.Upgrade = true
				req.ReplacePath = eng.Path
				return req, eng.Name, true
			}
		}
		return req, "", false
	}
	wantCUDA := strings.Contains(strings.ToLower(build.Variant), "cuda") || strings.Contains(strings.ToLower(build.Profile), "cuda")
	var matches []core.EngineAsset
	for _, eng := range reg.Engines {
		if !eng.Deletable || !strings.EqualFold(strings.TrimSpace(eng.Family), family.ID) {
			continue
		}
		if family.ID == "llama-cpp" {
			isCUDA := strings.Contains(strings.ToLower(eng.Distribution), "cuda")
			if wantCUDA != isCUDA {
				continue
			}
			engPrism := strings.Contains(strings.ToLower(eng.Version), "prism") || strings.Contains(strings.ToLower(eng.Distribution), "prism")
			relPrism := strings.Contains(strings.ToLower(release.Version), "prism") || strings.Contains(strings.ToLower(release.Distribution), "prism")
			if engPrism != relPrism {
				continue
			}
		}
		if !isNewer(eng.Version) {
			continue
		}
		matches = append(matches, eng)
	}
	if len(matches) == 1 {
		req.Upgrade = true
		req.ReplacePath = matches[0].Path
		return req, matches[0].Name, true
	}
	return req, "", false
}

func remoteEngineExactBuildInstalled(node core.NodeSnapshot, family core.EngineFamilyCatalog, release core.EngineRelease, build core.EnginePlatformBuild) bool {
	reg := core.ProjectNodeRegistry(node)
	wantCUDA := strings.Contains(strings.ToLower(build.Variant), "cuda") || strings.Contains(strings.ToLower(build.Profile), "cuda")
	for _, eng := range reg.Engines {
		if !strings.EqualFold(strings.TrimSpace(eng.Family), family.ID) {
			continue
		}
		if family.ID == "llama-cpp" {
			isCUDA := strings.Contains(strings.ToLower(eng.Distribution), "cuda")
			if wantCUDA != isCUDA {
				continue
			}
			engPrism := strings.Contains(strings.ToLower(eng.Version), "prism") || strings.Contains(strings.ToLower(eng.Distribution), "prism")
			relPrism := strings.Contains(strings.ToLower(release.Version), "prism") || strings.Contains(strings.ToLower(release.Distribution), "prism")
			if engPrism != relPrism {
				continue
			}
		}
		if cmp, ok := core.CompareEngineVersions(eng.Version, release.Version); ok && cmp == 0 {
			return true
		}
	}
	return false
}
