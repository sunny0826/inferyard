package pages

import (
	"cmp"
	"context"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

func New(ctx context.Context, service *core.Service, page string, hooks ...WindowHooks) func(core.Event) bool {
	ctx, cancel := context.WithCancel(ctx)
	title := "InferYard Studio"
	if paths := service.BoundPaths(); paths != nil {
		title = paths.WindowTitle
	}
	initTheme, initAccent, initFont, initLang := service.Theme(), service.Accent(), service.FontSize(), service.Language()
	initReason, initSource, initTray, initKeep := service.ReasoningMode(), service.DownloadSource(), service.MinimizeToTray(), service.EffectiveKeepServicesOnQuit()
	syncNativeTheme(initTheme)
	setActiveAccent(initAccent)
	setActiveFontSize(initFont)
	syncStartupNativeLocale(initLang)
	s := &viewState{
		ctx: ctx, service: service, selected: firstOpen(page, service.FirstRun()), windowTitle: title,
		denied: map[string]bool{}, speed: &speedWorkspace{context: inferyard.ContextSpeed64K},
		settingsViewState: settingsViewState{
			downloadSource: initSource, themeMode: initTheme, appliedThemeMode: initTheme,
			accentMode: initAccent, fontSizeMode: initFont, languageMode: initLang, appliedLanguageMode: initLang,
			reasoningMode: initReason, minimizeToTray: initTray,
		},
		keepServicesOnQuit: initKeep,
		settings: core.SettingsResponse{
			Settings:  core.UserSettings{DownloadSource: initSource, Theme: initTheme, Accent: initAccent, FontSize: initFont, Language: initLang, ReasoningMode: initReason, MinimizeToTray: initTray},
			Effective: core.EffectiveSettings{DownloadSource: initSource, Theme: initTheme, Accent: initAccent, FontSize: initFont, Language: initLang, ReasoningMode: initReason, MinimizeToTray: initTray, KeepServicesOnQuit: initKeep},
		},
	}
	shell := sidebar.NewShell(s.shellOptions(title))
	w := shell.Window()
	s.shell, s.win = shell, w
	offLocale := s.bindWindowHooks(w, hooks, initTray)
	offHide := w.OnHide(func() {
		if s.openedReport != nil {
			s.openedReport.releaseSVGStage()
		}
	})
	offShow := w.OnShow(func() {
		if s.selected == "reports" && s.openedReport != nil {
			w.Invalidate()
		}
	})
	offBeforeQuit := mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { s.quitDialog.appQuitting = true })
	offQuitCanceled := mygo.App.OnQuitCanceled(func() { s.quitDialog.appQuitting = false })
	offClose := w.OnClose(s.handleWindowClose)
	w.OnClosed(func() {
		offBeforeQuit()
		offQuitCanceled()
		offClose()
		offHide()
		offShow()
		s.closeOpenedReport()
		offLocale()
		cancel()
		s.waitMinimizeToTrayPersist()
		s.waitKeepServicesPersist()
	})
	wake, off, cursor := service.Bus.Subscribe()
	go func() {
		defer off()
		s.bootstrap()
		s.refreshMask(refreshAll)
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
				events, reset, next := service.Bus.After(cursor)
				cursor = next
				var cliSnap cliRecoverySnapshot
				if eventsMayRecoverCLI(events, reset) {
					cliSnap = s.captureCLIRecoverySnapshot()
				}
				syncNodes, syncReports, openAdd, clearRemoteExcl := nodeEventsPlan(events)
				var nodeSnap nodeStateSnapshot
				if syncNodes {
					nodeSnap = s.captureNodeStateSnapshot(syncReports)
				} else if syncReports {
					nodeSnap = s.captureUnifiedReportsSnapshot()
				}
				if len(events) > 0 || cliSnap.valid || nodeSnap.valid || openAdd || clearRemoteExcl {
					batch, snap, nSnap := events, cliSnap, nodeSnap
					if ctx.Err() != nil {
						return
					}
					s.updateView(func() {
						if ctx.Err() != nil {
							return
						}
						if snap.valid {
							s.applyCLIRecoverySnapshot(snap)
						}
						if len(batch) > 0 {
							s.ingestCoreEvents(batch)
						}
						if openAdd {
							s.nodes.addOpen = true
						}
						if clearRemoteExcl {
							s.nodes.remoteReportExclusivities = nil
						}
						s.applyNodeStateSnapshot(nSnap)
					})
				}
				if mask := refreshMaskFor(events, reset); mask != refreshNone {
					s.refreshMask(mask)
				}
			}
		}
	}()
	return s.shouldSuppressOSNotification
}

func firstOpen(page string, _ bool) string {
	return pick(strings.TrimPrefix(page, "/") != "", pageID(page), "overview")
}

func canonicalPageID(page string) string {
	switch page = strings.TrimPrefix(strings.TrimSpace(page), "/"); page {
	case "overview", "services", "models", "engines", "benchmarks", "reports", "settings":
		return page
	case "dashboard":
		return "benchmarks"
	case "library", "downloads":
		return "models"
	default:
		return "overview"
	}
}

func pageID(page string) string { return canonicalPageID(page) }

type viewState struct {
	settingsViewState
	nodes                                                                                                   nodeViewState
	speed                                                                                                   *speedWorkspace
	sweep                                                                                                   *sweepLauncher
	sweeps                                                                                                  []core.SweepRecord
	sweepsError                                                                                             *core.ApiError
	sweepsPartial                                                                                           bool
	sweepResult                                                                                             *sweepResultState
	reportReturnSweepID                                                                                     string
	preview                                                                                                 previewMode
	lastEngineVerification                                                                                  time.Time
	engineVerifyPending, skipAutoModelAdopt                                                                 bool
	discoveryCLI                                                                                            string
	binding                                                                                                 bool
	bindingBundle                                                                                           string
	discovery                                                                                               inferyard.ServiceDiscovery
	discoveryError                                                                                          *core.ApiError
	discovering, discoveryLoaded                                                                            bool
	registry                                                                                                core.Registry
	checks                                                                                                  core.EngineCheckOverview
	serveSupported, serveProbing                                                                            bool
	standalone                                                                                              standaloneServeState
	recentServices                                                                                          []core.ServicePreset
	recentServicesExpanded                                                                                  map[string]bool
	pendingDeletePreset                                                                                     *core.ServicePreset
	exitedNotice                                                                                            *core.ServiceExitNotice
	managedServices                                                                                         []core.EngineState
	exitedNotices                                                                                           []core.ServiceExitNotice
	dismissingNoticeIDs                                                                                     map[string]bool
	dismissingAllNotices                                                                                    bool
	memorySummary                                                                                           core.ServiceMemoryBudget
	hwMemoryCache                                                                                           uiHardwareMemoryCache
	expandedServices                                                                                        map[string]bool
	serviceLogTargetID                                                                                      string
	serviceUsage                                                                                            serviceUsageDrawerState
	serviceParams                                                                                           serviceParamsDrawerState
	quitDialog                                                                                              quitServiceDialogState
	extCheckDialog                                                                                          extConnCheckDialogState
	pendingExclusivity                                                                                      string
	pendingExclusivityModel                                                                                 string
	pendingExclusivityEngine                                                                                string
	pendingExclusivityMode                                                                                  string
	modelEvidence                                                                                           map[string]core.ModelEvidenceSummary
	modelEvidenceLoading                                                                                    bool
	logTails                                                                                                logTailCache
	modelLibrary                                                                                            modelLibraryUIState
	engineUpdates                                                                                           map[string]core.EngineUpdateInfo
	engineUpdateStatus                                                                                      core.EngineUpdatesStatus
	engineUpdateNotifiedSig                                                                                 string
	engineUpdateCheckFn                                                                                     func(context.Context) (core.EngineUpdatesStatus, *core.ApiError)
	engineUpdateRunFn                                                                                       func(string) (core.DownloadTask, *core.ApiError)
	reportExclusivities                                                                                     map[string]string
	expandedReportCards                                                                                     map[string]bool
	probeServiceConnFunc                                                                                    func(context.Context, string) core.ExternalConnProbe
	probeEndpointConnFunc                                                                                   func(context.Context, string) core.ExternalConnProbe
	installationPath, localPID, localEndpoint, localBindingTask                                             string
	wizardOpenRequested                                                                                     bool
	wizardPresetFamily                                                                                      string
	model                                                                                                   string
	lastCandidateEngine                                                                                     string
	lastCandidateInit                                                                                       bool
	announcedPage, promptPage                                                                               string
	announcedErrors                                                                                         map[string]bool
	refreshing                                                                                              bool
	initDir, engine, process, bindEndpoint, candidate, refreshFailure, refreshFailureCode string
	openDialog                                                                                              func(mygo.OpenDialogOptions) ([]string, error)
	cancelRun                                                                                               func(string) (core.RunTask, *core.ApiError)
	stopEngineAPI                                                                                           func() (core.EngineState, *core.ApiError)
	cancelRound                                                                                             func(string) (core.RunTask, *core.ApiError)
	runTasks                                                                                                func() []core.RunTask
	updateWindow                                                                                            func(func())
	browseFailures                                                                                          map[string]string
	engineState                                                                                             core.EngineState
	startup                                                                                                 core.Startup
	processes                                                                                               []core.ProcessCandidate
	runProgress                                                                                             *core.RunProgress
	activeRunDetail                                                                                         *core.RunTaskDetail
	ctx                                                                                                     context.Context
	service                                                                                                 *core.Service
	shell                                                                                                   *sidebar.Shell
	win                                                                                                     *mygo.Window
	openedReport                                                                                            *reportViewState
	shareCard                                                                                               *shareCardDialogState
	shareCardSink                                                                                           shareCardSink
	newSVGStage                                                                                             func() (svgStageView, error)
	benchmarksTab                                                                                           int
	historyFromFlow                                                                                         bool
	reportsTab                                                                                              int
	reportsUI                                                                                               reportsListUIState
	refreshMu                                                                                               sync.Mutex
	bgRefresh                                                                                               bgRefreshCache
	detailMu                                                                                                sync.Mutex
	snapshotMu                                                                                              sync.Mutex
	snapshotSeq                                                                                             uint64
	appliedSnapshotSeq                                                                                      uint64
	appliedCLIGen                                                                                           uint64
	requestedDetail                                                                                         string
	requestedSweepID                                                                                        string
	selected, detailID                                                                                      string
	uiWorkspace, lastInferencePage, lastBenchmarkPage                                                       string
	libraryHwExpanded                                                                                       bool
	overviewHwExpanded                                                                                      bool
	benchFlowOpen                                                                                           bool
	sidebarServiceOpen, sidebarQueueOpen, sidebarDownloadOpen                                               bool
	settings                                                                                                core.SettingsResponse
	ready                                                                                                   core.Readiness
	progress                                                                                                *inferyard.WorkspaceProgress
	device                                                                                                  core.DeviceResponse
	history                                                                                                 core.RunHistoryResponse
	tasks                                                                                                   []core.RunTask
	downloads                                                                                               []core.DownloadTask
	reports                                                                                                 []core.ReportSummary
	detail                                                                                                  *core.RunTaskDetail
	historyError, reportsError, detailError                                                                 *core.ApiError
	loaded, hydrating, busy, settingsLoaded                                                                 bool
	probingReuse, stoppingForHandoff                                                                        bool
	probeReuseSeq                                                                                           uint64
	busyAction                                                                                              string
	windowTitle                                                                                             string
	pendingToast                                                                                            string
	pendingToasts                                                                                           []toastSpec
	activeToastID                                                                                           string
	toastPhase                                                                                              int
	notifs                                                                                                  *notificationCenter
	lastManualReportID                                                                                      string
	engineStartToastID                                                                                      string
	failure                                                                                                 *core.ApiError
	failurePage                                                                                             string
	workspace                                                                                               string
	bindingStale                                                                                            bool
	task                                                                                                    benchmarkTask
	selectedBundles                                                                                         map[string]bool
	focusedRun                                                                                              string
	taskCancel                                                                                              context.CancelFunc
	deviceChecked                                                                                           string
	newTaskPending                                                                                          bool
	pendingDestructive                                                                                      destructiveRequest
	resumeSource                                                                                            *core.RunSummary
	resumeDiscardConfirm                                                                                    bool
	reportDialogOpen, reportDiscardConfirm                                                                  bool
	pendingNavAction                                                                                        func()
	endpoint, pid                                                                                           string
	denied                                                                                                  map[string]bool
	bindFailure                                                                                             *core.ApiError
	failedBundle                                                                                            string
	handoffFailure                                                                                          *core.ApiError
	engineFailureCleared                                                                                    string
	localUsedPIDs                                                                                           map[int64]bool
	localPendingPIDs                                                                                        map[string]int64
	keepServicesOnQuit                                                                                      bool
	historyTable                                                                                            pageTableState
	historyQuery, historyStatusFilter, historyDetailPath                                                    string
	downloadsUI                                                                                             *downloadsUIState
	dismissedDownloadIDs                                                                                    map[string]string
	engineCatalog                                                                                           *core.EngineCatalogRegistry
	pendingPolystrataSelection                                                                              *polystrataSelectionTarget
	reportChoices                                                                                           ui.Selection[any]
	scrolls                                                                                                 map[string]*ui.ScrollState
	casesTable, samplesTable                                                                                pageTableState
	casesTablePage, resourceTablePage                                                                       int
	detailCaseID                                                                                            string
	viewedDetailTaskID                                                                                      string
	resourceCache                                                                                           resourceViewCache
	reportLoadSeq                                                                                           uint64
	processesLoading                                                                                        bool
	processesLoadedAt                                                                                       time.Time
}

func (s *viewState) work(fn func() (string, *core.ApiError)) { s.startWork("", "", false, fn) }
func (s *viewState) workAs(action string, fn func() (string, *core.ApiError)) {
	s.startWork(action, "", false, fn)
}
func (s *viewState) workAsForNode(action, targetNode string, fn func() (string, *core.ApiError)) {
	s.startWork(action, targetNode, false, fn)
}
func (s *viewState) workDownload(fn func() (string, *core.ApiError)) { s.startWork("", "", true, fn) }

func (s *viewState) startWork(action, targetNode string, syncDownloads bool, fn func() (string, *core.ApiError)) {
	if s.previewAction() || s.busy {
		return
	}
	originPage := s.selected
	s.busy, s.busyAction = true, action
	s.failure, s.failurePage, s.pendingToast = nil, "", ""
	go func() {
		message, e := fn()
		if s.ctx != nil && s.ctx.Err() != nil {
			return
		}
		var downloads []core.DownloadTask
		if syncDownloads && s.service != nil {
			downloads = s.service.Downloads()
		}
		if s.updateWindow == nil && s.win == nil {
			return
		}
		s.updateView(func() {
			if downloads != nil {
				s.downloads = downloads
			}
			s.finishWorkOnTarget(originPage, targetNode, message, e)
		})
		if s.win != nil {
			s.refresh(true)
		}
	}()
}

func (s *viewState) actionBusy(action string) bool {
	return s.busy && action != "" && s.busyAction == action
}

func (s *viewState) finishWorkOnTarget(originPage, targetNode, message string, e *core.ApiError) {
	s.busy, s.busyAction, s.pendingToast = false, "", ""
	if targetNode != "" && s.activeNodeID() != targetNode {
		return
	}
	s.failure = e
	s.failurePage = pick(e != nil, cmp.Or(originPage, s.selected), "")
	if e == nil && message != "" {
		s.enqueueStatusToast(message)
	}
}

func (s *viewState) resetDetailViewState() {
	s.casesTablePage, s.resourceTablePage, s.detailCaseID = 0, 0, ""
	if s.casesTable.Selected != nil {
		*s.casesTable.Selected = -1
	}
	if s.samplesTable.Selected != nil {
		*s.samplesTable.Selected = -1
	}
}

func (s *viewState) syncViewedDetailTask(id string) {
	if s.viewedDetailTaskID != id {
		s.resetDetailViewState()
		s.viewedDetailTaskID = id
	}
}

func (s *viewState) selectTask(id string) {
	if s.remoteView() {
		s.selectRemoteTask(id)
		return
	}
	s.syncViewedDetailTask(id)
	if active := s.running(); active != nil && active.TaskId == id {
		s.selected, s.benchFlowOpen, s.detailID = "benchmarks", true, ""
		if s.task.stage == "done" {
			s.task.stage = ""
		}
		if s.preview != nil {
			s.activeRunDetail = s.preview.detail(id)
		} else if s.service != nil {
			if d, e := s.service.RunDetail(id); e == nil {
				s.activeRunDetail, s.runProgress = &d, d.Progress
			}
		}
		return
	}
	if s.preview != nil {
		s.detailID, s.detail, s.detailError = id, s.preview.detail(id), nil
		return
	}
	s.detailID = id
	s.detailMu.Lock()
	s.requestedDetail = id
	s.detailMu.Unlock()
	if s.service == nil {
		s.detail, s.detailError = nil, nil
		return
	}
	if d, e := s.service.RunDetail(id); e == nil {
		s.detail, s.detailError = &d, nil
	} else {
		s.detail, s.detailError = nil, e
	}
}

func (s *viewState) shellOptions(title string) sidebar.ShellOptions {
	options := pageShellOptions(title, "inferyard-studio-main", s.leftNav, s.contentView)
	options.LeftHeader = s.shellLeftHeader
	options.ContentTitle = func(c *ui.Context) { s.shellContentTitle(c, nil) }
	options.Theme = s.themeFor
	return options
}

func (s *viewState) view(c *ui.Context) {
	ui.Row(c).Lang(uiLang(c)).Fill().AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(205).Shrink(0).FillHeight().Children(func() {
			s.leftNav(c)
			ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
				AlignItems(ui.Center).Padding(6, 8, 6, 16).Children(func() {
				ui.Spacer(c)
				s.shellLeftHeader(c)
			})
		})
		ui.Box(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
			s.contentView(c)
			ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
				AlignItems(ui.Center).Padding(6, 16, 6, 16).Children(func() { s.shellContentTitle(c, nil) })
		})
	})
}
