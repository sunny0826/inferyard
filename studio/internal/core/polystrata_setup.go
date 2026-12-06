package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	polystrataPinnedCommit        = "d62dfacbe185dfbb447e79c5fb1091ae189afc64"
	polystrataDefaultSourceURL    = "https://github.com/simplexai-labs/PolyStrata/archive/" + polystrataPinnedCommit + ".tar.gz"
	polystrataDefaultSourceBytes  = int64(50443059)
	polystrataDefaultSourceSHA256 = "7618eb62d56daec9b3d4d41155d5e5c1f90f0b3278616e3cc18a38d87c753dbf"
)

type PolystrataSetupRequest struct {
	EngineOnly     bool   `json:"engine_only,omitempty"`
	DisplayVersion string `json:"display_version,omitempty"`
	Family         string `json:"family,omitempty"`
	Model          string `json:"model,omitempty"`
	Context        int    `json:"context,omitempty"`
	Backend        string `json:"backend,omitempty"`
	ModelSource    string `json:"model_source,omitempty"`
	GGUFPath       string `json:"gguf_path,omitempty"`
	Source         string `json:"source,omitempty"`
	PrebuiltSource string `json:"prebuilt_source,omitempty"`
	PrebuiltSHA256 string `json:"prebuilt_sha256,omitempty"`
	OutName        string `json:"out_name,omitempty"`
	DataDir        string `json:"data_dir,omitempty"`
}

func validatePolystrataCommon(ctxTokens int, backend, modelSource string, texts, absPaths []string) *ApiError {
	if ctxTokens != 0 && (ctxTokens < 1 || ctxTokens > 524288) {
		return Err("invalid_request")
	}
	if backend != "" && !slices.Contains([]string{"auto", "cuda", "hip", "metal"}, backend) {
		return Err("invalid_request")
	}
	if modelSource != "" && !slices.Contains([]string{"auto", "huggingface", "modelscope"}, modelSource) {
		return Err("invalid_request")
	}
	for _, value := range texts {
		if strings.ContainsAny(value, "\x00\r\n") {
			return Err("invalid_request")
		}
	}
	for _, absPath := range absPaths {
		if absPath != "" && (!filepath.IsAbs(absPath) || strings.ContainsAny(absPath, "\x00\r\n")) {
			return Err("invalid_request")
		}
	}
	return nil
}

func validatePolystrataSetupRequest(req PolystrataSetupRequest) *ApiError {
	if req.OutName != "" && !ValidDownloadName(req.OutName) {
		return Err("invalid_request")
	}
	if err := validatePolystrataCommon(req.Context, req.Backend, req.ModelSource,
		[]string{req.Family, req.Model, req.Source, req.PrebuiltSource, req.DisplayVersion},
		[]string{req.GGUFPath, req.DataDir},
	); err != nil {
		return err
	}
	if (req.Source != "" && strings.Contains(req.Source, "://") && !validEngineSource(req.Source)) ||
		(req.PrebuiltSource != "" && strings.Contains(req.PrebuiltSource, "://") && !validEngineSource(req.PrebuiltSource)) ||
		(req.PrebuiltSHA256 != "" && !isHex64(req.PrebuiltSHA256)) {
		return Err("invalid_request")
	}
	return nil
}

func polystrataDisplayName(req PolystrataSetupRequest) string {
	parts := []string{"PolyStrata"}
	if req.EngineOnly {
		if v := strings.TrimSpace(req.DisplayVersion); v != "" {
			parts = append(parts, v)
		}
		return strings.Join(parts, " · ")
	}
	for _, s := range []string{req.Family, req.Model} {
		if v := strings.TrimSpace(s); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, " · ")
}

func samePolystrataRequest(a, b *PolystrataSetupRequest) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.EngineOnly == b.EngineOnly && a.Context == b.Context &&
		strings.TrimSpace(a.Family) == strings.TrimSpace(b.Family) &&
		strings.TrimSpace(a.Model) == strings.TrimSpace(b.Model) &&
		strings.TrimSpace(a.Backend) == strings.TrimSpace(b.Backend) &&
		strings.TrimSpace(a.ModelSource) == strings.TrimSpace(b.ModelSource) &&
		strings.TrimSpace(a.GGUFPath) == strings.TrimSpace(b.GGUFPath) &&
		strings.TrimSpace(a.Source) == strings.TrimSpace(b.Source) &&
		strings.TrimSpace(a.PrebuiltSource) == strings.TrimSpace(b.PrebuiltSource) &&
		strings.TrimSpace(a.OutName) == strings.TrimSpace(b.OutName) &&
		strings.TrimSpace(a.DataDir) == strings.TrimSpace(b.DataDir)
}

func (s *Service) activePolystrataSetupLocked() (*downloadEntry, bool) {
	for _, d := range s.downloads {
		if (d.Task.Kind == "polystrata" || d.Task.Kind == "polystrata_model") && d.Task.State == "downloading" {
			return d, true
		}
	}
	return nil, false
}

func (s *Service) CreatePolystrataSetup(req PolystrataSetupRequest) (DownloadTask, *ApiError) {
	preferredBase := ""
	if req.EngineOnly {
		ver := strings.TrimSpace(req.DisplayVersion)
		if ver == "" && (strings.TrimSpace(req.Source) == "" || strings.TrimSpace(req.Source) == polystrataDefaultSourceURL) {
			ver = polystrataPinnedTag
			req.DisplayVersion = ver
		}
		if ver != "" {
			preferredBase = sanitizeEngineUpdateOutName("polystrata", ver)
		}
	}
	return s.createPolystrataSetup(req, preferredBase, nil, nil)
}

func (s *Service) createPolystrataSetup(req PolystrataSetupRequest, preferredBase string, replaced *replacedEngineTarget, followUp *PolystrataModelRequest) (DownloadTask, *ApiError) {
	return s.createPolystrataSetupWithRetry(req, preferredBase, replaced, followUp, nil)
}

func (s *Service) createPolystrataSetupWithRetry(req PolystrataSetupRequest, preferredBase string, replaced *replacedEngineTarget, followUp *PolystrataModelRequest, retry *downloadRetrySpec) (DownloadTask, *ApiError) {
	if req.EngineOnly {
		reqBackend := strings.ToLower(strings.TrimSpace(req.Backend))
		if reqBackend == "" || reqBackend == "auto" {
			if detected := detectPolystrataBackendFromSnapshot(s.Device().Snapshot); detected != "" {
				reqBackend, req.Backend = detected, detected
			}
		}
		if strings.TrimSpace(req.PrebuiltSource) == "" && (strings.TrimSpace(req.Source) == "" || strings.TrimSpace(req.Source) == polystrataDefaultSourceURL) {
			if spec, ok := defaultPolystrataPrebuilt(CurrentPlatform()); ok && (reqBackend == "" || reqBackend == "auto" || reqBackend == spec.Backend) {
				req.PrebuiltSource, req.PrebuiltSHA256 = spec.URL, spec.SHA256
				if reqBackend == "" {
					req.Backend = spec.Backend
				}
			}
		}
		if strings.TrimSpace(req.PrebuiltSource) == "" || !isHex64(req.PrebuiltSHA256) {
			return DownloadTask{}, &ApiError{Code: "engine_update_manual_required", Message: l10n.TR("core.engine_update.err.manual_required")}
		}
	}
	if failure := validatePolystrataSetupRequest(req); failure != nil {
		return DownloadTask{}, failure
	}
	u, root, cliPath, apiErr := s.prepareDownloadEnv("engine")
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if !req.EngineOnly && strings.TrimSpace(req.ModelSource) == "" {
		req.ModelSource = NormalizeDownloadSource(u.DownloadSource)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if active, found := s.activePolystrataSetupLocked(); found {
		retryMatch := retry != nil && active.retryOf == retry.retryOf
		if active.Task.Kind == "polystrata" && (retryMatch || samePolystrataRequest(active.polystrata, &req)) && filepath.IsAbs(active.Task.OutDir) {
			if _, err := Resolve(root, active.Task.OutDir); err == nil {
				if followUp != nil {
					if active.followUpModel != nil && !samePolystrataModelRequest(active.followUpModel, followUp) {
						return DownloadTask{}, Conflict("polystrata_setup_active")
					}
					if active.followUpModel == nil {
						fc := *followUp
						active.followUpModel = &fc
						active.Task.RequestedSourceUrl = "polystrata://" + strings.TrimSpace(fc.Family) + "/" + strings.TrimSpace(fc.Model)
					}
				}
				return clone(active.Task), nil
			}
		}
		return DownloadTask{}, Conflict("polystrata_setup_active")
	}

	sourceURL := strings.TrimSpace(req.Source)
	if sourceURL == "" {
		sourceURL = polystrataDefaultSourceURL
	}
	var outName, outDir string
	var resume bool
	if retry == nil && !req.EngineOnly && strings.TrimSpace(req.OutName) == "" && strings.TrimSpace(preferredBase) == "" && replaced == nil {
		if existingName, existingDir, ok := existingManagedPolystrataDir(root, u, sourceURL); ok {
			outName, outDir, resume = existingName, existingDir, true
		}
	}
	if outDir == "" {
		base := "polystrata"
		if strings.TrimSpace(preferredBase) != "" && ValidDownloadName(preferredBase) {
			base = preferredBase
		}
		var failure *ApiError
		outName, outDir, resume, _, failure = s.resolveOutputWithRetryLocked(root, "polystrata", u, sourceURL, req.OutName, base, retry)
		if failure != nil {
			return DownloadTask{}, failure
		}
	}
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" && retry != nil {
		dataDir = strings.TrimSpace(retry.dataDir)
	}
	if dataDir == "" && resume {
		dataDir = existingPolystrataDataDir(outDir)
	}
	dataDir = s.resolveManagedDataDir(u, dataDir, outDir, "polystrata-data", "PolyStrata-data")

	reqCopy := req
	var followUpCopy *PolystrataModelRequest
	requestedModelURI := ""
	if followUp != nil {
		fc := *followUp
		followUpCopy = &fc
		requestedModelURI = "polystrata://" + strings.TrimSpace(fc.Family) + "/" + strings.TrimSpace(fc.Model)
	}
	displayName := polystrataDisplayName(req)
	modelSource := strings.TrimSpace(req.ModelSource)
	retryOf := ""
	if retry != nil {
		retryOf = retry.retryOf
		if retry.displayName != "" {
			displayName = retry.displayName
		}
		if retry.modelSource != "" {
			modelSource = retry.modelSource
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d := &downloadEntry{
		Task: DownloadTask{
			Kind: "polystrata", DisplayName: displayName, TaskId: uuid(), State: "downloading", Stage: "preflight",
			ModelSource: modelSource, SourceUrl: sourceURL, RequestedSourceUrl: requestedModelURI,
			OutName: outName, OutDir: outDir, LogPath: ptr(filepath.Join(outDir, ".inferyard-setup.log")), StartedAt: now(),
		},
		cancel: cancel, resume: resume, retryOf: retryOf,
		polystrata: &reqCopy, followUpModel: followUpCopy, dataDir: dataDir, replacedEngine: replaced,
	}
	snap := s.registerDownloadLocked(d)
	go s.runPolystrataSetup(ctx, cliPath, d)
	return snap, nil
}

func polystrataPrepareArgs(outDir, dataDir string, req *PolystrataSetupRequest, resume bool, proxy string) []string {
	args := []string{"engine", "prepare-polystrata", "--out", outDir, "--data-dir", dataDir, "--progress-stream"}
	appendFlag := func(flag, val string) {
		if v := strings.TrimSpace(val); v != "" {
			args = append(args, flag, v)
		}
	}
	if req != nil && req.EngineOnly {
		args = append(args, "--engine-only")
		appendFlag("--prebuilt-source", req.PrebuiltSource)
		appendFlag("--prebuilt-expected-sha256", req.PrebuiltSHA256)
		appendFlag("--backend", req.Backend)
	} else if req != nil {
		appendFlag("--family", req.Family)
		appendFlag("--model", req.Model)
		if req.Context > 0 {
			args = append(args, "--context", strconv.Itoa(req.Context))
		}
		appendFlag("--backend", req.Backend)
		appendFlag("--model-source", req.ModelSource)
		appendFlag("--gguf-path", req.GGUFPath)
	}
	src := ""
	if req != nil {
		src = strings.TrimSpace(req.Source)
	}
	if src == "" || src == polystrataDefaultSourceURL {
		args = append(args, "--source", polystrataDefaultSourceURL, "--expected-sha256", polystrataDefaultSourceSHA256)
	} else {
		args = append(args, "--source", src)
	}
	if resume {
		args = append(args, "--resume")
	}
	if proxy != "" {
		args = append(args, "--proxy-origin", proxy)
	}
	return args
}

func (s *Service) polystrataUVDir() string {
	toolsDir := ""
	if strings.TrimSpace(s.settingsPath) != "" {
		toolsDir = filepath.Join(filepath.Dir(s.settingsPath), "tools")
	}
	uvPath := FindUV(toolsDir)
	if uvPath == "" {
		return ""
	}
	uvDir := filepath.Dir(uvPath)
	if inferyard.PathContainsDir(os.Getenv("PATH"), uvDir) {
		return ""
	}
	return uvDir
}

func (s *Service) runPolystrataSetup(ctx context.Context, binary string, d *downloadEntry) {
	defer d.cancel()
	var streamSeen atomic.Bool
	args := polystrataPrepareArgs(d.Task.OutDir, d.dataDir, d.polystrata, d.resume, s.downloadProxy())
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
		if parseErr == nil && json.Unmarshal(cr.Details, &details) == nil && details.InstallationPath != "" {
			followUp := d.followUpModel
			s.finishInstalledEngineSetup(ctx, d, details.InstallationPath, details.ModelConfigPath, details.LogPath,
				func(instPath string) {
					s.cleanupReplacedManagedPolystrataEngine(d.replacedEngine, instPath)
					s.VerifyEngines()
				},
				func(instPath string) {
					_ = s.RefreshAssets()
					s.publishEngineUpdatesEvent(false)
					if followUp != nil {
						nextReq := *followUp
						nextReq.Installation = instPath
						if _, err := s.CreatePolystrataModelAcquire(nextReq); err != nil {
							s.recordFailedPolystrataModelTask(nextReq, err)
						}
					}
				},
			)
			return
		}
	}
	s.finishSetupFailure(ctx, d, out, execErr, ".inferyard-setup.log", true)
}

func (s *Service) finishInstalledEngineSetup(ctx context.Context, d *downloadEntry, rawInstPath, rawModelCfgPath, logPath string, onRegistered func(instPath string), onDoneAsync func(instPath string)) {
	s.applyTransferProgress(d, transferProgressLine{
		Stage: "verifying_installation", Step: ptr(4), StepTotal: ptr(4),
		Detail: ptr(l10n.TR("core.polystrata.setup.verifying_installation")),
	})
	_, regErr := s.RegisterEngineInstallation(ctx, rawInstPath)
	instPath := rawInstPath
	if c, err := canonical(instPath); err == nil {
		instPath = c
	}
	if regErr == nil && onRegistered != nil {
		onRegistered(instPath)
	}
	s.mu.Lock()
	d.Task.FinishedAt = ptr(now())
	if logPath != "" {
		d.Task.LogPath = ptr(logPath)
	}
	d.Task.InstallationPath = ptr(instPath)
	if rawModelCfgPath != "" {
		cfgPath := rawModelCfgPath
		if c, err := canonical(cfgPath); err == nil {
			cfgPath = c
		}
		d.Task.ModelConfigPath = ptr(cfgPath)
	}
	switch {
	case regErr == nil:
		d.Task.State, d.Task.Stage, d.Task.Percent, d.Task.EnginePath = "done", "", ptr(100.0), ptr(instPath)
	case ctx.Err() != nil:
		d.Task.State = "cancelled"
	default:
		d.Task.State, d.Task.Error = "failed", regErr
	}
	doneOK := d.Task.State == "done"
	taskSnap := clone(d.Task)
	s.mu.Unlock()
	s.Bus.Publish("download.state", map[string]any{"task": taskSnap})
	if doneOK && onDoneAsync != nil {
		go onDoneAsync(instPath)
	}
}

func (s *Service) finishSetupFailure(ctx context.Context, d *downloadEntry, out inferyard.Execution, execErr error, fallbackLogName string, parseBlockers bool) {
	s.mu.Lock()
	var parsedBlockers []map[string]any
	if parseBlockers {
		if cr, err := inferyard.Parse(out.Stdout); err == nil {
			var errDetails struct {
				LogPath  string `json:"log_path"`
				Blockers []struct {
					Code          string  `json:"code"`
					Message       string  `json:"message"`
					FixCommand    *string `json:"fix_command"`
					RequiredBytes *int64  `json:"required_bytes"`
					FreeBytes     *int64  `json:"free_bytes"`
				} `json:"blockers"`
			}
			if json.Unmarshal(cr.Details, &errDetails) == nil {
				if errDetails.LogPath != "" {
					d.Task.LogPath = ptr(errDetails.LogPath)
				}
				for _, b := range errDetails.Blockers {
					if strings.TrimSpace(b.Code) == "" {
						continue
					}
					entry := map[string]any{"code": b.Code, "message": b.Message}
					if b.FixCommand != nil && strings.TrimSpace(*b.FixCommand) != "" {
						entry["fix_command"] = *b.FixCommand
					}
					if b.RequiredBytes != nil {
						entry["required_bytes"] = *b.RequiredBytes
					}
					if b.FreeBytes != nil {
						entry["free_bytes"] = *b.FreeBytes
					}
					parsedBlockers = append(parsedBlockers, entry)
				}
			}
		}
	}
	if fallbackLogName != "" && d.Task.LogPath == nil && d.Task.OutDir != "" {
		d.Task.LogPath = ptr(filepath.Join(d.Task.OutDir, fallbackLogName))
	}
	if d.Task.LogPath != nil && !isRegularNonSymlink(*d.Task.LogPath) {
		d.Task.LogPath = nil
	}
	s.finishDownloadLocked(ctx, d, out, execErr, func(inferyard.CommandResult, error) bool { return false })
	if len(parsedBlockers) > 0 && d.Task.Error != nil {
		if d.Task.Error.Details == nil {
			d.Task.Error.Details = map[string]any{}
		}
		d.Task.Error.Details["blockers"] = parsedBlockers
		s.Bus.Publish("download.state", map[string]any{"task": clone(d.Task)})
	}
	s.mu.Unlock()
}
