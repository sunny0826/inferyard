package pages

import (
	"encoding/json"

	"inferyard/studio/internal/core"
)

type previewIntent interface{ previewIntent() }

type previewStep uint8

const (
	previewPrepareEnvironment previewStep = iota
	previewCancelEnvironment
	previewCheckDevice
	previewStartEngine
	previewStopEngine
	previewBind
	previewRetryBenchmark
	previewRefreshDevice
	previewRefreshDiscovery
	previewReload
)

type (
	previewManagedEngine   struct{ candidate string }
	previewStandaloneStart struct {
		presetName    string
		model, engine string
		contextSize   int64
		port          int
		lanAccess     bool
		gpuLayers     *int
		threads       *int
		extraArgs     []string
	}
	previewSaveServicePreset   struct{ preset core.ServicePreset }
	previewDeleteServicePreset struct {
		nodeID string
		key    core.ServicePresetKey
	}
	previewPruneServicePresets struct {
		nodeID string
		keys   []core.ServicePresetKey
	}
	previewDismissExitNotice  struct{ id string }
	previewStopManagedService struct {
		serviceID string
		after     func()
	}
	previewTestServiceEndpoint struct {
		baseURL, model string
		seq            uint64
	}
	previewStopEngineThen struct{ after func() }
	previewBenchmark      struct {
		model, engine string
		bundles       []string
		resumePath    string
		reusedService *core.EngineState
	}
	previewDownload struct {
		kind, source, name string
		family, version    string
		releaseID, buildID string
	}
	previewPolystrataSetup         struct{ req core.PolystrataSetupRequest }
	previewStrataSetup             struct{ req core.StrataSetupRequest }
	previewPolystrataModel         struct{ req core.PolystrataModelRequest }
	previewCancelDownload          struct{ id string }
	previewRetryDownload           struct{ id string }
	previewSettings                struct{ patch map[string]json.RawMessage }
	previewCleanWorkspaceArtifacts struct{}
	previewBrowsePath              struct{ key string }
	previewInstallation            struct{ action, path string }
	previewLocalBinding            struct {
		taskID, endpoint string
		pid              int64
	}
	previewCreateReport struct{ paths []string }
	previewStartRun     struct{ bundle, resumePath string }
	previewCancelRun    struct{ id string }
	previewSpeedStart   struct {
		model, engine string
		context       int
	}
	previewSpeedCancel  struct{}
	previewSpeedRead    struct{ id string }
	previewUpdateCheck  struct{}
	previewUpdateStart  struct{}
	previewUpdateCancel struct{}
	previewUpdateApply  struct{ confirmStopWorkloads bool }
	previewUpdateRetry  struct{}
)

func (previewStep) previewIntent()                    {}
func (previewManagedEngine) previewIntent()           {}
func (previewStandaloneStart) previewIntent()         {}
func (previewSaveServicePreset) previewIntent()       {}
func (previewDeleteServicePreset) previewIntent()     {}
func (previewPruneServicePresets) previewIntent()     {}
func (previewDismissExitNotice) previewIntent()       {}
func (previewStopManagedService) previewIntent()      {}
func (previewTestServiceEndpoint) previewIntent()     {}
func (previewStopEngineThen) previewIntent()          {}
func (previewBenchmark) previewIntent()               {}
func (previewDownload) previewIntent()                {}
func (previewPolystrataSetup) previewIntent()         {}
func (previewStrataSetup) previewIntent()             {}
func (previewPolystrataModel) previewIntent()         {}
func (previewCancelDownload) previewIntent()          {}
func (previewRetryDownload) previewIntent()           {}
func (previewSettings) previewIntent()                {}
func (previewCleanWorkspaceArtifacts) previewIntent() {}
func (previewBrowsePath) previewIntent()              {}
func (previewInstallation) previewIntent()            {}
func (previewLocalBinding) previewIntent()            {}
func (previewCreateReport) previewIntent()            {}
func (previewStartRun) previewIntent()                {}
func (previewCancelRun) previewIntent()               {}
func (previewSpeedStart) previewIntent()              {}
func (previewSpeedCancel) previewIntent()             {}
func (previewSpeedRead) previewIntent()               {}
func (previewUpdateCheck) previewIntent()             {}
func (previewUpdateStart) previewIntent()             {}
func (previewUpdateCancel) previewIntent()            {}
func (previewUpdateApply) previewIntent()             {}
func (previewUpdateRetry) previewIntent()             {}
