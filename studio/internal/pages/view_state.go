package pages

import (
	"context"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type navigationViewState struct {
	windowTitle                                           string
	selected                                              string
	uiWorkspace, lastInferencePage, lastBenchmarkPage     string
	announcedPage, promptPage                             string
	announcedErrors                                       map[string]bool
	scrolls                                               map[string]*ui.ScrollState
	sidebarServiceOpen, sidebarQueueOpen, sidebarDownloadOpen bool
	pendingNavAction                                      func()
	libraryHwExpanded                                     bool
	overviewHwExpanded                                    bool
}

type servicesViewState struct {
	engineState              core.EngineState
	managedServices          []core.EngineState
	serveSupported           bool
	serveProbing             bool
	standalone               standaloneServeState
	discovery                inferyard.ServiceDiscovery
	discoveryCLI             string
	discoveryError           *core.ApiError
	discovering              bool
	discoveryLoaded          bool
	recentServices           []core.ServicePreset
	recentServicesExpanded   map[string]bool
	pendingDeletePreset      *core.ServicePreset
	exitedNotice             *core.ServiceExitNotice
	exitedNotices            []core.ServiceExitNotice
	dismissingNoticeIDs      map[string]bool
	dismissingAllNotices     bool
	memorySummary            core.ServiceMemoryBudget
	hwMemoryCache            uiHardwareMemoryCache
	expandedServices         map[string]bool
	serviceLogTargetID       string
	serviceUsage             serviceUsageDrawerState
	serviceParams            serviceParamsDrawerState
	quitDialog               quitServiceDialogState
	extCheckDialog           extConnCheckDialogState
	pendingExclusivity       string
	pendingExclusivityModel  string
	pendingExclusivityEngine string
	pendingExclusivityMode   string
	logTails                 logTailCache
	probeServiceConnFunc     func(context.Context, string) core.ExternalConnProbe
	probeEndpointConnFunc    func(context.Context, string) core.ExternalConnProbe
	stopEngineAPI            func() (core.EngineState, *core.ApiError)
	probingReuse             bool
	stoppingForHandoff       bool
	probeReuseSeq            uint64
	handoffFailure           *core.ApiError
	engineFailureCleared     string
	processes                []core.ProcessCandidate
	processesLoading         bool
	processesLoadedAt        time.Time
	localUsedPIDs            map[int64]bool
	localPendingPIDs         map[string]int64
}

type assetsViewState struct {
	registry                   core.Registry
	checks                     core.EngineCheckOverview
	lastEngineVerification     time.Time
	engineVerifyPending        bool
	skipAutoModelAdopt         bool
	engineCatalog              *core.EngineCatalogRegistry
	engineUpdates              map[string]core.EngineUpdateInfo
	engineUpdateStatus         core.EngineUpdatesStatus
	engineUpdateNotifiedSig    string
	engineUpdateCheckFn        func(context.Context) (core.EngineUpdatesStatus, *core.ApiError)
	engineUpdateRunFn          func(string) (core.DownloadTask, *core.ApiError)
	wizardOpenRequested        bool
	wizardPresetFamily         string
	downloads                  []core.DownloadTask
	downloadsUI                *downloadsUIState
	dismissedDownloadIDs       map[string]string
	modelLibrary               modelLibraryUIState
	modelCatalog               modelCatalogUIState
	modelEvidence              map[string]core.ModelEvidenceSummary
	modelEvidenceLoading       bool
	pendingPolystrataSelection *polystrataSelectionTarget
}

type benchmarksViewState struct {
	speed                                                     *speedWorkspace
	benchmarksTab                                             int
	benchFlowOpen                                             bool
	historyFromFlow                                           bool
	newTaskPending                                            bool
	binding                                                   bool
	bindingBundle                                             string
	bindingStale                                              bool
	bindFailure                                               *core.ApiError
	failedBundle                                              string
	installationPath, localPID, localEndpoint, localBindingTask string
	initDir, engine, process, bindEndpoint, candidate         string
	endpoint, pid                                             string
	model                                                     string
	lastCandidateEngine                                       string
	lastCandidateInit                                         bool
	task                                                      benchmarkTask
	selectedBundles                                           map[string]bool
	focusedRun                                                string
	taskCancel                                                context.CancelFunc
	deviceChecked                                             string
	denied                                                    map[string]bool
	progress                                                  *inferyard.WorkspaceProgress
	runProgress                                               *core.RunProgress
	activeRunDetail                                           *core.RunTaskDetail
	tasks                                                     []core.RunTask
	history                                                   core.RunHistoryResponse
	historyError                                              *core.ApiError
	historyTable                                              pageTableState
	historyQuery, historyStatusFilter, historyDetailPath      string
	detailID                                                  string
	detail                                                    *core.RunTaskDetail
	detailError                                               *core.ApiError
	detailMu                                                  sync.Mutex
	requestedDetail                                           string
	casesTable, samplesTable                                  pageTableState
	casesTablePage, resourceTablePage                         int
	detailCaseID                                              string
	viewedDetailTaskID                                        string
	resourceCache                                             resourceViewCache
	cancelRun                                                 func(string) (core.RunTask, *core.ApiError)
	cancelRound                                               func(string) (core.RunTask, *core.ApiError)
	runTasks                                                  func() []core.RunTask
}

type sweepsViewState struct {
	sweep               *sweepLauncher
	sweeps              []core.SweepRecord
	sweepsError         *core.ApiError
	sweepsPartial       bool
	sweepResult         *sweepResultState
	requestedSweepID    string
	reportReturnSweepID string
}

type reportsViewState struct {
	reports              []core.ReportSummary
	reportsError         *core.ApiError
	reportsTab           int
	reportsUI            reportsListUIState
	openedReport         *reportViewState
	reportExclusivities  map[string]string
	expandedReportCards  map[string]bool
	reportLoadSeq        uint64
	lastManualReportID   string
	shareCard            *shareCardDialogState
	shareCardSink        shareCardSink
	newSVGStage          func() (svgStageView, error)
	reportDialogOpen     bool
	reportDiscardConfirm bool
	reportChoices        ui.Selection[any]
}

type overlaysViewState struct {
	pendingToast         string
	pendingToasts        []toastSpec
	activeToastID        string
	toastPhase           int
	notifs               *notificationCenter
	engineStartToastID   string
	failure              *core.ApiError
	failurePage          string
	pendingDestructive   destructiveRequest
	resumeSource         *core.RunSummary
	resumeDiscardConfirm bool
	openDialog           func(mygo.OpenDialogOptions) ([]string, error)
	browseFailures       map[string]string
}

type refreshRuntimeState struct {
	startup            core.Startup
	ready              core.Readiness
	device             core.DeviceResponse
	loaded             bool
	hydrating          bool
	busy               bool
	busyAction         string
	refreshing         bool
	refreshFailure     string
	refreshFailureCode string
	refreshMu          sync.Mutex
	bgRefresh          bgRefreshCache
	snapshotMu         sync.Mutex
	snapshotSeq        uint64
	appliedSnapshotSeq uint64
	appliedCLIGen      uint64
	updateWindow       func(func())
}
