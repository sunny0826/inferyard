package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"inferyard/studio/internal/l10n"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	maxEngineLogTailBytes     = 64 * 1024
	defaultEngineLogTailLines = 20
)

var openPathFunc = func(cmd string, args ...string) error { return exec.Command(cmd, args...).Start() }

func (s *Service) configuredWorkspace() string {
	if s == nil {
		return ""
	}
	if u := s.userSettings(); u.WorkspaceRoot != nil && *u.WorkspaceRoot != "" {
		return *u.WorkspaceRoot
	}
	if s.paths != nil && s.paths.Workspace != "" {
		return s.paths.Workspace
	}
	return ""
}

func (s *Service) ResolveEngineLogPath(logPath string) (string, error) {
	if s == nil {
		return "", errors.New("service unavailable")
	}
	if strings.TrimSpace(logPath) == "" || strings.ContainsRune(logPath, 0) {
		return "", errors.New("invalid log path")
	}
	if workspace := s.configuredWorkspace(); workspace != "" {
		return Resolve(filepath.Join(workspace, "logs"), logPath)
	}
	if !filepath.IsAbs(logPath) {
		if w := workspaceRoot(s.userSettings()); w != nil && *w != "" {
			return Resolve(filepath.Join(*w, "logs"), logPath)
		}
		return "", errors.New("invalid log path")
	}
	return filepath.Clean(logPath), nil
}

func (s *Service) EngineLogTail(logPath string, maxLines int) (string, error) {
	resolved, err := s.ResolveEngineLogPath(logPath)
	if err != nil {
		return "", err
	}
	return ReadLogTail(resolved, maxLines)
}

func readLogTailWindow(logPath string) (string, error) {
	if strings.TrimSpace(logPath) == "" || strings.ContainsRune(logPath, 0) {
		return "", errors.New("invalid log path")
	}
	f, err := os.Open(logPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("log path is not a regular file")
	}
	size := info.Size()
	if size == 0 {
		return "", nil
	}
	truncated := size > maxEngineLogTailBytes
	if truncated {
		if _, err := f.Seek(size-maxEngineLogTailBytes, io.SeekStart); err != nil {
			return "", err
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxEngineLogTailBytes))
	if err != nil {
		return "", err
	}
	if truncated {
		if idx := bytes.IndexByte(raw, '\n'); idx >= 0 && len(bytes.TrimSpace(raw[idx+1:])) > 0 {
			raw = raw[idx+1:]
		} else {
			for len(raw) > 0 && raw[0]&0xC0 == 0x80 {
				raw = raw[1:]
			}
		}
	}
	return string(raw), nil
}

func ReadLogTail(logPath string, maxLines int) (string, error) {
	if maxLines <= 0 {
		maxLines = defaultEngineLogTailLines
	}
	window, err := readLogTailWindow(logPath)
	if err != nil || window == "" {
		return "", err
	}
	rawLines := strings.Split(strings.ReplaceAll(window, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n"), nil
}

func openOSCommand(goos string) (string, error) {
	if cmd, ok := map[string]string{"darwin": "open", "windows": "explorer", "linux": "xdg-open"}[goos]; ok {
		return cmd, nil
	}
	return "", fmt.Errorf("unsupported platform: %s", goos)
}

func OpenPathInOS(path string) error {
	if strings.TrimSpace(path) == "" || strings.ContainsRune(path, 0) {
		return errors.New("invalid path")
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	cmd, err := openOSCommand(runtime.GOOS)
	if err != nil {
		return err
	}
	return openPathFunc(cmd, path)
}

func (s *Service) monitorEngine(e *engineEntry, endpoint string) {
	defer close(e.done)
	var releaseOnce sync.Once
	releasePort := func() {
		if e.processPort > 0 {
			releaseOnce.Do(func() { releaseProcessPort(e.processPort) })
		}
	}
	defer releasePort()
	defer e.logFile.Close()
	waitCh := make(chan error, 1)
	go func() { waitCh <- e.cmd.Wait() }()
	health := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 2}}
	defer health.CloseIdleConnections()
	probeCtx, cancelProbe := context.WithCancel(context.Background())
	defer cancelProbe()
	probeCh, probeInFlight := make(chan bool, 1), false
	startedAt := time.Now()
	deadline := startedAt.Add(s.engineStartTimeout())
	probeInterval := time.Millisecond
	ticker, treeTicker := time.NewTicker(probeInterval), time.NewTicker(500*time.Millisecond)
	defer ticker.Stop()
	defer treeTicker.Stop()
	var lastMemSample time.Time
	launchProbe := func(local bool, family string) {
		probeInFlight = true
		go func() { probeCh <- checkEngineHealthContext(probeCtx, health, endpoint, local, family) }()
	}
	s.mu.Lock()
	if e.state.State == "starting" {
		launchProbe(e.state.Local, e.family)
	}
	s.mu.Unlock()
	finish := func(state string, err *ApiError) {
		treeErr := s.finishEngineTree(e)
		var removeErr error
		if treeErr == nil {
			removeErr = removeEngineOwner(e.ownerPath, e.owner)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if treeErr != nil {
			state, err = "failed", treeErr
			s.recordOrphanFromEntryLocked(e, err)
		} else if removeErr != nil {
			state, err = "failed", &ApiError{Code: "engine_owner_remove_failed", Message: l10n.TR("core.engine.err.exited_owner_remove_failed")}
			s.recordOrphanFromEntryLocked(e, err)
		}
		e.state.State, e.state.Error = state, err
		releasePort()
		s.publishEngineLocked(e)
	}
	handleTimeout := func() bool {
		s.mu.Lock()
		if e.state.State != "starting" {
			s.mu.Unlock()
			return false
		}
		timedOut, logPath := time.Now().After(deadline) && !s.closing, e.state.LogPath
		if timedOut {
			s.stopEngineLocked(e)
		}
		s.mu.Unlock()
		if !timedOut {
			return false
		}
		cancelProbe()
		s.terminateEngine(e, waitCh)
		timeoutErr := &ApiError{Code: "engine_start_timeout", Message: l10n.TR("core.engine.err.start_timeout")}
		if logPath != "" {
			if rawTail, tailErr := readLogTailWindow(logPath); tailErr == nil {
				if tail := summarizeLogTail(rawTail, 8); tail != "" {
					timeoutErr.Details = map[string]any{"log_tail": tail}
				}
			}
		}
		finish("failed", timeoutErr)
		return true
	}
	for {
		select {
		case <-e.detach:
			cancelProbe()
			return
		case <-e.stop:
			cancelProbe()
			s.terminateEngine(e, waitCh)
			finish("stopped", nil)
			return
		case waitErr := <-waitCh:
			cancelProbe()
			s.mu.Lock()
			stopping, logPath := e.state.State == "stopping", e.state.LogPath
			s.mu.Unlock()
			if stopping {
				finish("stopped", nil)
				return
			}
			var exitCode *int
			if e.cmd != nil && e.cmd.ProcessState != nil {
				exitCode = ptr(e.cmd.ProcessState.ExitCode())
			} else if ee := (*exec.ExitError)(nil); errors.As(waitErr, &ee) {
				exitCode = ptr(ee.ExitCode())
			}
			exitErr := &ApiError{Code: "engine_exited", Message: l10n.TR("core.engine.err.exited")}
			if logPath != "" {
				if rawTail, tailErr := readLogTailWindow(logPath); tailErr == nil {
					details := map[string]any{}
					if tail := summarizeLogTail(rawTail, 8); tail != "" {
						details["log_tail"] = tail
					}
					if hint := detectServiceExitHint(extractCleanTailLines(rawTail, exitNoticeLogTailLines)); hint != "" {
						details["exit_hint"] = hint
					}
					if len(details) > 0 {
						exitErr.Details = details
					}
				}
			}
			_ = s.recordUnexpectedStandaloneExit(e, exitCode)
			finish("failed", exitErr)
			return
		case <-treeTicker.C:
			if e.state.Local {
				_ = s.refreshEntryTree(e)
			}
		case healthy := <-probeCh:
			probeInFlight = false
			s.mu.Lock()
			if e.state.State != "starting" {
				s.mu.Unlock()
				continue
			}
			if healthy {
				e.wasHealthy, e.state.State = true, "running"
				s.publishEngineLocked(e)
				s.mu.Unlock()
				if probeInterval != time.Second {
					probeInterval = time.Second
					ticker.Reset(probeInterval)
				}
				s.maybeSampleRuntimeMemory(e, &lastMemSample, true)
				continue
			}
			s.mu.Unlock()
			if handleTimeout() {
				return
			}
			if next := startingProbeInterval(time.Since(startedAt)); next != probeInterval {
				probeInterval = next
				ticker.Reset(probeInterval)
			}
		case <-ticker.C:
			s.mu.Lock()
			starting, local, family := e.state.State == "starting", e.state.Local, e.family
			s.mu.Unlock()
			if !starting {
				if probeInterval != time.Second {
					probeInterval = time.Second
					ticker.Reset(probeInterval)
				}
				s.maybeSampleRuntimeMemory(e, &lastMemSample, false)
				continue
			}
			if !probeInFlight {
				launchProbe(local, family)
			}
		}
	}
}
