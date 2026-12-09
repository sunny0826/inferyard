package remotenode

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"inferyard/studio/internal/remote"
)

func (m *DownloadManager) runTask(ctx context.Context, task *downloadTask, params map[string]any) {
	var (
		completedBytes int64
		succeeded      bool
		started        bool
		workerErr      map[string]any
	)
	if !task.isStopped() {
		if task.plan.cleanupOnly {
			succeeded = true
		} else if mkErr := os.MkdirAll(filepath.Dir(task.plan.destination), 0o755); mkErr != nil {
			workerErr = map[string]any{"code": "download_failed", "message": mkErr.Error()}
		} else {
			started = true
			completedBytes, succeeded, workerErr = m.executeWorker(ctx, task, params)
		}
	}
	m.finalizeTask(task, completedBytes, succeeded, started, workerErr)
}

func (m *DownloadManager) finalizeTask(
	task *downloadTask, completedBytes int64, succeeded, started bool, workerErr map[string]any,
) {
	if succeeded {
		cleanupErr := m.cleanupReplacedEngine(task.plan.replaceUnit, task.plan.destination)
		task.mu.Lock()
		received := max(task.record.DownloadedBytes, completedBytes)
		task.record.DownloadedBytes = received
		if received > 0 {
			task.record.TotalBytes = received
		}
		task.record.OutPath = task.plan.destination
		if cleanupErr != nil {
			task.record.State = "failed"
			task.record.Error = cleanupErr
		} else {
			task.record.State = "done"
			pct := 100.0
			task.record.Percent = &pct
		}
		task.finishLocked()
		snap := task.record
		task.mu.Unlock()
		m.emitDownloadEvent(snap)
		return
	}
	workerErr = cleanupFailedDownloadDir(task, started, workerErr)
	task.mu.Lock()
	errCode, _ := workerErr["code"].(string)
	if task.stopped && errCode != "cleanup_failed" {
		task.record.State = "cancelled"
	} else {
		task.record.State = "failed"
		if workerErr == nil {
			workerErr = map[string]any{"code": "download_failed", "message": "worker exited"}
		}
		task.record.Error = workerErr
	}
	task.finishLocked()
	snap := task.record
	task.mu.Unlock()
	m.emitDownloadEvent(snap)
}

func cleanupFailedDownloadDir(task *downloadTask, started bool, workerErr map[string]any) map[string]any {
	errCode, _ := workerErr["code"].(string)
	errMsg, _ := workerErr["message"].(string)
	checksumFailed := errCode == "checksum_mismatch"
	shouldRemove := started && !task.plan.preserveDestination &&
		(!task.plan.keepPartial || checksumFailed || (task.isStopped() && task.record.Kind == "engine")) &&
		errMsg != "output_exists" && isExistingDir(task.plan.destination)
	if !shouldRemove {
		return workerErr
	}
	if err := os.RemoveAll(task.plan.destination); err != nil {
		if workerErr == nil {
			return map[string]any{"code": "cleanup_failed", "message": err.Error()}
		}
		workerErr["cleanup_warning"] = err.Error()
	}
	return workerErr
}

func (m *DownloadManager) cleanupReplacedEngine(replaceUnit, destination string) map[string]any {
	if replaceUnit == "" || replaceUnit == resolvePathLikePython(destination) {
		return nil
	}
	if (m.hasActiveJobs != nil && m.hasActiveJobs()) || hasActiveJobsOnDisk(m.stateDir) {
		return map[string]any{"code": "run_active", "message": "benchmark run is active"}
	}
	if isEngineDirInUse(replaceUnit, m.receipts) {
		return map[string]any{"code": "service_active", "message": "old engine is in use"}
	}
	ws := replaceTargetWorkspace(replaceUnit, allWorkspaces(m.stateDir))
	_, handled, rpcErr := deleteManagedEngineDir(replaceUnit, ws)
	if rpcErr != nil {
		return map[string]any{"code": "cleanup_failed", "message": rpcErr.Message}
	}
	if !handled {
		return map[string]any{"code": "cleanup_failed", "message": "replace_path is not a managed engine directory"}
	}
	return nil
}

func (m *DownloadManager) executeWorker(
	ctx context.Context, task *downloadTask, params map[string]any,
) (int64, bool, map[string]any) {
	opts := m.pythonOpts()
	pythonExe, err := ResolvePythonExecutable(opts)
	if err != nil {
		return 0, false, map[string]any{"code": "python_runtime_unavailable", "message": err.Error()}
	}
	cmd := exec.Command(pythonExe, "-P", "-u", "-c", downloadWorkerCode)
	cmd.Dir = m.stateDir
	cmd.Env = statelessPythonEnv(opts.Env)
	configureDownloadWorkerCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 0, false, map[string]any{"code": "download_failed", "message": err.Error()}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return 0, false, map[string]any{"code": "download_failed", "message": err.Error()}
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return 0, false, map[string]any{"code": "download_failed", "message": err.Error()}
	}
	doneCh := make(chan struct{})
	stopWatcher := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stopDownloadWorker(cmd, doneCh)
		case <-stopWatcher:
		}
	}()
	bytesOut, ok, workerErr := m.streamWorkerIO(task, params, stdin, stdout)
	waitErr := cmd.Wait()
	close(doneCh)
	close(stopWatcher)
	if waitErr != nil && workerErr == nil {
		return 0, false, nil
	}
	return bytesOut, ok && waitErr == nil, workerErr
}

func (m *DownloadManager) streamWorkerIO(
	task *downloadTask, params map[string]any, stdin io.WriteCloser, stdout io.ReadCloser,
) (int64, bool, map[string]any) {
	payload, _ := json.Marshal(map[string]any{"params": params, "destination": task.plan.destination})
	_, _ = stdin.Write(payload)
	_ = stdin.Close()

	task.mu.Lock()
	task.record.State = "downloading"
	task.record.Stage = "starting"
	stopped := task.stopped
	snap := task.record
	task.mu.Unlock()
	if !stopped {
		m.emitDownloadEvent(snap)
	}

	var (
		completedBytes int64
		succeeded      bool
		workerErr      map[string]any
	)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxDownloadWorkerLine)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, downloadWorkerFramePrefix) {
			continue
		}
		m.consumeWorkerFrame(task, line[len(downloadWorkerFramePrefix):], &completedBytes, &succeeded, &workerErr)
	}
	return completedBytes, succeeded, workerErr
}

func (m *DownloadManager) consumeWorkerFrame(
	task *downloadTask, raw string, completedBytes *int64, succeeded *bool, workerErr *map[string]any,
) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var frame map[string]any
	if err := dec.Decode(&frame); err != nil || frame == nil {
		return
	}
	if ev, _ := frame["event"].(string); ev == "transfer.progress" {
		m.applyProgressFrame(task, frame)
		return
	}
	if res, ok := frame["result"].(map[string]any); ok {
		*succeeded = true
		if b, okB := parseJSONInt64(res["bytes"]); okB {
			*completedBytes = b
		}
		return
	}
	if errObj, ok := frame["error"].(map[string]any); ok {
		*workerErr = errObj
	}
}

func (m *DownloadManager) applyProgressFrame(task *downloadTask, frame map[string]any) {
	stage, okStage := frame["stage"].(string)
	received, okBytes := parseJSONInt64(frame["downloaded_bytes"])
	if !okStage || !okBytes {
		return
	}
	task.mu.Lock()
	if task.stopped {
		task.mu.Unlock()
		return
	}
	total := task.record.TotalBytes
	if tVal, okT := parseJSONInt64(frame["total_bytes"]); okT && tVal > 0 {
		total = tVal
	}
	var pct *float64
	if pVal, okP := parseJSONFloat64(frame["percent"]); okP {
		pct = &pVal
	} else if total > 0 {
		computed := math.Round(math.Min(100.0, 100.0*float64(received)/float64(total))*100) / 100
		pct = &computed
	}
	bps, _ := parseJSONFloat64(frame["bytes_per_second"])
	if strings.HasPrefix(stage, "downloading") {
		task.record.State = "downloading"
	} else {
		task.record.State = "preparing"
	}
	task.record.Stage = stage
	task.record.DownloadedBytes = received
	task.record.TotalBytes = total
	task.record.BytesPerSecond = bps
	task.record.Percent = pct
	snap := task.record
	task.mu.Unlock()
	m.emitDownloadEvent(snap)
}

func (m *DownloadManager) emitDownloadEvent(rec DownloadRecord) {
	if m.onEvent == nil {
		return
	}
	raw, err := json.Marshal(map[string]any{"download": rec})
	if err != nil {
		return
	}
	m.onEvent(remote.ControlV2Frame{
		Type:  remote.ControlV2FrameEvent,
		Event: remote.EventDownloadUpdated,
		Data:  raw,
	})
}

func (a *Agent) handleDownloadStart(rawParams json.RawMessage) (any, *remote.RPCError) {
	if rpcErr := a.beginDownloadStart(); rpcErr != nil {
		return nil, rpcErr
	}
	defer a.endDownloadStart()
	params, rpcErr := decodeRPCParamsObject(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return a.downloads.Start(params)
}

func (a *Agent) handleDownloadList(rawParams json.RawMessage) (any, *remote.RPCError) {
	if _, rpcErr := decodeRPCParamsObject(rawParams); rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"downloads": a.downloads.List()}, nil
}

func (a *Agent) handleDownloadCancel(rawParams json.RawMessage) (any, *remote.RPCError) {
	params, rpcErr := decodeRPCParamsObject(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	taskID, ok := params["task_id"].(string)
	if !ok || taskID == "" {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "task_id must be a non-empty string"}
	}
	return a.downloads.Cancel(taskID)
}

func (t *downloadTask) requestStop() {
	t.mu.Lock()
	t.stopped = true
	cancel := t.cancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (t *downloadTask) isStopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

func (t *downloadTask) snapshot() DownloadRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.record
}

func (t *downloadTask) finishLocked() {
	t.record.Stage = t.record.State
	t.record.BytesPerSecond = 0
	now := time.Now().UTC().Format(time.RFC3339)
	t.record.FinishedAt = &now
}

func parseJSONInt64(raw any) (int64, bool) {
	num, ok := raw.(json.Number)
	if !ok {
		return 0, false
	}
	v, err := num.Int64()
	return v, err == nil
}

func parseJSONFloat64(raw any) (float64, bool) {
	num, ok := raw.(json.Number)
	if !ok {
		return 0, false
	}
	v, err := num.Float64()
	return v, err == nil
}

func cloneMapShallow(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func randomHexID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("dl-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
