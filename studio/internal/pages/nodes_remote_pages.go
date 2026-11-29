package pages

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/components"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/icons/reicon"
	"inferyard/studio/internal/inferyard"
)

func (s *viewState) remoteNodePage(c *ui.Context, page string) {
	switch page {
	case "services":
		s.remoteServicesView(c)
	case "library":
		s.libraryView(c)
	case "benchmarks":
		s.remoteBenchmarksView(c)
	}
}

func (s *viewState) remoteBenchmarksView(c *ui.Context) {
	t := tokens(c)
	node := s.activeNode()
	s.header(c, tr(c, "benchmarks.page.title"))
	s.remoteBenchmarkStartCard(c, node)
	if len(node.Jobs) == 0 {
		emptyGuideCard(c, emptyGuideOptions{Icon: reicon.Play, Title: tr(c, "nodes.remote.jobs_empty"), Surface: emptyCard})
		return
	}
	for _, job := range node.Jobs {
		task := job.Task
		applyMaterial(c, ui.Row(c.Key("remote-job-"+task.TaskId)).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
			Padding(t.Card.Padding), materialCard).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(t.Density.Tight).Children(func() {
				ui.Text(c, task.TaskId).Bold().FontFeatures("tnum").SingleLine()
				ui.Text(c, taskLabelFor(contextLocale(c), task)).FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
			})
			if job.Progress != nil {
				ui.Text(c, fmt.Sprintf("%d / %d", job.Progress.Done, valueOrZero(job.Progress.Total))).FontFeatures("tnum").Shrink(0)
			}
			if !terminal(task.State) && node.Online {
				if dangerIconButton(c, reicon.Square, tr(c, "nodes.remote.cancel_job")).Clicked() {
					s.cancelRemoteBenchmark(node.Record.NodeID, task.TaskId)
				}
			}
		})
	}
}

func valueOrZero(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func (s *viewState) cancelRemoteBenchmark(nodeID, jobID string) {
	s.workAs("cancel-remote-job", func() (string, *core.ApiError) {
		_, err := s.service.CancelNodeBenchmark(s.nodeContext(), nodeID, jobID)
		if err != nil {
			return "", err
		}
		s.updateView(s.syncNodeState)
		return "", nil
	})
}

func (s *viewState) sidebarRemoteServiceRow(c *ui.Context) {
	node := s.activeNode()
	running := 0
	for _, service := range node.Services {
		if service.State == "running" || service.State == "starting" {
			running++
		}
	}
	label := tr(c, "sidebar.status.service_idle")
	kind := stateNeutral
	badgeText := ""
	dot := false
	if running > 0 {
		label = trf(c, "sidebar.status.services_running_count", "count", running)
		kind = stateSuccess
		dot = running == 1
		if running > 1 {
			badgeText = fmt.Sprintf("%d", running)
		}
	}
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-remote-engine-status", label: label, ariaLabel: label,
		badgeText: badgeText, dot: dot, kind: kind, progress: -1,
		onClick: func() { s.navigateTo("services", "") },
		leading: func() {
			components.Icon(c, reicon.Server).Size(15, 15).TextColor(stateColor(c, kind)).Role(ui.RoleNone)
		},
	})
}

func (s *viewState) sidebarRemoteQueueRow(c *ui.Context) {
	node := s.activeNode()
	var running, waiting int
	var activeJobs []core.RemoteNodeJob
	for _, job := range node.Jobs {
		if terminal(job.Task.State) {
			continue
		}
		activeJobs = append(activeJobs, job)
		if job.Task.Queued || job.Task.State == "queued" {
			waiting++
		} else {
			running++
		}
	}
	if len(activeJobs) == 0 {
		return
	}
	label := tr(c, "sidebar.status.queue_preparing")
	if len(activeJobs) > 0 {
		if waiting > 0 {
			label = trf(c, "sidebar.status.queue_running_waiting", "running", running, "waiting", waiting)
		} else {
			label = trf(c, "sidebar.status.queue_running", "running", running)
		}
	}
	s.sidebarStatusRow(c, sidebarStatusSpec{
		key: "sidebar-remote-queue-status", label: label, ariaLabel: label,
		badgeText: fmt.Sprintf("%d", len(activeJobs)), kind: stateActive, progress: -1,
		leading: func() {
			components.Icon(c, reicon.Activity).Size(15, 15).TextColor(stateColor(c, stateActive)).Role(ui.RoleNone)
		},
		open: &s.sidebarQueueOpen,
		pop: func(close func()) {
			t := tokens(c)
			ui.Column(c).FillWidth().Gap(t.Density.Row).Children(func() {
				ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
					heading(c, tr(c, "shell.header.task_queue"), 3).Grow(1).MinWidth(0)
					inlineBadge(c, label, stateActive, badgeOptions{Size: sizeSM})
				})
				for _, job := range activeJobs {
					dotKind := stateActive
					if job.Task.Queued || job.Task.State == "queued" {
						dotKind = stateNeutral
					}
					applyMaterial(c, ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(t.Density.Row).
						Padding(t.Density.Inset, t.Density.Row), materialSunken).Children(func() {
						ui.Box(c).Size(6, 6).Radius(t.Radius.Full).Shrink(0).Background(stateColor(c, dotKind))
						ui.Text(c, job.Task.TaskId+" · "+taskLabelFor(contextLocale(c), job.Task)).FontSize(t.Type.Caption).TextColor(t.Color.FgPrimary).Grow(1).MinWidth(0).SingleLine()
					})
				}
				outlineButton(c, tr(c, "sidebar.status.open_benchmarks")).AlignSelf(ui.Start).OnClick(func() {
					s.navigateTo("benchmarks", "")
					close()
				})
			})
		},
	})
}

func (s *viewState) remoteModelDrawer(c *ui.Context, node core.NodeSnapshot, assets inferyard.AssetScan) {
	entry, ok := core.CatalogEntryByID(s.nodes.remoteModelDetails)
	open := ok && entry.Kind == core.CatalogModel
	title := modelCatalogTitle(entry)
	drawer(c.Key("remote-model-detail-drawer"), &open, drawerOptions{
		Label: tr(c, "downloads.model_drawer.title"), Title: title, Width: c.Theme().Space(145),
	}, func(ui.Element) {
		t := tokens(c)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				if entry.MirrorURL != "" {
					remoteModelSourceControl(c, tr(c, "downloads.model_drawer.source_label"), &s.nodes.remoteModelSource)
				}
				ui.Column(c).FillWidth().Gap(t.Density.Tight).Children(func() {
					keyValueRow(c, tr(c, "downloads.model_drawer.field.format"), core.ModelFormatLabel(modelCatalogFormat(entry)), false)
					keyValueRow(c, tr(c, "downloads.model_drawer.field.engines"), modelCatalogEngineLabel(entry), false)
					keyValueRow(c, tr(c, "downloads.model_drawer.field.platform"), core.PlatformLabel(entry.Platform), false)
					if entry.Bytes > 0 {
						keyValueRow(c, tr(c, "downloads.model_drawer.field.file_size"), catalogHumanSize(entry.Bytes), true)
					}
					version := entry.Revision
					if version == "" || (entry.MirrorURL != "" && s.nodes.remoteModelSource == core.DownloadSourceModelScope) {
						version = tr(c, "downloads.model_drawer.auto_resolve")
					}
					keyValueRow(c, tr(c, "downloads.model_drawer.field.version"), version, false)
				})
				heading(c, tr(c, "downloads.engine_drawer.section.urls"), 3)
				activeURL, label := modelCatalogSource(entry, s.nodes.remoteModelSource)
				applyMaterial(c, ui.Column(c).FillWidth().Gap(t.Density.Tight).Padding(t.Density.Inset), materialInset).Children(func() {
					ui.Text(c, label).Bold()
					ui.Text(c, activeURL).Selectable().FontSize(t.Type.Caption)
					if activeURL == entry.URL && entry.SHA256 != "" {
						ui.Text(c, trf(c, "downloads.engine_drawer.sha256_value", "sha256", entry.SHA256)).
							Selectable().FontSize(t.Type.Caption).TextColor(t.Color.FgSecondary)
					}
					studioTooltipGroup(c, ui.Row(c).Wrap().AlignItems(ui.Center).Gap(t.Density.Tight), func() {
						outlineIconButton(c, reicon.Copy, tr(c, "downloads.action.copy_url")).
							Label(trf(c, "downloads.model_drawer.copy_url_label", "id", entry.ID)).OnClick(func() {
							s.copyNodeText(c, activeURL)
						})
						if activeURL == entry.URL && entry.SHA256 != "" {
							outlineIconButton(c, reicon.Copy, tr(c, "downloads.action.copy_sha256")).
								Label(trf(c, "downloads.model_drawer.copy_sha256_label", "id", entry.ID)).OnClick(func() {
								s.copyNodeText(c, entry.SHA256)
							})
						}
						outlineIconButton(c, reicon.ExternalLink, tr(c, "downloads.action.open_link")).
							Label(trf(c, "downloads.model_drawer.open_link_label", "id", entry.ID)).OnClick(func() {
							s.openDownloadURL(c, title, activeURL)
						})
					})
				})
			})
		})
		activeURL, _ := modelCatalogSource(entry, s.nodes.remoteModelSource)
		ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
		ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
			if repoURL := modelCatalogRepoURL(activeURL); repoURL != "" && repoURL != activeURL {
				outlineButton(c, tr(c, "downloads.model_drawer.open_repo")).OnClick(func() {
					s.openDownloadURL(c, title, repoURL)
				})
			}
			if button(c, tr(c, "common.close")).Clicked() {
				open = false
			}
			ui.Box(c).Grow(1)
			if primaryButton(c, tr(c, "nodes.lib.download_to_node")).
				Disabled(!node.Online || s.busy || remoteCatalogModelInstalled(assets, entry) || remoteDownloadInFlight(node, title, activeURL)).Clicked() {
				s.requestNodeDownload(node, remoteCatalogModelRequest(entry, s.nodes.remoteModelSource), nil)
			}
		})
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
		release := resolveEngineReleaseForInstall(st.selectedRelease[family.ID], family.Releases, platform)
		build := pickEngineBuildForPlatform(st, family.ID, release, platform)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Gap(t.Density.CardGap).Children(func() {
				if family.Description != "" {
					ui.Text(c, family.Description).FontSize(t.Type.Body).TextColor(t.Color.FgSecondary)
				}
				s.engineDrawerConfigSection(c, st, family, family.Releases, release, []string{platform},
					platform, release.BuildsForPlatform(platform), build, platform, false)
				s.engineDrawerArtifactsSection(c, build)
			})
		})
		req, targetName, isUpgrade := remoteEngineRequestForTarget(node, family, release, build, s.nodes.remoteEngineUpgradeExplicit, s.nodes.remoteEngineUpgradePath)
		exactInstalled := remoteEngineExactBuildInstalled(node, family, release, build)
		action := remoteEngineActionLabel(c, isUpgrade)
		remoteLibraryDrawerFooter(c, &open, action,
			!node.Online || s.busy || exactInstalled || !remoteEngineBuildInstallable(build, platform) || remoteDownloadInFlight(node, req.Title, req.SourceURL),
			func() { s.requestNodeDownloadWithTarget(node, req, targetName, nil) })
	})
	if !open {
		s.nodes.remoteEngineDetails = ""
		s.nodes.remoteEngineUpgradeExplicit = false
		s.nodes.remoteEngineUpgradePath = ""
	}
}

func remoteLibraryDrawerFooter(c *ui.Context, open *bool, label string, disabled bool, action func()) {
	t := tokens(c)
	ui.Box(c).FillWidth().Height(1).Shrink(0).Background(t.Color.BorderSubtle)
	ui.Row(c).FillWidth().Wrap().AlignItems(ui.Center).Gap(t.Density.Row).Children(func() {
		if button(c, tr(c, "common.close")).Clicked() {
			*open = false
		}
		ui.Box(c).Grow(1)
		if primaryButton(c, label).Disabled(disabled).Clicked() {
			action()
		}
	})
}

func remoteModelSourceControl(c *ui.Context, label string, source *string) {
	segmentedControl(c, label, source, []components.NativeSelectOption[string]{
		{Value: core.DownloadSourceHuggingFace, Label: remoteDownloadSourceLabel(core.DownloadSourceHuggingFace)},
		{Value: core.DownloadSourceModelScope, Label: remoteDownloadSourceLabel(core.DownloadSourceModelScope)},
	})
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
