package remotenode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"time"

	"inferyard/studio/internal/remote"
)

type jobWorkerEvent struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func (m *JobManager) runQueueLoop(doneCh chan struct{}) {
	defer close(doneCh)
	for {
		entry := m.popNextJob()
		if entry == nil {
			return
		}
		m.executeSingleJob(entry)
	}
}

func (m *JobManager) popNextJob() *activeJobEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.queue) > 0 {
		entry := m.queue[0]
		m.queue = m.queue[1:]
		if m.closed {
			m.finishEntryLocked(entry)
			continue
		}
		entry.mu.Lock()
		cancelled := entry.cancelled
		if !cancelled {
			entry.started = true
		}
		entry.mu.Unlock()
		if cancelled {
			m.finishEntryLocked(entry)
			continue
		}
		return entry
	}
	m.running = false
	return nil
}

func (m *JobManager) finishEntryLocked(entry *activeJobEntry) {
	delete(m.active, entry.jobID)
	select {
	case <-entry.done:
	default:
		close(entry.done)
	}
}

func (m *JobManager) executeSingleJob(entry *activeJobEntry) {
	defer func() {
		m.mu.Lock()
		m.finishEntryLocked(entry)
		m.mu.Unlock()
	}()

	jobCtx, cancel := context.WithCancel(context.Background())
	entry.mu.Lock()
	entry.cancel = cancel
	alreadyCancelled := entry.cancelled
	entry.mu.Unlock()
	defer cancel()

	if alreadyCancelled {
		m.ensureTerminalJobState(entry.jobID, true, "job cancelled before start")
		return
	}
	errMsg := m.runJobWorkerProcess(jobCtx, entry)
	m.ensureTerminalJobState(entry.jobID, jobCtx.Err() != nil, errMsg)
}

func (m *JobManager) runJobWorkerProcess(ctx context.Context, entry *activeJobEntry) string {
	opts := m.pythonOpts()
	pythonExe, err := ResolvePythonExecutable(opts)
	if err != nil {
		return err.Error()
	}
	rawIn, err := json.Marshal(map[string]any{
		"state_dir": m.stateDir,
		"job_id":    entry.jobID,
		"params":    entry.params,
	})
	if err != nil {
		return err.Error()
	}
	cmd := exec.Command(pythonExe, "-P", "-u", "-m", "inferyard.node.rpc_workers", "job-run")
	cmd.Env = statelessPythonEnv(opts.Env)
	configureDownloadWorkerCmd(cmd)
	cmd.Stdin = bytes.NewReader(rawIn)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err.Error()
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err.Error()
	}
	waitDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stopDownloadWorker(cmd, waitDone)
		case <-waitDone:
		}
	}()
	m.consumeJobWorkerOutput(stdout)
	waitErr := cmd.Wait()
	close(waitDone)
	if waitErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return msg
		}
		return waitErr.Error()
	}
	return ""
}

func (m *JobManager) consumeJobWorkerOutput(stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, err := reader.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(trimmed, jobEventFramePrefix) {
			raw := strings.TrimPrefix(trimmed, jobEventFramePrefix)
			var evt jobWorkerEvent
			if json.Unmarshal([]byte(raw), &evt) == nil && evt.Event != "" && m.onEvent != nil {
				m.onEvent(remote.ControlV2Frame{
					Type:  remote.ControlV2FrameEvent,
					Event: evt.Event,
					Data:  evt.Data,
				})
			}
		}
		if err != nil {
			return
		}
	}
}

func (m *JobManager) ensureTerminalJobState(jobID string, cancelled bool, errMsg string) {
	rec := m.readNormalizedJob(jobID)
	if rec == nil || !isActiveJobState(normalizedJobState(rec)) {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if cancelled {
		rec["state"] = "cancelled"
		rec["status"] = "cancelled"
		rec["code"] = 130
	} else {
		rec["state"] = "failed"
		rec["status"] = "failed"
		rec["code"] = 4
		msg := strings.TrimSpace(errMsg)
		if msg == "" {
			msg = "job worker exited unexpectedly"
		}
		rec["error"] = map[string]any{
			"code":        "job_failed",
			"message":     msg,
			"limitations": []string{},
		}
	}
	rec["finished_at"] = now
	_ = m.saveJobRecord(jobID, rec)
	m.emitJobEvent(remote.EventJobUpdated, rec)
}
