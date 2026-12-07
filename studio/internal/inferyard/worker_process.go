package inferyard

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

const (
	defaultWorkerPoolMaxIdle = 2
	defaultHandshakeTimeout  = 5 * time.Second
	workerCloseGrace         = 200 * time.Millisecond
)

type workerBinKey struct {
	path    string
	size    int64
	modTime int64
}

type workerHandshake struct {
	InferyardWorker int `json:"inferyard_worker"`
	PID             int `json:"pid"`
}

type workerExecReq struct {
	ID           uint64            `json:"id"`
	Op           string            `json:"op"`
	Argv         []string          `json:"argv,omitempty"`
	Cwd          string            `json:"cwd,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	StreamEvents bool              `json:"stream_events,omitempty"`
}

type workerCancelReq struct {
	ID uint64 `json:"id"`
	Op string `json:"op"`
}

type workerFrame struct {
	ID       uint64          `json:"id"`
	Type     string          `json:"type"`
	Line     string          `json:"line,omitempty"`
	Event    json.RawMessage `json:"event,omitempty"`
	ExitCode int             `json:"exit_code"`
	Stdout   string          `json:"stdout,omitempty"`
	Stderr   string          `json:"stderr,omitempty"`
}

type warmWorker struct {
	key        workerBinKey
	gen        uint64
	pid        int
	cmd        *exec.Cmd
	proc       *processHandle
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stdoutOnce sync.Once
	writeMu    sync.Mutex
	lines      chan []byte
	stopRead   chan struct{}
	doneCh     chan struct{}
	closeOnce  sync.Once
}

func (w *warmWorker) closeStdout() {
	w.stdoutOnce.Do(func() {
		if w.stdout != nil {
			_ = w.stdout.Close()
		}
	})
}

func (w *warmWorker) writeLine(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	_, err = w.stdin.Write(raw)
	return err
}

func (w *warmWorker) forceKillAndDrain() {
	w.proc.kill(w.cmd)
	timer := time.NewTimer(workerCloseGrace)
	defer timer.Stop()
	select {
	case <-w.doneCh:
	case <-timer.C:
		w.closeStdout()
		<-w.doneCh
	}
}

func (w *warmWorker) closeGracefully() {
	w.closeOnce.Do(func() {
		close(w.stopRead)
		w.writeMu.Lock()
		_ = w.stdin.Close()
		w.writeMu.Unlock()
		timer := time.NewTimer(workerCloseGrace)
		defer timer.Stop()
		select {
		case <-w.doneCh:
		case <-timer.C:
			w.forceKillAndDrain()
		}
	})
}

func (w *warmWorker) killAndWait() {
	w.closeOnce.Do(func() {
		close(w.stopRead)
		w.writeMu.Lock()
		_ = w.stdin.Close()
		w.writeMu.Unlock()
		w.forceKillAndDrain()
	})
}

func resolveWorkerBinKey(rawPath string) (workerBinKey, bool) {
	target := rawPath
	if target == "" {
		target = "inferyard"
	}
	found, err := exec.LookPath(target)
	if err != nil {
		return workerBinKey{}, false
	}
	abs, err := filepath.Abs(found)
	if err != nil {
		abs = found
	}
	st, err := os.Stat(abs)
	if err != nil || st.IsDir() {
		return workerBinKey{}, false
	}
	return workerBinKey{
		path:    abs,
		size:    st.Size(),
		modTime: st.ModTime().UnixNano(),
	}, true
}

func (p *WorkerPool) spawnWorker(ctx context.Context, key workerBinKey, gen uint64) (*warmWorker, bool, error) {
	cmd := exec.Command(key.path, "worker", "--stdio")
	prepareProcess(cmd)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, true, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, true, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		return nil, true, err
	}
	proc := attachProcess(cmd)
	w := &warmWorker{
		key:      key,
		gen:      gen,
		cmd:      cmd,
		proc:     proc,
		stdin:    stdinPipe,
		stdout:   stdoutPipe,
		lines:    make(chan []byte, 128),
		stopRead: make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go func() {
		defer w.proc.close()
		defer close(w.doneCh)
		defer close(w.lines)
		reader := bufio.NewReaderSize(stdoutPipe, 64*1024)
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 {
				cp := append([]byte(nil), bytes.TrimRight(line, "\r\n")...)
				select {
				case w.lines <- cp:
				case <-w.stopRead:
					w.closeStdout()
					_ = cmd.Wait()
					return
				}
			}
			if readErr != nil {
				break
			}
		}
		w.closeStdout()
		_ = cmd.Wait()
	}()

	timer := time.NewTimer(p.handshakeTimeout())
	defer timer.Stop()
	select {
	case line, ok := <-w.lines:
		if !ok {
			w.killAndWait()
			return nil, false, errors.New("worker exited before handshake")
		}
		var hs workerHandshake
		if err := json.Unmarshal(bytes.TrimSpace(line), &hs); err != nil || hs.InferyardWorker != 1 || hs.PID <= 0 {
			w.killAndWait()
			return nil, false, errors.New("invalid worker handshake")
		}
		w.pid = hs.PID
		return w, true, nil
	case <-ctx.Done():
		w.killAndWait()
		return nil, true, ctx.Err()
	case <-timer.C:
		w.killAndWait()
		return nil, true, errors.New("worker handshake timeout")
	}
}
