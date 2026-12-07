package core

import (
	"cmp"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const DefaultBenchmarkPort = 48857

var (
	reservePortFunc        = listenLoopbackPort
	reservePortOnHostFunc  = listenPortOnHost
	processReservedPortsMu sync.Mutex
	processReservedPorts   = map[int]bool{}
	errCodeMsgKey          = map[string]string{
		"invalid_request":       "core.err.invalid_request",
		"not_found":             "core.err.not_found",
		"conflict":              "core.err.conflict",
		"cli_blocked":           "core.err.cli_blocked",
		"internal_error":        "core.err.internal_error",
		"cli_error":             "core.err.cli_error",
		"cli_unavailable":       "core.err.cli_unavailable",
		"cli_outdated":          "core.err.cli_outdated",
		"node_offline":          "core.err.node_offline",
		"node_platform_unknown": "core.err.node_platform_unknown",
		"remote_rpc_failed":     "core.err.remote_rpc_failed",
	}
)

func Err(code string) *ApiError {
	if code == "output_name_exhausted" {
		return &ApiError{Code: code, Message: l10n.TR("core.err.output_name_exhausted")}
	}
	msg := ""
	if key, ok := errCodeMsgKey[code]; ok {
		msg = l10n.TR(key)
	}
	return &ApiError{Code: code, Message: msg, Limitations: []string{}}
}

func Conflict(reason string) *ApiError {
	e := Err("conflict")
	e.Details = map[string]any{"reason": reason}
	if reason == "output_exists" {
		e.Message = l10n.TR("core.err.output_exists")
	}
	return e
}

func (e *ApiError) Error() string {
	if e == nil {
		return ""
	}
	return cmp.Or(e.Message, e.Code)
}

func exitError(out inferyard.Execution, err error) *ApiError {
	if err != nil {
		return apiErrorWithDetail("internal_error", cmp.Or(summarizeStderr(out.Stderr), sanitizeErrorDetail(err.Error())))
	}
	if out.ExitCode == 0 || out.ExitCode == 3 || out.ExitCode == 130 {
		return nil
	}
	code := "cli_error"
	if out.ExitCode == 2 {
		code = "cli_blocked"
	}
	e := Err(code)
	if r, p := inferyard.Parse(out.Stdout); p == nil {
		populateCLIExecutionError(e, &r, out.Stderr)
	} else {
		populateCLIExecutionError(e, nil, out.Stderr)
	}
	return e
}

func (s *Service) Status() StatusResponse {
	p := s.probe(s.userSettings())
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.activeUpdateWorkloadsLocked()
	return StatusResponse{Status: "ok", Version: Version, Inferyard: p, ActiveRunTasks: int64(w.ActiveRuns), ActiveDownloads: int64(w.ActiveDownloads)}
}

func (s *Service) Device() DeviceResponse { s.mu.Lock(); defer s.mu.Unlock(); return clone(s.device) }

func (s *Service) beginRefreshLocked(flag *bool) (UserSettings, []string, bool, *ApiError) {
	if s.closing || (s.ctx != nil && s.ctx.Err() != nil) {
		return UserSettings{}, nil, false, nil
	}
	if *flag {
		return UserSettings{}, nil, false, Conflict("refresh_in_progress")
	}
	u := clone(s.settings)
	roots := s.allModelsRoots(u)
	if len(roots) == 0 {
		return UserSettings{}, nil, false, Conflict("settings_incomplete")
	}
	*flag = true
	s.postSetupWG.Add(1)
	return u, roots, true, nil
}

func (s *Service) RefreshDevice() *ApiError {
	s.mu.Lock()
	u, roots, ok, apiErr := s.beginRefreshLocked(&s.device.Refreshing)
	if !ok {
		s.mu.Unlock()
		return apiErr
	}
	gen, capturedAt := s.deviceGeneration, now()
	s.mu.Unlock()
	go func() {
		defer s.postSetupWG.Done()
		p := s.probe(u)
		var failure *ApiError
		var snapshot json.RawMessage
		if p.Status != "ok" {
			failure = cliProbeError(p)
		} else {
			out, e := s.exec(s.ctx, *p.Path, append([]string{"device-check", "--json"}, modelsRootCLIArgs(roots)...)...)
			if e != nil {
				failure = Err("internal_error")
			} else if out.ExitCode != 0 && out.ExitCode != 2 {
				failure = cmp.Or(exitError(out, nil), Err("cli_error"))
			} else if r, pe := inferyard.Parse(out.Stdout); pe != nil {
				failure = Err("internal_error")
			} else if _, pe = inferyard.ParseDeviceCheck(r); pe != nil {
				failure = Err("internal_error")
			} else {
				snapshot = r.Details
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if gen != s.deviceGeneration {
			return
		}
		s.device.Refreshing = false
		if failure == nil {
			s.device.Snapshot, s.device.CapturedAt = snapshot, ptr(capturedAt)
		}
		s.device.LastError = failure
		s.Bus.Publish("device.updated", map[string]any{"snapshot": s.device.Snapshot, "captured_at": s.device.CapturedAt, "error": failure})
	}()
	return nil
}

func (s *Service) ConfigDir() string { return filepath.Dir(s.settingsPath) }

func terminal(state string) bool { return state == "done" || state == "failed" || state == "cancelled" }

func claimProcessPort(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	processReservedPortsMu.Lock()
	defer processReservedPortsMu.Unlock()
	if processReservedPorts[port] {
		return false
	}
	processReservedPorts[port] = true
	return true
}

func releaseProcessPort(port int) {
	if port <= 0 {
		return
	}
	processReservedPortsMu.Lock()
	delete(processReservedPorts, port)
	processReservedPortsMu.Unlock()
}

func isProcessPortReserved(port int) bool {
	processReservedPortsMu.Lock()
	defer processReservedPortsMu.Unlock()
	return processReservedPorts[port]
}

func addProcessReservedPorts(exclude map[int]bool) {
	processReservedPortsMu.Lock()
	for p := range processReservedPorts {
		exclude[p] = true
	}
	processReservedPortsMu.Unlock()
}

func listenLoopbackPort(port int) (int, error) { return listenTCPPort("127.0.0.1", port) }

func listenTCPPort(host string, port int) (int, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(cmp.Or(host, "127.0.0.1"), strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, errors.New("unexpected listener address")
	}
	return addr.Port, nil
}

func listenPortOnHost(host string, port int) (int, error) {
	if host == "" || host == "127.0.0.1" || host == "localhost" {
		return reservePortFunc(port)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if port > 0 {
			if _, err := reservePortFunc(port); err != nil {
				return 0, err
			}
			return listenTCPPort(host, port)
		}
		allocated, err := listenTCPPort(host, 0)
		if err != nil {
			return 0, err
		}
		if _, err := reservePortFunc(allocated); err != nil {
			return 0, err
		}
		return allocated, nil
	}
	return listenTCPPort(host, port)
}

func ChooseFreeLoopbackPort(preferred int) (int, error) {
	return ChooseFreePortExcluding("127.0.0.1", preferred, nil)
}

func ChooseFreePortExcluding(host string, preferred int, exclude map[int]bool) (int, error) {
	host = cmp.Or(host, "127.0.0.1")
	if preferred >= 1 && preferred <= 65535 && !exclude[preferred] && !isProcessPortReserved(preferred) {
		if port, err := reservePortOnHostFunc(host, preferred); err == nil && port > 0 && !exclude[port] && !isProcessPortReserved(port) {
			return port, nil
		}
	}
	for range 32 {
		port, err := reservePortOnHostFunc(host, 0)
		if err != nil {
			return 0, err
		}
		if port > 0 && !exclude[port] && !isProcessPortReserved(port) {
			return port, nil
		}
	}
	return 0, errors.New("no free port available")
}

func checkBindPortAvailable(host string, port int) error {
	_, err := reservePortOnHostFunc(cmp.Or(host, "127.0.0.1"), port)
	return err
}

func localHealthEndpoint(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	if host := u.Hostname(); host != "0.0.0.0" && host != "::" {
		return trimmed
	}
	if port := u.Port(); port != "" {
		u.Host = net.JoinHostPort("127.0.0.1", port)
	} else {
		u.Host = "127.0.0.1"
	}
	return u.String()
}

func applyLANAccess(startup Startup, serveDir string, lanAccess bool) (Startup, *ApiError) {
	startup.LANAccess = lanAccess
	targetHost := "127.0.0.1"
	if lanAccess {
		targetHost = "0.0.0.0"
	}
	port := portFromEndpoint(startup.Endpoint)
	if port <= 0 {
		_, port = startupAddress(startup.Args)
	}
	if port > 0 {
		startup.Endpoint = "http://" + net.JoinHostPort(targetHost, strconv.Itoa(port))
	}
	if !lanAccess {
		return startup, nil
	}
	if inferyard.IsStrataServerFamily(startup.Family) {
		if cfgPath, idx, inline := findConfigArg(startup.Args); cfgPath != "" {
			lanCfgPath, err := writePolystrataLANConfig(cfgPath, serveDir, targetHost)
			if err != nil {
				return Startup{}, Err("internal_error")
			}
			args := append([]string(nil), startup.Args...)
			if inline {
				args[idx] = "--config=" + lanCfgPath
			} else if idx+1 < len(args) {
				args[idx+1] = lanCfgPath
			}
			startup.Args = args
		}
		if hasHostArg(startup.Args) {
			startup.Args = replaceOrAppendFlag(startup.Args, []string{"--host"}, "--host", targetHost)
		}
		return startup, nil
	}
	startup.Args = replaceOrAppendFlag(startup.Args, []string{"--host"}, "--host", targetHost)
	return startup, nil
}

func hasHostArg(args []string) bool {
	for _, arg := range args {
		if key, _, _ := strings.Cut(arg, "="); key == "--host" {
			return true
		}
	}
	return false
}

func findConfigArg(args []string) (path string, idx int, inline bool) {
	for i := 0; i < len(args); i++ {
		key, value, isInline := strings.Cut(args[i], "=")
		if key != "--config" {
			continue
		}
		if isInline {
			return strings.TrimSpace(value), i, true
		}
		if i+1 < len(args) {
			return strings.TrimSpace(args[i+1]), i, false
		}
	}
	return "", -1, false
}

func writePolystrataLANConfig(srcPath, serveDir, targetHost string) (string, error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return "", err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", err
	}
	doc["host"] = targetHost
	if server, ok := doc["server"].(map[string]any); ok {
		server["host"] = targetHost
	}
	dstPath := filepath.Join(cmp.Or(serveDir, filepath.Dir(srcPath)), "polystrata-lan.json")
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return dstPath, writeFileAtomicPath(dstPath, encoded, 0o700, 0)
}
