package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/inferyard"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const serviceProbeTimeout = 15 * time.Second

type ServiceTestResult struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	LatencyMs  int64  `json:"latency_ms"`
	Reply      string `json:"reply,omitempty"`
	Error      string `json:"error,omitempty"`
}

func (s *Service) TestServiceEndpoint(ctx context.Context, baseURL, model string) ServiceTestResult {
	return TestServiceEndpoint(ctx, baseURL, model)
}

func TestServiceEndpoint(ctx context.Context, baseURL, model string) ServiceTestResult {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return ServiceTestResult{Error: "base URL is required"}
	}
	trimmed = localHealthEndpoint(trimmed)
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ServiceTestResult{Error: "invalid base URL"}
	}
	body, err := json.Marshal(map[string]any{
		"model": strings.TrimSpace(model), "messages": []map[string]string{{"role": "user", "content": "Reply OK"}},
		"max_tokens": 16, "temperature": 0,
	})
	if err != nil {
		return ServiceTestResult{Error: err.Error()}
	}
	reqCtx, cancel := context.WithTimeout(ctx, serviceProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, trimmed+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ServiceTestResult{Error: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: serviceProbeTimeout}
	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return ServiceTestResult{LatencyMs: latency, Error: err.Error()}
	}
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if readErr != nil {
		return ServiceTestResult{StatusCode: resp.StatusCode, LatencyMs: latency, Error: readErr.Error()}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return ServiceTestResult{StatusCode: resp.StatusCode, LatencyMs: latency, Error: cmp.Or(msg, fmt.Sprintf("HTTP %d", resp.StatusCode))}
	}
	var parsedResp struct {
		Choices []struct {
			Text    string `json:"text"`
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
			} `json:"message"`
		} `json:"choices"`
	}
	reply := ""
	if json.Unmarshal(raw, &parsedResp) == nil && len(parsedResp.Choices) > 0 {
		msg := parsedResp.Choices[0].Message
		for _, cand := range []string{msg.Content, parsedResp.Choices[0].Text, msg.ReasoningContent, msg.Reasoning} {
			if trimmedCand := strings.TrimSpace(cand); trimmedCand != "" {
				if runes := []rune(trimmedCand); len(runes) > 160 {
					trimmedCand = string(runes[:160]) + "…"
				}
				reply = trimmedCand
				break
			}
		}
	}
	return ServiceTestResult{OK: true, StatusCode: resp.StatusCode, LatencyMs: latency, Reply: reply}
}

func checkEngineHealth(client *http.Client, endpoint string, local bool, family string) bool {
	return checkEngineHealthContext(context.Background(), client, endpoint, local, family)
}

func checkEngineHealthContext(ctx context.Context, client *http.Client, endpoint string, local bool, family string) bool {
	endpoint = localHealthEndpoint(endpoint)
	path := engineHealthPath(local)
	if inferyard.IsStrataServerFamily(family) {
		path = "/health"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	if !inferyard.IsStrataServerFamily(family) {
		return true
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return false
	}
	var payload struct {
		Service string `json:"service"`
		Loaded  *bool  `json:"loaded"`
	}
	return json.Unmarshal(raw, &payload) == nil && payload.Service == "strata" && payload.Loaded != nil && *payload.Loaded
}

func startingProbeInterval(elapsed time.Duration) time.Duration {
	switch {
	case elapsed < 25*time.Millisecond:
		return time.Millisecond
	case elapsed < 100*time.Millisecond:
		return 5 * time.Millisecond
	case elapsed < 300*time.Millisecond:
		return 25 * time.Millisecond
	case elapsed < time.Second:
		return 50 * time.Millisecond
	case elapsed < 5*time.Second:
		return 150 * time.Millisecond
	case elapsed < 15*time.Second:
		return 250 * time.Millisecond
	default:
		return 500 * time.Millisecond
	}
}

func unloadPolystrata(endpoint string) bool {
	client := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest(http.MethodPost, localHealthEndpoint(endpoint)+"/unload", strings.NewReader("{}"))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func engineHealthPath(local bool) string {
	if local {
		return "/v1/models"
	}
	return "/health"
}

func (s *Service) configuredCLIPath(u UserSettings) string {
	path := str(u.InferyardPath)
	if s.paths != nil {
		path = s.paths.CLI
	}
	return cmp.Or(path, "inferyard")
}

func (s *Service) clearServeSupport() {
	s.probeMu.Lock()
	alreadyClear := s.serveProbePath == "" && s.serveProbeVersion == "" && s.serveProbeSize == 0 &&
		s.serveProbeModTime == 0 && s.serveProbeChecked.IsZero() && !s.serveSupported
	if alreadyClear {
		s.probeMu.Unlock()
		return
	}
	s.probeGen++
	s.serveProbePath, s.serveProbeVersion, s.serveProbeSize, s.serveProbeModTime, s.serveProbeChecked, s.serveSupported = "", "", 0, 0, time.Time{}, false
	s.probeMu.Unlock()
	s.savePersistedProbeCache()
}

func (s *Service) setServeSupportLocked(cliPath string, st os.FileInfo, supported bool) {
	s.serveProbePath, s.serveProbeVersion = cliPath, Version
	s.serveProbeSize, s.serveProbeModTime = st.Size(), st.ModTime().UnixNano()
	s.serveProbeChecked, s.serveSupported = time.Now(), supported
}

func (s *Service) cachedServeSupportLocked(cliPath string, st os.FileInfo) (bool, bool) {
	if s.serveProbeChecked.IsZero() || s.serveProbePath != cliPath || s.serveProbeVersion != Version ||
		s.serveProbeSize != st.Size() || s.serveProbeModTime != st.ModTime().UnixNano() {
		return false, false
	}
	if !s.serveSupported && time.Since(s.serveProbeChecked) >= probeTTL {
		return false, false
	}
	return s.serveSupported, true
}

func (s *Service) lookupCachedServeSupport(cliPath string) (os.FileInfo, error, bool, bool) {
	st, err := os.Stat(cliPath)
	if err != nil {
		return nil, err, false, false
	}
	s.probeMu.Lock()
	ok, cached := s.cachedServeSupportLocked(cliPath, st)
	s.probeMu.Unlock()
	return st, nil, ok, cached
}

func (s *Service) ServeSupported(ctx context.Context) bool {
	u := s.userSettings()
	found, lookErr := exec.LookPath(s.configuredCLIPath(u))
	if lookErr != nil {
		s.clearServeSupport()
		return false
	}
	absPath, _ := filepath.Abs(found)
	st, statErr, ok, cached := s.lookupCachedServeSupport(absPath)
	if cached {
		return ok
	}
	p := s.probe(u)
	if p.Status != "ok" || p.Path == nil || *p.Path == "" {
		if statErr == nil && ctx.Err() == nil {
			s.probeMu.Lock()
			s.setServeSupportLocked(absPath, st, false)
			s.probeMu.Unlock()
		} else {
			s.clearServeSupport()
		}
		return false
	}
	return s.checkServeSupported(ctx, *p.Path)
}

func (s *Service) checkServeSupported(ctx context.Context, cliPath string) bool {
	if _, _, ok, cached := s.lookupCachedServeSupport(cliPath); cached {
		return ok
	}
	s.serveProbeExecMu.Lock()
	defer s.serveProbeExecMu.Unlock()
	st, statErr, ok, cached := s.lookupCachedServeSupport(cliPath)
	if cached {
		return ok
	}
	s.probeMu.Lock()
	gen := s.probeGen
	s.probeMu.Unlock()
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := s.exec(probeCtx, cliPath, "--schema", "serve_plan")
	supported := err == nil && out.ExitCode == 0 && inferyard.SupportsServePlanSchema(out.Stdout)
	if probeCtx.Err() == nil && statErr == nil {
		saved := false
		s.probeMu.Lock()
		if s.probeGen == gen {
			s.setServeSupportLocked(cliPath, st, supported)
			saved = supported
		}
		s.probeMu.Unlock()
		if saved {
			s.savePersistedProbeCache()
		}
	}
	return supported
}

func (s *Service) resolveServeCLI(ctx context.Context, u UserSettings) (string, *ApiError) {
	found, err := exec.LookPath(s.configuredCLIPath(u))
	if err != nil {
		s.clearServeSupport()
		return "", Err("cli_unavailable")
	}
	absPath, _ := filepath.Abs(found)
	if st, statErr := os.Stat(absPath); statErr == nil {
		s.probeMu.Lock()
		fingerprintOK := s.serveSupported && s.serveProbePath == absPath && s.serveProbeVersion == Version &&
			s.serveProbeSize == st.Size() && s.serveProbeModTime == st.ModTime().UnixNano()
		s.probeMu.Unlock()
		if fingerprintOK {
			s.prewarmCLI(absPath)
			return absPath, nil
		}
	}
	p := s.probe(u)
	if p.Status != "ok" || p.Path == nil || *p.Path == "" {
		s.clearServeSupport()
		return "", cliProbeError(p)
	}
	if !s.checkServeSupported(ctx, *p.Path) {
		if ctx.Err() != nil {
			return "", Err("cancelled")
		}
		return "", cliOutdatedError(p.Version)
	}
	return *p.Path, nil
}

func polystrataCachedConfigValid(cfgPath, serveDir string) bool {
	if cfgPath == "" || !isRegularNonSymlink(cfgPath) {
		return false
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false
	}
	var doc struct {
		Log string `json:"log"`
	}
	return json.Unmarshal(raw, &doc) == nil && strings.TrimSpace(doc.Log) != "" &&
		normalizedPath(doc.Log) == normalizedPath(filepath.Join(serveDir, "strata-engine.log"))
}

func loadCachedStandalonePlan(planPath, modelPath string, eng registryEntry, contextSize int64) (Startup, string, int, bool) {
	if !isRegularNonSymlink(planPath) {
		return Startup{}, "", 0, false
	}
	raw, err := os.ReadFile(planPath)
	if err != nil {
		return Startup{}, "", 0, false
	}
	plan, err := inferyard.ParseServePlan(raw)
	if err != nil {
		return Startup{}, "", 0, false
	}
	wantLocal := eng.installation != ""
	if plan.Local != wantLocal || plan.ContextSize != contextSize || normalizedPath(plan.ModelPath) != normalizedPath(modelPath) || (wantLocal && eng.family != "" && plan.Family != eng.family) {
		return Startup{}, "", 0, false
	}
	wantExe, ok := expectedEngineExecutable(eng)
	if !ok || (wantLocal && filepath.Clean(plan.Argv[0]) != filepath.Clean(wantExe)) || (!wantLocal && normalizedPath(plan.Argv[0]) != normalizedPath(wantExe)) {
		return Startup{}, "", 0, false
	}
	if info, err := os.Stat(plan.Argv[0]); err != nil || info.IsDir() {
		return Startup{}, "", 0, false
	}
	for _, arg := range plan.Argv[1:] {
		if strings.HasSuffix(strings.ReplaceAll(arg, "\\", "/"), "/data/local_engine/bootstrap.py") {
			return Startup{}, "", 0, false
		}
	}
	if inferyard.IsStrataServerFamily(plan.Family) {
		if cfgPath, _, _ := findConfigArg(plan.Argv[1:]); !polystrataCachedConfigValid(cfgPath, filepath.Dir(planPath)) {
			return Startup{}, "", 0, false
		}
	}
	startup := servePlanToStartup(plan)
	host, port, apiErr := validateStartup(startup)
	if apiErr != nil {
		return Startup{}, "", 0, false
	}
	return startup, host, port, true
}

func rewriteStartupPort(startup Startup, newPort int) (Startup, bool) {
	if newPort <= 0 || newPort > 65535 {
		return Startup{}, false
	}
	host, _, apiErr := validateStartup(startup)
	if apiErr != nil {
		return Startup{}, false
	}
	rewritten := startup
	rewritten.Args = replaceOrAppendFlag(startup.Args, []string{"--port"}, "--port", strconv.Itoa(newPort))
	rewritten.Endpoint = "http://" + net.JoinHostPort(host, strconv.Itoa(newPort))
	_, port, err := validateStartup(rewritten)
	return rewritten, err == nil && port == newPort
}

func acquireProcessPortForStart(port, reservedPort int) (int, func(), *ApiError) {
	if reservedPort == port && port > 0 {
		return port, func() {}, nil
	}
	if !claimProcessPort(port) {
		return 0, nil, portInUseError(port)
	}
	released := false
	return port, func() {
		if !released {
			released = true
			releaseProcessPort(port)
		}
	}, nil
}

func (s *Service) releaseReservedPort(port int) {
	if port <= 0 {
		return
	}
	s.mu.Lock()
	owned := s.reservedPorts[port]
	delete(s.reservedPorts, port)
	s.mu.Unlock()
	if owned {
		releaseProcessPort(port)
	}
}

func (s *Service) tryReservePort(bindHost string, port int) bool {
	if port <= 0 || port > 65535 || !claimProcessPort(port) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.occupiedPortsLocked()[port] || checkBindPortAvailable(bindHost, port) != nil {
		releaseProcessPort(port)
		return false
	}
	s.reservedPorts[port] = true
	return true
}

func (s *Service) reserveStandalonePort(bindHost string, requestedPort int) (int, *ApiError) {
	if requestedPort > 0 {
		if !s.tryReservePort(bindHost, requestedPort) {
			return 0, portInUseError(requestedPort)
		}
		return requestedPort, nil
	}
	exclude := map[int]bool{}
	for range 16 {
		s.mu.Lock()
		for p := range s.occupiedPortsLocked() {
			exclude[p] = true
		}
		s.mu.Unlock()
		addProcessReservedPorts(exclude)
		port, err := ChooseFreePortExcluding(bindHost, DefaultBenchmarkPort, exclude)
		if err != nil {
			return 0, portInUseError(0)
		}
		if !claimProcessPort(port) {
			exclude[port] = true
			continue
		}
		s.mu.Lock()
		if !s.occupiedPortsLocked()[port] {
			s.reservedPorts[port] = true
			s.mu.Unlock()
			return port, nil
		}
		s.mu.Unlock()
		releaseProcessPort(port)
		exclude[port] = true
	}
	return 0, portInUseError(0)
}
