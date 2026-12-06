package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type PolystrataModelRequest struct {
	CatalogID    string `json:"catalog_id,omitempty"`
	Title        string `json:"title,omitempty"`
	Family       string `json:"family"`
	Model        string `json:"model"`
	Context      int    `json:"context,omitempty"`
	Backend      string `json:"backend,omitempty"`
	ModelSource  string `json:"model_source,omitempty"`
	Installation string `json:"installation,omitempty"`
	DataDir      string `json:"data_dir,omitempty"`
	TotalBytes   int64  `json:"total_bytes,omitempty"`
}

func validatePolystrataModelRequest(req PolystrataModelRequest) *ApiError {
	if strings.TrimSpace(req.Family) == "" || strings.TrimSpace(req.Model) == "" {
		return Err("invalid_request")
	}
	return validatePolystrataCommon(req.Context, req.Backend, req.ModelSource,
		[]string{req.Family, req.Model, req.Title, req.CatalogID},
		[]string{req.Installation, req.DataDir},
	)
}

func polystrataModelDisplayName(req PolystrataModelRequest) string {
	if title := strings.TrimSpace(req.Title); title != "" {
		return title
	}
	return strings.Join([]string{"PolyStrata", strings.TrimSpace(req.Family), strings.TrimSpace(req.Model)}, " · ")
}

func samePolystrataModelRequest(a, b *PolystrataModelRequest) bool {
	if a == nil || b == nil {
		return a == b
	}
	return strings.EqualFold(strings.TrimSpace(a.Family), strings.TrimSpace(b.Family)) &&
		strings.EqualFold(strings.TrimSpace(a.Model), strings.TrimSpace(b.Model)) &&
		strings.TrimSpace(a.Installation) == strings.TrimSpace(b.Installation)
}

func newPolystrataModelEntry(req PolystrataModelRequest, state, instPath, dataDir string, cancel context.CancelFunc, apiErr *ApiError) *downloadEntry {
	reqCopy := req
	var totalBytes *int64
	if req.TotalBytes > 0 {
		totalBytes = ptr(req.TotalBytes)
	}
	var instPtr *string
	if trimmed := strings.TrimSpace(instPath); trimmed != "" {
		instPtr = ptr(trimmed)
	}
	ts := now()
	task := DownloadTask{
		Kind: "polystrata_model", DisplayName: polystrataModelDisplayName(req), TaskId: uuid(),
		State: state, Stage: "preflight", ModelSource: strings.TrimSpace(req.ModelSource),
		SourceUrl: "polystrata://" + strings.TrimSpace(req.Family) + "/" + strings.TrimSpace(req.Model),
		OutName:   sanitizeEngineUpdateOutName("polystrata", strings.TrimSpace(req.Family)+"-"+strings.TrimSpace(req.Model)),
		OutDir:    strings.TrimSpace(dataDir), TotalBytes: totalBytes, InstallationPath: instPtr, StartedAt: ts, Error: apiErr,
	}
	if apiErr != nil {
		task.FinishedAt = ptr(ts)
	}
	return &downloadEntry{Task: task, cancel: cancel, polystrataModel: &reqCopy, dataDir: strings.TrimSpace(dataDir)}
}

func (s *Service) findInstalledPolystrataInstallation() (instPath, dataDir string) {
	reg := s.registry()
	checks := s.EngineChecks()
	var fallbackInst, fallbackData string
	for _, entry := range reg.engines {
		if entry.engine.Family != "polystrata" || strings.TrimSpace(entry.installation) == "" {
			continue
		}
		declWorkDir, declDataDir := readPolystrataInstallDirs(entry.installation)
		resolvedData := strings.TrimSpace(declDataDir)
		if resolvedData == "" || !filepath.IsAbs(resolvedData) {
			instDir := strings.TrimSpace(declWorkDir)
			if instDir == "" {
				instDir = filepath.Dir(entry.installation)
			}
			resolvedData = existingPolystrataDataDir(instDir)
		}
		if elig, ok := checks.Engines[entry.engine.Name]; ok && elig.State == EngineCheckEligible {
			return entry.installation, resolvedData
		}
		if fallbackInst == "" {
			fallbackInst, fallbackData = entry.installation, resolvedData
		}
	}
	return fallbackInst, fallbackData
}

func (s *Service) CreatePolystrataModelAcquire(req PolystrataModelRequest) (DownloadTask, *ApiError) {
	if failure := validatePolystrataModelRequest(req); failure != nil {
		return DownloadTask{}, failure
	}
	u := s.userSettings()
	if strings.TrimSpace(req.ModelSource) == "" {
		req.ModelSource = NormalizeDownloadSource(u.DownloadSource)
	}
	instPath := strings.TrimSpace(req.Installation)
	dataDir := strings.TrimSpace(req.DataDir)
	if instPath == "" {
		var detectedData string
		instPath, detectedData = s.findInstalledPolystrataInstallation()
		if dataDir == "" {
			dataDir = detectedData
		}
	}
	if instPath == "" {
		reqBackend := strings.ToLower(strings.TrimSpace(req.Backend))
		if reqBackend == "" || reqBackend == "auto" {
			if detected := detectPolystrataBackendFromSnapshot(s.Device().Snapshot); detected != "" {
				reqBackend, req.Backend = detected, detected
			}
		}
		if spec, ok := defaultPolystrataPrebuilt(CurrentPlatform()); ok && (reqBackend == "" || reqBackend == "auto" || reqBackend == spec.Backend) {
			reqCopy := req
			return s.createPolystrataSetup(PolystrataSetupRequest{
				EngineOnly: true, DisplayVersion: polystrataPinnedTag, Backend: strings.TrimSpace(req.Backend), DataDir: dataDir,
			}, sanitizeEngineUpdateOutName("polystrata", polystrataPinnedTag), nil, &reqCopy)
		}
		return s.createPolystrataSetup(PolystrataSetupRequest{
			Family: strings.TrimSpace(req.Family), Model: strings.TrimSpace(req.Model),
			Context: req.Context, Backend: strings.TrimSpace(req.Backend), ModelSource: strings.TrimSpace(req.ModelSource), DataDir: dataDir,
		}, "", nil, nil)
	}
	req.Installation = instPath
	if dataDir == "" {
		_, declData := readPolystrataInstallDirs(instPath)
		if trimmed := strings.TrimSpace(declData); trimmed != "" && filepath.IsAbs(trimmed) {
			dataDir = trimmed
		}
	}
	dataDir = s.resolveManagedDataDir(u, dataDir, filepath.Dir(instPath), "polystrata-data", "PolyStrata-data")
	req.DataDir = dataDir
	p := s.probe(u)
	if p.Status != "ok" {
		return DownloadTask{}, cliProbeError(p)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if existing, found := s.activePolystrataSetupLocked(); found {
		if existing.Task.Kind == "polystrata_model" && samePolystrataModelRequest(existing.polystrataModel, &req) {
			return clone(existing.Task), nil
		}
		return DownloadTask{}, Conflict("polystrata_setup_active")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d := newPolystrataModelEntry(req, "downloading", instPath, dataDir, cancel, nil)
	snap := s.registerDownloadLocked(d)
	go s.runPolystrataModelAcquire(ctx, *p.Path, d)
	return snap, nil
}

func (s *Service) recordFailedPolystrataModelTask(req PolystrataModelRequest, apiErr *ApiError) {
	if apiErr == nil {
		return
	}
	d := newPolystrataModelEntry(req, "failed", req.Installation, req.DataDir, nil, apiErr)
	s.mu.Lock()
	s.registerDownloadLocked(d)
	s.mu.Unlock()
}

func polystrataModelAcquireArgs(req *PolystrataModelRequest, dataDir, proxy string) []string {
	args := []string{
		"model", "acquire-polystrata",
		"--installation", strings.TrimSpace(req.Installation),
		"--family", strings.TrimSpace(req.Family),
		"--model", strings.TrimSpace(req.Model),
		"--data-dir", dataDir,
		"--progress-stream",
	}
	if req.Context > 0 {
		args = append(args, "--context", strconv.Itoa(req.Context))
	}
	if v := strings.TrimSpace(req.Backend); v != "" {
		args = append(args, "--backend", v)
	}
	if v := strings.TrimSpace(req.ModelSource); v != "" {
		args = append(args, "--model-source", v)
	}
	if proxy != "" {
		args = append(args, "--proxy-origin", proxy)
	}
	return args
}

func (s *Service) runPolystrataModelAcquire(ctx context.Context, binary string, d *downloadEntry) {
	defer d.cancel()
	var streamSeen atomic.Bool
	args := polystrataModelAcquireArgs(d.polystrataModel, d.dataDir, s.downloadProxy())
	execCtx := inferyard.WithDrainGrace(ctx, 8*time.Second)
	if uvDir := s.polystrataUVDir(); uvDir != "" {
		execCtx = inferyard.WithPrependedPath(execCtx, uvDir)
	}
	out, execErr := s.execStream(execCtx, s.newStderrProgressHandler(d, &streamSeen), binary, args...)
	if out.ExitCode == inferyard.ExitComplete && execErr == nil && ctx.Err() == nil {
		cr, parseErr := inferyard.Parse(out.Stdout)
		var details struct {
			InstallationPath string `json:"installation_path"`
			ModelConfigPath  string `json:"model_config_path"`
			LogPath          string `json:"log_path"`
		}
		if parseErr == nil && json.Unmarshal(cr.Details, &details) == nil && details.ModelConfigPath != "" {
			cfgPath := details.ModelConfigPath
			if c, err := canonical(cfgPath); err == nil {
				cfgPath = c
			}
			instPath := details.InstallationPath
			if instPath != "" {
				if c, err := canonical(instPath); err == nil {
					instPath = c
				}
			}
			s.mu.Lock()
			d.Task.FinishedAt = ptr(now())
			d.Task.State, d.Task.Stage, d.Task.Percent = "done", "", ptr(100.0)
			d.Task.ModelConfigPath = ptr(cfgPath)
			if instPath != "" {
				d.Task.InstallationPath = ptr(instPath)
			}
			if details.LogPath != "" && isRegularNonSymlink(details.LogPath) {
				d.Task.LogPath = ptr(details.LogPath)
			}
			taskSnap := clone(d.Task)
			s.mu.Unlock()
			s.Bus.Publish("download.state", map[string]any{"task": taskSnap})
			go func() { _ = s.RefreshAssets() }()
			return
		}
	}
	s.finishSetupFailure(ctx, d, out, execErr, "", true)
}
