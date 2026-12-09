package remotenode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"inferyard/studio/internal/remote"
)

const (
	downloadWorkerCode        = "from inferyard.node.download_manager import _worker; _worker()"
	downloadWorkerFramePrefix = "\x1eINFERYARD_DOWNLOAD:"
	maxDownloadWorkerLine     = 1024 * 1024
)

// DownloadRecord mirrors the JSON payload emitted by NodeDownloadManager.
type DownloadRecord struct {
	TaskID          string         `json:"task_id"`
	Kind            string         `json:"kind"`
	Title           string         `json:"title"`
	Format          string         `json:"format"`
	Source          string         `json:"source"`
	SourceURL       string         `json:"source_url"`
	State           string         `json:"state"`
	Stage           string         `json:"stage"`
	DownloadedBytes int64          `json:"downloaded_bytes"`
	TotalBytes      int64          `json:"total_bytes"`
	BytesPerSecond  float64        `json:"bytes_per_second"`
	Percent         *float64       `json:"percent"`
	OutPath         string         `json:"out_path"`
	Error           map[string]any `json:"error"`
	StartedAt       string         `json:"started_at"`
	FinishedAt      *string        `json:"finished_at"`
}

type downloadTask struct {
	mu      sync.Mutex
	record  DownloadRecord
	plan    downloadPlan
	cancel  context.CancelFunc
	stopped bool
	done    chan struct{}
}

// DownloadManager coordinates remote model/engine downloads using short-lived
// per-download workers without requiring a persistent Python RPC bridge daemon.
type DownloadManager struct {
	stateDir   string
	receipts   *ReceiptStore
	onEvent    func(remote.ControlV2Frame)
	bridgeOpts func() PythonRPCBridgeOptions

	mu        sync.Mutex
	closed    bool
	downloads map[string]*downloadTask
	order     []string
	wg        sync.WaitGroup
}

func newDownloadManager(
	stateDir string,
	receipts *ReceiptStore,
	onEvent func(remote.ControlV2Frame),
	bridgeOpts func() PythonRPCBridgeOptions,
) *DownloadManager {
	return &DownloadManager{
		stateDir:   stateDir,
		receipts:   receipts,
		onEvent:    onEvent,
		bridgeOpts: bridgeOpts,
		downloads:  make(map[string]*downloadTask),
	}
}

// HasActive reports whether any download task has not finished yet.
func (m *DownloadManager) HasActive() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range m.downloads {
		task.mu.Lock()
		active := task.record.FinishedAt == nil
		task.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

// List returns snapshots of all download tasks in insertion order.
func (m *DownloadManager) List() []DownloadRecord {
	m.mu.Lock()
	tasks := make([]*downloadTask, 0, len(m.order))
	for _, id := range m.order {
		if task := m.downloads[id]; task != nil {
			tasks = append(tasks, task)
		}
	}
	m.mu.Unlock()
	out := make([]DownloadRecord, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, task.snapshot())
	}
	return out
}

// Cancel requests cancellation of taskID and waits for its worker to settle.
func (m *DownloadManager) Cancel(taskID string) (DownloadRecord, *remote.RPCError) {
	if taskID == "" {
		return DownloadRecord{}, &remote.RPCError{Code: "invalid_params", Message: "task_id must be a non-empty string"}
	}
	m.mu.Lock()
	task := m.downloads[taskID]
	m.mu.Unlock()
	if task == nil {
		return DownloadRecord{}, &remote.RPCError{Code: "not_found", Message: "download task not found"}
	}
	task.requestStop()
	<-task.done
	return task.snapshot(), nil
}

// Close cancels all active downloads and waits for their workers to exit cleanly.
func (m *DownloadManager) Close() {
	m.mu.Lock()
	m.closed = true
	tasks := make([]*downloadTask, 0, len(m.downloads))
	for _, task := range m.downloads {
		tasks = append(tasks, task)
	}
	m.mu.Unlock()
	for _, task := range tasks {
		task.requestStop()
	}
	m.wg.Wait()
}

// Start validates params, checks conflicts, registers a task, and launches its worker.
func (m *DownloadManager) Start(params map[string]any) (DownloadRecord, *remote.RPCError) {
	rec, plan, rpcErr := m.prepareStart(params)
	if rpcErr != nil {
		return DownloadRecord{}, rpcErr
	}
	taskCtx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		record: rec,
		plan:   plan,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	if rpcErr := m.registerTask(task, params); rpcErr != nil {
		cancel()
		return DownloadRecord{}, rpcErr
	}
	paramsCopy := cloneMapShallow(params)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer close(task.done)
		m.runTask(taskCtx, task, paramsCopy)
	}()
	return rec, nil
}

func (m *DownloadManager) registerTask(task *downloadTask, params map[string]any) *remote.RPCError {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return &remote.RPCError{Code: "operation_failed", Message: "download manager is closed"}
	}
	if _, exists := m.downloads[task.record.TaskID]; exists {
		return &remote.RPCError{Code: "conflict", Message: "download task_id already exists"}
	}
	for _, existing := range m.downloads {
		existing.mu.Lock()
		active := existing.record.FinishedAt == nil
		existing.mu.Unlock()
		if active && existing.plan.destination == task.plan.destination {
			return &remote.RPCError{Code: "conflict", Message: "download output is already in use"}
		}
	}
	if rpcErr := checkDestinationConflict(task.record.Kind, task.plan, params); rpcErr != nil {
		return rpcErr
	}
	m.downloads[task.record.TaskID] = task
	m.order = append(m.order, task.record.TaskID)
	return nil
}

func checkDestinationConflict(kind string, plan downloadPlan, params map[string]any) *remote.RPCError {
	if plan.preserveDestination {
		return nil
	}
	info, err := os.Stat(plan.destination)
	if err != nil {
		return nil
	}
	if !plan.keepPartial || !info.IsDir() {
		return &remote.RPCError{Code: "conflict", Message: "download output already exists"}
	}
	if kind == "engine" && params != nil && !isResumableEngineDir(plan.destination, params) {
		return &remote.RPCError{Code: "conflict", Message: "download output already exists"}
	}
	return nil
}

func (m *DownloadManager) prepareStart(params map[string]any) (DownloadRecord, downloadPlan, *remote.RPCError) {
	taskID, kind, title, sourceURL, source, rpcErr := parseDownloadCoreParams(params)
	if rpcErr != nil {
		return DownloadRecord{}, downloadPlan{}, rpcErr
	}
	managed := kind == "engine" && usesManagedVenv(params)
	if rpcErr := validateDownloadModifiers(params, kind, sourceURL, managed); rpcErr != nil {
		return DownloadRecord{}, downloadPlan{}, rpcErr
	}
	totalBytes, rpcErr := parseTotalBytesParam(params)
	if rpcErr != nil {
		return DownloadRecord{}, downloadPlan{}, rpcErr
	}
	plan, rpcErr := m.planDownload(kind, sourceURL, managed, params)
	if rpcErr != nil {
		return DownloadRecord{}, downloadPlan{}, rpcErr
	}
	if rpcErr := checkDestinationConflict(kind, plan, params); rpcErr != nil {
		return DownloadRecord{}, downloadPlan{}, rpcErr
	}
	formatStr, rpcErr := paramText(params, "format")
	if rpcErr != nil {
		return DownloadRecord{}, downloadPlan{}, rpcErr
	}
	var pct *float64
	if totalBytes > 0 {
		zero := 0.0
		pct = &zero
	}
	rec := DownloadRecord{
		TaskID: taskID, Kind: kind, Title: title, Format: formatStr,
		Source: source, SourceURL: sourceURL, State: "queued", Stage: "queued",
		TotalBytes: totalBytes, Percent: pct, StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	return rec, plan, nil
}

func parseDownloadCoreParams(params map[string]any) (taskID, kind, title, sourceURL, source string, rpcErr *remote.RPCError) {
	if taskID, rpcErr = paramText(params, "task_id"); rpcErr != nil {
		return
	}
	if taskID == "" {
		taskID = randomHexID()
	}
	if kind, rpcErr = paramText(params, "kind"); rpcErr != nil {
		return
	}
	if title, rpcErr = paramText(params, "title"); rpcErr != nil {
		return
	}
	if sourceURL, rpcErr = paramText(params, "source_url"); rpcErr != nil {
		return
	}
	if source, rpcErr = paramText(params, "source"); rpcErr != nil {
		return
	}
	if _, ok := allowedDownloadSources[source]; !ok || (kind != "model" && kind != "engine") || strings.TrimSpace(title) == "" {
		rpcErr = &remote.RPCError{Code: "invalid_params", Message: "invalid download kind, title, or source"}
	}
	return
}

func validateManagedSpecList(params map[string]any, key string) *remote.RPCError {
	raw, exists := params[key]
	if !exists || raw == nil {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return &remote.RPCError{Code: "invalid_params", Message: key + " must contain package names or URLs"}
	}
	for _, item := range list {
		s, okStr := item.(string)
		if !okStr || strings.HasPrefix(s, "-") {
			return &remote.RPCError{Code: "invalid_params", Message: key + " must contain package names or URLs"}
		}
	}
	return nil
}

func validateNonEngineUpgradeFlags(params map[string]any) *remote.RPCError {
	if upg, exists := params["upgrade"]; exists && upg != nil && upg != false {
		return &remote.RPCError{Code: "invalid_params", Message: "upgrade and replace_path are only supported for engines"}
	}
	if rp, exists := params["replace_path"]; exists && rp != nil {
		return &remote.RPCError{Code: "invalid_params", Message: "upgrade and replace_path are only supported for engines"}
	}
	return nil
}

func validateDownloadModifiers(params map[string]any, kind, sourceURL string, managed bool) *remote.RPCError {
	if managed {
		if rpcErr := validateManagedSpecList(params, "packages"); rpcErr != nil {
			return rpcErr
		}
		if rpcErr := validateManagedSpecList(params, "wheel_urls"); rpcErr != nil {
			return rpcErr
		}
	}
	if sourceURL == "" && !managed {
		return &remote.RPCError{Code: "invalid_params", Message: "source_url is required"}
	}
	if rpcErr := validateProxyOrigin(params["proxy_origin"]); rpcErr != nil {
		return rpcErr
	}
	if kind != "engine" {
		return validateNonEngineUpgradeFlags(params)
	}
	return nil
}

func parseTotalBytesParam(params map[string]any) (int64, *remote.RPCError) {
	raw, exists := params["total_bytes"]
	if !exists {
		return 0, nil
	}
	num, ok := raw.(json.Number)
	if !ok || strings.ContainsAny(num.String(), ".eE") {
		return 0, &remote.RPCError{Code: "invalid_params", Message: "total_bytes must be a non-negative integer"}
	}
	v, err := num.Int64()
	if err != nil || v < 0 {
		return 0, &remote.RPCError{Code: "invalid_params", Message: "total_bytes must be a non-negative integer"}
	}
	return v, nil
}

func (m *DownloadManager) planDownload(kind, sourceURL string, managed bool, params map[string]any) (downloadPlan, *remote.RPCError) {
	currentWS, prevWS := loadWorkspaces(m.stateDir)
	workspaces := append([]string{currentWS}, prevWS...)
	resumeFlag, _ := params["resume"].(bool)
	keepPartial := resumeFlag && !managed

	if kind == "model" {
		defaultName, rpcErr := parseModelSourceDefaultName(sourceURL)
		if rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		outName, rpcErr := paramText(params, "out_name")
		if rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		if outName == "" {
			outName = defaultName
		}
		if rpcErr := validateSafeOutputName(outName); rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		dest := filepath.Join(currentWS, "models", outName)
		if rpcErr := checkNoDownloadSymlinks(currentWS, dest); rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		return downloadPlan{destination: dest, keepPartial: keepPartial}, nil
	}
	return m.planEngineDownload(currentWS, workspaces, managed, keepPartial, params)
}

func (m *DownloadManager) planEngineDownload(
	currentWS string, workspaces []string, managed, keepPartial bool, params map[string]any,
) (downloadPlan, *remote.RPCError) {
	upgrade, replaceRaw, expectedFamily, rpcErr := parseEngineUpgradeParams(params)
	if rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	defaultDest := filepath.Join(currentWS, "engines")
	if !(upgrade && managed && replaceRaw != "") {
		defaultDest, rpcErr = computeEngineDest(currentWS, params)
		if rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		if rpcErr := checkNoDownloadSymlinks(currentWS, defaultDest); rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
	}
	targetWS := replaceTargetWorkspace(replaceRaw, workspaces)
	if upgrade && managed {
		return m.planManagedVenvUpgrade(replaceRaw, targetWS, defaultDest, expectedFamily)
	}
	return m.planBinaryEngineDownload(replaceRaw, targetWS, defaultDest, expectedFamily, keepPartial)
}

func parseEngineUpgradeParams(params map[string]any) (bool, string, string, *remote.RPCError) {
	upgrade := false
	if rawUpg, exists := params["upgrade"]; exists {
		b, ok := rawUpg.(bool)
		if !ok {
			return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "upgrade must be a boolean"}
		}
		upgrade = b
	}
	replaceRaw := ""
	if rawRep, exists := params["replace_path"]; exists && rawRep != nil {
		s, ok := rawRep.(string)
		if !ok || strings.TrimSpace(s) == "" || strings.ContainsRune(s, 0) {
			return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "replace_path must be a non-empty string"}
		}
		if !upgrade {
			return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "replace_path requires upgrade=true"}
		}
		replaceRaw = s
	}
	famStr, _ := params["family"].(string)
	expectedFamily := strings.TrimSpace(famStr)
	if upgrade && expectedFamily == "" {
		return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "family is required for engine upgrade"}
	}
	return upgrade, replaceRaw, expectedFamily, nil
}

func (m *DownloadManager) planManagedVenvUpgrade(replaceRaw, targetWS, defaultDest, expectedFamily string) (downloadPlan, *remote.RPCError) {
	dest := defaultDest
	if replaceRaw != "" {
		resolved, rpcErr := resolveManagedEngineUnit(replaceRaw, targetWS)
		if rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		dest = resolved
	}
	if dest == "" || !isExistingDir(dest) {
		return downloadPlan{}, &remote.RPCError{Code: "not_found", Message: "managed engine venv not found"}
	}
	if rpcErr := validateManagedVenvTarget(dest, expectedFamily); rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	if rpcErr := m.requireEngineIdle(dest); rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	return downloadPlan{destination: dest, preserveDestination: true, managed: true}, nil
}

func (m *DownloadManager) planBinaryEngineDownload(
	replaceRaw, targetWS, defaultDest, expectedFamily string, keepPartial bool,
) (downloadPlan, *remote.RPCError) {
	if replaceRaw == "" {
		return downloadPlan{destination: defaultDest, keepPartial: keepPartial}, nil
	}
	replaceUnit, rpcErr := resolveManagedEngineUnit(replaceRaw, targetWS)
	if rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	if replaceUnit == "" {
		return downloadPlan{}, &remote.RPCError{Code: "invalid_params", Message: "replace_path must point to a managed engine directory"}
	}
	if replaceUnit == resolvePathLikePython(defaultDest) {
		return downloadPlan{}, &remote.RPCError{Code: "conflict", Message: "upgrade destination matches replace_path"}
	}
	if readManagedEngineFamily(replaceUnit) != expectedFamily {
		return downloadPlan{}, &remote.RPCError{Code: "invalid_params", Message: "replace_path family mismatch"}
	}
	if rpcErr := m.requireEngineIdle(replaceUnit); rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	return downloadPlan{destination: defaultDest, keepPartial: keepPartial, replaceUnit: replaceUnit}, nil
}

func (m *DownloadManager) requireEngineIdle(targetDir string) *remote.RPCError {
	if hasActiveJobsOnDisk(m.stateDir) {
		return &remote.RPCError{Code: "run_active", Message: "benchmark run is active on this node"}
	}
	if isEngineDirInUse(targetDir, m.receipts) {
		return &remote.RPCError{Code: "service_active", Message: "engine is in use by an active service"}
	}
	return nil
}
