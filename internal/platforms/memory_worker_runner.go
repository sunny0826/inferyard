package platforms

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"inferyard/internal/contracts/canonicaljson"
)

type memStreamState struct {
	host       map[string]any
	rows       []map[string]any
	done       bool
	truncation any
}

type memStreamLine struct {
	line []byte
	err  error
}

func memApplyWorkerMessage(line []byte, state *memStreamState, maxProcesses int, timedOut bool) error {
	parsed, err := canonicaljson.ParseStrict(line)
	if err != nil {
		return memErrCollectorFailed
	}
	arr, ok := parsed.([]any)
	if !ok || len(arr) != 2 {
		return memErrCollectorFailed
	}
	tag, ok := arr[0].(string)
	if !ok {
		return memErrCollectorFailed
	}
	switch tag {
	case "host":
		m, ok := arr[1].(map[string]any)
		if !ok || m == nil {
			return memErrCollectorFailed
		}
		if state.host == nil {
			state.host = m
		}
		return nil
	case "process":
		m, ok := arr[1].(map[string]any)
		if !ok || m == nil {
			return memErrCollectorFailed
		}
		if maxProcesses <= 0 || len(state.rows) < maxProcesses {
			state.rows = append(state.rows, m)
		}
		return nil
	case "done":
		if arr[1] != nil {
			s, ok := arr[1].(string)
			if !ok || (s != "process_limit" && s != "deadline") {
				return memErrCollectorFailed
			}
		}
		state.done = true
		if !timedOut {
			state.truncation = arr[1]
		}
		return nil
	default:
		return memErrCollectorFailed
	}
}

func memResolveWorkerCommand(opts MemoryCheckOptions) (string, []string, error) {
	exe := opts.Executable
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return "", nil, err
		}
	}
	args := opts.WorkerArgs
	if len(args) == 0 {
		args = []string{"_internal", "sample-memory"}
	}
	return exe, args, nil
}

func memCollectViaSubprocess(ctx context.Context, opts MemoryCheckOptions) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	exe, args, err := memResolveWorkerCommand(opts)
	if err != nil {
		return nil, memErrCollectorFailed
	}
	deadline := opts.Deadline
	if deadline <= 0 {
		deadline = memDefaultDeadline
	}

	started := time.Now()
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, memErrCollectorFailed
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdin = nil
	cmd.Stdout = pw
	cmd.Stderr = nil
	memConfigureWorkerCmd(cmd)

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, memErrCollectorFailed
	}
	_ = pw.Close()

	childPID := cmd.Process.Pid
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	lineCh := make(chan memStreamLine, 64)
	readerDone := make(chan struct{})
	stopRead := make(chan struct{})
	go memReadWorkerLines(pr, lineCh, stopRead, readerDone)

	state, streamErr := memStreamWorkerLoop(ctx, deadline, lineCh)
	memTerminateWorkerProcess(cmd.Process, pr, waitCh, stopRead, readerDone)
	if streamErr != nil {
		return nil, streamErr
	}

	host := state.host
	if host == nil {
		host = memFallbackHost(childPID, len(state.rows))
	}
	snapshot := make(map[string]any, len(host)+4)
	for k, v := range host {
		snapshot[k] = v
	}
	snapshot["rows"] = state.rows
	snapshot["truncation_reason"] = state.truncation
	snapshot["collection_ns"] = time.Since(started).Nanoseconds()
	snapshot["caller_pid"] = os.Getpid()
	return snapshot, nil
}

func memReadWorkerLines(
	pr *os.File,
	lineCh chan<- memStreamLine,
	stopRead <-chan struct{},
	readerDone chan<- struct{},
) {
	defer close(readerDone)
	defer close(lineCh)
	reader := bufio.NewReaderSize(pr, 65536)
	for {
		line, err := reader.ReadBytes('\n')
		select {
		case lineCh <- memStreamLine{line: line, err: err}:
		case <-stopRead:
			return
		}
		if err != nil {
			return
		}
	}
}

func memStreamWorkerLoop(
	ctx context.Context,
	deadline time.Duration,
	lineCh <-chan memStreamLine,
) (memStreamState, error) {
	state := memStreamState{rows: []map[string]any{}}
	timer := time.NewTimer(deadline)
	defer timer.Stop()

	for !state.done {
		select {
		case <-ctx.Done():
			state.truncation = "deadline"
			return state, nil
		case <-timer.C:
			state.truncation = "deadline"
			return state, nil
		default:
		}
		select {
		case <-ctx.Done():
			state.truncation = "deadline"
			return state, nil
		case <-timer.C:
			state.truncation = "deadline"
			return state, nil
		case item, ok := <-lineCh:
			if !ok {
				return state, memErrCollectorFailed
			}
			if item.err != nil {
				if errors.Is(item.err, io.EOF) && len(item.line) > 0 && item.line[len(item.line)-1] == '\n' {
					if err := memApplyWorkerMessage(item.line, &state, memDefaultMaxProcesses, false); err != nil {
						return state, err
					}
					if state.done {
						return state, nil
					}
				}
				return state, memErrCollectorFailed
			}
			if err := memApplyWorkerMessage(item.line, &state, memDefaultMaxProcesses, false); err != nil {
				return state, err
			}
		}
	}
	return state, nil
}

func memTerminateWorkerProcess(
	proc *os.Process,
	pr *os.File,
	waitCh <-chan error,
	stopRead chan struct{},
	readerDone <-chan struct{},
) {
	close(stopRead)
	reaped := memWaitChTimeout(waitCh, 100*time.Millisecond)
	if !reaped && proc != nil {
		_ = memGracefulTerminate(proc)
		reaped = memWaitChTimeout(waitCh, 200*time.Millisecond)
		if !reaped {
			_ = proc.Kill()
			reaped = memWaitChTimeout(waitCh, 200*time.Millisecond)
			if !reaped {
				_ = memWaitChTimeout(waitCh, 1*time.Second)
			}
		}
	}
	_ = pr.Close()
	select {
	case <-readerDone:
	case <-time.After(200 * time.Millisecond):
	}
}

func memWaitChTimeout(waitCh <-chan error, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-waitCh:
		return true
	case <-t.C:
		return false
	}
}
