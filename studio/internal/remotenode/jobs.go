package remotenode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"inferyard/studio/internal/remote"
)

const (
	jobsDirName             = "jobs"
	jobFileName             = "job.json"
	cancelMarkerFileName    = "cancel.json"
	speedResultFileName     = "context_speed_result.json"
	jobEventFramePrefix     = "\x1eINFERYARD_JOB:"
	maxJobWorkerLineBytes   = 1024 * 1024
	defaultJobDrainTimeout  = 30 * time.Second
	forceCancelCleanupLimit = 5 * time.Second
)

type preparedJobItem struct {
	JobID  string         `json:"job_id"`
	Record map[string]any `json:"record"`
	Params map[string]any `json:"params"`
}

type preparedJobsResponse struct {
	Batch bool              `json:"batch"`
	Jobs  []preparedJobItem `json:"jobs"`
}

type activeJobEntry struct {
	jobID     string
	params    map[string]any
	done      chan struct{}
	mu        sync.Mutex
	started   bool
	cancelled bool
	cancel    context.CancelFunc
}

// JobManager owns node-local benchmark job state, FIFO execution exclusivity,
// cooperative cancellation, and short-lived per-job Python workers.
type JobManager struct {
	stateDir   string
	onEvent    func(remote.ControlV2Frame)
	pythonOpts func() PythonExecOptions

	prepareMu sync.Mutex
	mu        sync.Mutex
	closed    bool
	running   bool
	queue     []*activeJobEntry
	active    map[string]*activeJobEntry
	loopDone  chan struct{}
}

func newJobManager(
	stateDir string,
	onEvent func(remote.ControlV2Frame),
	pythonOpts func() PythonExecOptions,
) *JobManager {
	return &JobManager{
		stateDir:   stateDir,
		onEvent:    onEvent,
		pythonOpts: pythonOpts,
		active:     make(map[string]*activeJobEntry),
	}
}

// HasActive reports whether any job is queued/running in memory or marked active on disk.
func (m *JobManager) HasActive() bool {
	m.mu.Lock()
	hasInMem := len(m.active) > 0
	m.mu.Unlock()
	return hasInMem || hasActiveJobsOnDisk(m.stateDir)
}

func (m *JobManager) isExecBusy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running || len(m.queue) > 0
}

// Close cancels queued jobs, stops any running per-job worker, and waits for exit.
func (m *JobManager) Close() {
	m.mu.Lock()
	m.closed = true
	loopDone := m.loopDone
	queued := append([]*activeJobEntry(nil), m.queue...)
	m.queue = nil
	for _, q := range queued {
		m.finishEntryLocked(q)
	}
	running := make([]*activeJobEntry, 0, len(m.active))
	for _, entry := range m.active {
		running = append(running, entry)
	}
	m.mu.Unlock()

	for _, q := range queued {
		q.mu.Lock()
		q.cancelled = true
		q.mu.Unlock()
		m.ensureTerminalJobState(q.jobID, true, "")
	}
	for _, entry := range running {
		entry.mu.Lock()
		entry.cancelled = true
		cancelFn := entry.cancel
		entry.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
	}
	if loopDone != nil {
		<-loopDone
	}
}

// List reads all persisted job.json records in sorted job_id order without spawning Python.
func (m *JobManager) List() []map[string]any {
	jobsDir := filepath.Join(m.stateDir, jobsDirName)
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() || !validServiceID(ent.Name()) {
			continue
		}
		if rec := m.readNormalizedJob(ent.Name()); rec != nil {
			out = append(out, rec)
		}
	}
	slices.SortFunc(out, func(a, b map[string]any) int {
		return strings.Compare(stringField(a, "job_id"), stringField(b, "job_id"))
	})
	return out
}

// Progress returns the latest job record with cancel_requested reflected from cancel.marker.
func (m *JobManager) Progress(jobID string) (map[string]any, *remote.RPCError) {
	rec, rpcErr := m.requireJobRecord(jobID)
	if rpcErr != nil {
		return nil, rpcErr
	}
	markerPath := filepath.Join(m.stateDir, jobsDirName, jobID, cancelMarkerFileName)
	_, err := os.Stat(markerPath)
	rec["cancel_requested"] = err == nil
	return rec, nil
}

// SpeedResult reads context_speed_result.json for jobID without spawning Python.
func (m *JobManager) SpeedResult(jobID string) (map[string]any, *remote.RPCError) {
	if _, rpcErr := m.requireJobRecord(jobID); rpcErr != nil {
		return nil, rpcErr
	}
	resPath := filepath.Join(m.stateDir, jobsDirName, jobID, speedResultFileName)
	if !isPlainRegularFile(resPath) {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "context_speed_result_not_ready"}
	}
	doc, err := readExistingJSONMap(resPath)
	if err != nil || doc == nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: "failed to read context_speed_result.json"}
	}
	return doc, nil
}

// Start validates params and allocates initial job records via a one-shot helper,
// then enqueues them on Go's serial FIFO worker queue.
func (m *JobManager) Start(ctx context.Context, params map[string]any) (any, *remote.RPCError) {
	m.prepareMu.Lock()
	defer m.prepareMu.Unlock()
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return nil, &remote.RPCError{Code: "operation_failed", Message: "job manager is closed"}
	}
	raw, rpcErr := runOneShotPythonWorker(ctx, m.pythonOpts(), "job-prepare", map[string]any{
		"state_dir": m.stateDir,
		"params":    params,
		"queued":    m.isExecBusy(),
	})
	if rpcErr != nil {
		return nil, rpcErr
	}
	var prep preparedJobsResponse
	if err := json.Unmarshal(raw, &prep); err != nil || len(prep.Jobs) == 0 {
		return nil, &remote.RPCError{Code: "operation_failed", Message: "invalid job prepare response"}
	}
	records := make([]map[string]any, 0, len(prep.Jobs))
	for _, item := range prep.Jobs {
		m.enqueuePreparedJob(item)
		m.emitJobEvent(remote.EventJobUpdated, item.Record)
		records = append(records, item.Record)
	}
	if prep.Batch {
		return map[string]any{"jobs": records}, nil
	}
	return records[0], nil
}

func (m *JobManager) enqueuePreparedJob(item preparedJobItem) {
	entry := &activeJobEntry{
		jobID:  item.JobID,
		params: cloneMapShallow(item.Params),
		done:   make(chan struct{}),
	}
	m.mu.Lock()
	if m.closed {
		close(entry.done)
		m.mu.Unlock()
		return
	}
	m.active[item.JobID] = entry
	m.queue = append(m.queue, entry)
	if !m.running {
		m.running = true
		doneCh := make(chan struct{})
		m.loopDone = doneCh
		go m.runQueueLoop(doneCh)
	}
	m.mu.Unlock()
}

// Cancel writes cancel.marker and cooperatively drains or terminates the active job worker.
func (m *JobManager) Cancel(params map[string]any) (map[string]any, *remote.RPCError) {
	jobID, ok := params["job_id"].(string)
	if !ok || strings.TrimSpace(jobID) == "" {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "job_id is required"}
	}
	rec, rpcErr := m.requireJobRecord(jobID)
	if rpcErr != nil {
		return nil, rpcErr
	}
	force, _ := params["force"].(bool)
	drainTimeout := defaultJobDrainTimeout
	if rawDrain, exists := params["drain_timeout_seconds"]; exists && rawDrain != nil {
		if f, okNum := jsonNumberFloat(rawDrain); okNum && f >= 0 {
			drainTimeout = time.Duration(f * float64(time.Second))
		}
	}
	markerPath := filepath.Join(m.stateDir, jobsDirName, jobID, cancelMarkerFileName)
	_ = writeAtomicPrivateJSON(markerPath, map[string]any{
		"schema_version": 1,
		"reason":         "user_cancelled",
		"force":          force,
		"requested_at":   time.Now().UTC().Format(time.RFC3339),
	})

	m.mu.Lock()
	entry := m.active[jobID]
	m.mu.Unlock()
	if entry == nil {
		rec["cancel_requested"] = true
		_ = m.saveJobRecord(jobID, rec)
		return rec, nil
	}
	return m.cancelActiveEntry(entry, force, drainTimeout)
}

func (m *JobManager) cancelActiveEntry(
	entry *activeJobEntry, force bool, drainTimeout time.Duration,
) (map[string]any, *remote.RPCError) {
	entry.mu.Lock()
	entry.cancelled = true
	started := entry.started
	entry.mu.Unlock()

	if !started {
		m.removeQueuedEntry(entry.jobID)
		return m.finalizeCancelledRecord(entry.jobID, force, false), nil
	}
	waitTimeout := drainTimeout
	if force && waitTimeout > forceCancelCleanupLimit {
		waitTimeout = forceCancelCleanupLimit
	}
	timedOut := false
	timer := time.NewTimer(waitTimeout)
	select {
	case <-entry.done:
		timer.Stop()
	case <-timer.C:
		timedOut = true
		entry.mu.Lock()
		cancelFn := entry.cancel
		entry.mu.Unlock()
		if cancelFn != nil {
			cancelFn()
		}
		select {
		case <-entry.done:
		case <-time.After(forceCancelCleanupLimit):
		}
	}
	return m.finalizeCancelledRecord(entry.jobID, force, timedOut), nil
}

func (m *JobManager) removeQueuedEntry(jobID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry, ok := m.active[jobID]; ok {
		delete(m.active, jobID)
		select {
		case <-entry.done:
		default:
			close(entry.done)
		}
	}
	filtered := m.queue[:0]
	for _, item := range m.queue {
		if item.jobID != jobID {
			filtered = append(filtered, item)
		}
	}
	m.queue = filtered
}

func (m *JobManager) finalizeCancelledRecord(jobID string, force, timedOut bool) map[string]any {
	rec := m.readNormalizedJob(jobID)
	if rec == nil {
		rec = map[string]any{"job_id": jobID, "task_id": jobID}
	}
	if force {
		rec["forced_termination_reason"] = "forced_cancel"
	} else if timedOut {
		rec["forced_termination_reason"] = "cooperative_drain_timeout"
	}
	state := normalizedJobState(rec)
	if force || timedOut || isActiveJobState(state) {
		rec["state"] = "cancelled"
		rec["status"] = "cancelled"
		rec["code"] = 130
		if stringField(rec, "finished_at") == "" {
			rec["finished_at"] = time.Now().UTC().Format(time.RFC3339)
		}
	}
	rec["cancel_requested"] = true
	rec["cancel_completed_at"] = float64(time.Now().UnixNano()) / 1e9
	_ = m.saveJobRecord(jobID, rec)
	m.emitJobEvent(remote.EventJobUpdated, rec)
	return rec
}

func (m *JobManager) requireJobRecord(jobID string) (map[string]any, *remote.RPCError) {
	if !validServiceID(jobID) {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "unknown job_id"}
	}
	rec := m.readNormalizedJob(jobID)
	if rec == nil {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "unknown job_id"}
	}
	return rec, nil
}

func (m *JobManager) readNormalizedJob(jobID string) map[string]any {
	path := filepath.Join(m.stateDir, jobsDirName, jobID, jobFileName)
	doc, err := readExistingJSONMap(path)
	if err != nil || doc == nil {
		return nil
	}
	if stringField(doc, "job_id") == "" {
		return nil
	}
	if stringField(doc, "task_id") == "" {
		doc["task_id"] = doc["job_id"]
	}
	st := normalizedJobState(doc)
	doc["state"] = st
	doc["status"] = st
	if errStr, ok := doc["error"].(string); ok {
		doc["error"] = map[string]any{"code": "job_failed", "message": errStr, "limitations": []string{}}
	}
	return doc
}

func (m *JobManager) saveJobRecord(jobID string, rec map[string]any) error {
	path := filepath.Join(m.stateDir, jobsDirName, jobID, jobFileName)
	return writeAtomicPrivateJSON(path, rec)
}

func (m *JobManager) emitJobEvent(eventName string, payload map[string]any) {
	if m.onEvent == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	m.onEvent(remote.ControlV2Frame{
		Type:  remote.ControlV2FrameEvent,
		Event: eventName,
		Data:  raw,
	})
}
