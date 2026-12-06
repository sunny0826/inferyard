package pages

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/dots"
	"inferyard/studio/internal/icons/remixicon"
	"inferyard/studio/internal/inferyard"
)

func sidebarQueueLeading(c *ui.Context, running bool) {
	col := stateColor(c, stateActive)
	if running {
		dotMatrix(c, dotMatrixOptions{
			Key: "sidebar-queue-equalizer", Pattern: dots.PatternEqualizer, Lattice: dots.LatticeRounded,
			Size: 15, Grid: 5, Color: col, Decorative: true,
		})
		return
	}
	components.Icon(c, remixicon.Activity).Size(15, 15).TextColor(col).Role(ui.RoleNone)
}

func queueTaskIndicator(c *ui.Context, running bool) {
	ui.Box(c).Size(12, 12).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		if running {
			dotLoader(c, dots.PatternOrbit, 12, stateColor(c, stateActive), "")
			return
		}
		staticStatusDot(c, stateColor(c, stateNeutral))
	})
}

func (s *viewState) sidebarRemoteServiceRow(c *ui.Context) {
	running := 0
	for _, service := range s.activeNode().Services {
		if service.State == "running" || service.State == "starting" {
			running++
		}
	}
	label, kind, badgeText, dot := tr(c, "sidebar.status.service_idle"), stateNeutral, "", false
	if running > 0 {
		label, kind, dot = trf(c, "sidebar.status.services_running_count", "count", running), stateSuccess, running == 1
		if running > 1 {
			badgeText = fmt.Sprintf("%d", running)
		}
	}
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-remote-engine-status", label: label, ariaLabel: label,
		badgeText: badgeText, dot: dot, kind: kind, progress: -1,
		onClick: func() { s.navigateTo("services", "") },
		leading: func() { components.Icon(c, remixicon.Server).Size(15, 15).TextColor(stateColor(c, kind)).Role(ui.RoleNone) },
	})
}

func (s *viewState) sidebarRemoteQueueRow(c *ui.Context) { s.sidebarQueueRowFor(c, true) }

func (s *viewState) remoteModelDrawer(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	entry, ok := core.CatalogEntryByID(s.nodes.remoteModelDetails)
	open := ok && entry.Kind == core.CatalogModel
	title := modelCatalogTitle(entry)
	s.renderCatalogModelDrawer(c, &open, catalogModelDrawerOpts{
		drawerKey:    "remote-model-detail-drawer",
		scrollKey:    "remote-model-drawer-scroll",
		entry:        entry,
		source:       &s.nodes.remoteModelSource,
		hostPlatform: nodeTargetPlatform(node),
		isRemote:     true,
		copyURL:      func(u string) { s.copyNodeText(c, u) },
		copySHA:      func(sha string) { s.copyNodeText(c, sha) },
		renderCTA: func(activeURL string) {
			if entry.Platform == "any" || entry.Platform == nodeTargetPlatform(node) {
				if primaryButton(c, tr(c, "nodes.lib.download_to_node")).
					Disabled(!node.Online || s.busy || remoteCatalogModelInstalled(assets, entry) || remoteDownloadInFlight(node, title, activeURL)).Clicked() {
					s.requestNodeDownload(node, remoteCatalogModelRequest(entry, s.nodes.remoteModelSource), nil)
				}
			}
		},
	})
	if !open {
		s.nodes.remoteModelDetails = ""
	}
}

func (s *viewState) remoteEngineDrawer(c *ui.Context, node core.NodeSnapshot) {
	label := tr(c, "downloads.engine_drawer.title")
	var family core.EngineFamilyCatalog
	if s.nodes.remoteEngineDetails != "" {
		for _, candidate := range s.remoteEngineFamilies(node) {
			if candidate.ID == s.nodes.remoteEngineDetails {
				family = candidate
				break
			}
		}
	}
	open := family.ID != ""
	drawer(c.Key("remote-engine-detail-drawer"), &open, drawerOptions{
		Label: label, Title: family.Name, Width: c.Theme().Space(145),
	}, func(ui.Element) {
		t := tokens(c)
		st := s.remoteEngineUI()
		platform := nodeTargetPlatform(node)
		hasStable, hasNonStable := engineChannelMix(family.Releases)
		releases := filterEngineReleases(family.Releases, st.drawerStableOnly)
		release := resolveEngineReleaseForInstall(st.selectedRelease[family.ID], releases, platform)
		build := pickEngineBuildForPlatformPref(st, family.ID, release, platform, nodePrefersCUDA(node))
		installable := remoteEngineBuildInstallable(build, platform)
		drawerScrollScaffold(c, "remote-engine-drawer-scroll", func() {
			if family.Description != "" {
				ui.Text(c, family.Description).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
			}
			s.engineDrawerConfigSection(c, st, family, releases, release, []string{platform},
				platform, release.BuildsForPlatform(platform), build, platform, hasStable && hasNonStable)
			s.engineDrawerArtifactsSection(c, build)
			s.engineDrawerInstructionsBlock(c, strings.TrimSpace(build.Note), remoteEngineInstallCommand(node, build, platform))
		}, func() {
			if button(c, tr(c, "common.close")).Clicked() {
				open = false
			}
			ui.Box(c).Grow(1)
			if installable {
				req, targetName, isUpgrade := remoteEngineRequestForTarget(node, family, release, build, s.nodes.remoteEngineUpgradeExplicit, s.nodes.remoteEngineUpgradePath)
				exactInstalled := remoteEngineExactBuildInstalled(node, family, release, build)
				if primaryButton(c, remoteEngineActionLabel(c, isUpgrade)).
					Disabled(!node.Online || s.busy || exactInstalled || remoteDownloadInFlight(node, req.Title, req.SourceURL)).Clicked() {
					s.requestNodeDownloadWithTarget(node, req, targetName, nil)
				}
			}
		})
	})
	if !open {
		s.nodes.remoteEngineDetails = ""
		s.nodes.remoteEngineUpgradeExplicit = false
		s.nodes.remoteEngineUpgradePath = ""
	}
}

func remoteModelSourceControl(c *ui.Context, label string, source *string) {
	modelSourceSegmented(c, label, source, remoteDownloadSourceLabel(core.DownloadSourceModelScope), nil)
}

func (s *viewState) remoteEngineUI() *downloadsUIState {
	st := &s.nodes.remoteEngineSelection
	if st.selectedRelease == nil {
		st.selectedRelease = make(map[string]string)
		st.selectedBuild = make(map[string]string)
		st.selectedPlatform = make(map[string]string)
	}
	return st
}

func remoteNodeHasActiveJob(node core.NodeSnapshot) bool {
	for _, job := range node.Jobs {
		if !terminal(job.Task.State) {
			return true
		}
	}
	return false
}

func (s *viewState) openRemoteServiceLog(nodeID string, service core.EngineState) {
	s.nodes.logReqSeq++
	seq := s.nodes.logReqSeq
	s.nodes.logTitle = s.serviceModelTitle(nil, service)
	s.nodes.logText = tr(nil, "reports.list.loading")
	s.nodes.logOpen = true
	fetch := s.nodes.fetchRemoteServiceLogs
	if fetch == nil && s.service != nil {
		fetch = func(nodeID, serviceID string) (string, *core.ApiError) {
			return s.service.TargetServiceLogs(s.nodeContext(), nodeID, serviceID, 200)
		}
	}
	if fetch == nil {
		s.nodes.logText = core.Err("not_found").Message
		return
	}
	apply := func(logs string, err *core.ApiError) {
		if err != nil {
			s.nodes.logText = err.Message
			return
		}
		s.nodes.logText = logs
	}
	if s.preview != nil {
		apply(fetch(nodeID, service.ServiceID))
		return
	}
	go func() {
		logs, err := fetch(nodeID, service.ServiceID)
		s.updateView(func() {
			if s.nodes.logOpen && s.nodes.logReqSeq == seq && s.activeNodeID() == nodeID {
				apply(logs, err)
			}
		})
	}()
}
