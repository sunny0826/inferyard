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

func validatePolystrataSetupRequest(req PolystrataSetupRequest) *ApiError {
	if req.OutName != "" && !ValidDownloadName(req.OutName) {
		return Err("invalid_request")
	}
	if req.Context != 0 && (req.Context < 1 || req.Context > 524288) {
		return Err("invalid_request")
	}
	if req.Backend != "" && !slices.Contains([]string{"auto", "cuda", "hip", "metal"}, req.Backend) {
		return Err("invalid_request")
	}
	if req.ModelSource != "" && !slices.Contains([]string{"auto", "huggingface", "modelscope"}, req.ModelSource) {
		return Err("invalid_request")
	}
	for _, value := range []string{req.Family, req.Model, req.Source, req.PrebuiltSource, req.DisplayVersion} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return Err("invalid_request")
		}
	}
	if req.GGUFPath != "" {
		if !filepath.IsAbs(req.GGUFPath) || strings.ContainsAny(req.GGUFPath, "\x00\r\n") {
			return Err("invalid_request")
		}
	}
	if req.DataDir != "" {
		if !filepath.IsAbs(req.DataDir) || strings.ContainsAny(req.DataDir, "\x00\r\n") {
			return Err("invalid_request")
		}
	}
	if req.Source != "" && strings.Contains(req.Source, "://") && !validEngineSource(req.Source) {
		return Err("invalid_request")
	}
	if req.PrebuiltSource != "" && strings.Contains(req.PrebuiltSource, "://") && !validEngineSource(req.PrebuiltSource) {
		return Err("invalid_request")
	}
	if req.PrebuiltSHA256 != "" && !isHex64(req.PrebuiltSHA256) {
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
	if strings.TrimSpace(req.Family) != "" {
		parts = append(parts, strings.TrimSpace(req.Family))
	}
	if strings.TrimSpace(req.Model) != "" {
		parts = append(parts, strings.TrimSpace(req.Model))
	}
	return strings.Join(parts, " · ")
}

func samePolystrataRequest(a, b *PolystrataSetupRequest) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.EngineOnly == b.EngineOnly &&
		strings.TrimSpace(a.Family) == strings.TrimSpace(b.Family) &&
		strings.TrimSpace(a.Model) == strings.TrimSpace(b.Model) &&
		a.Context == b.Context &&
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
	if req.EngineOnly {
		reqBackend := strings.ToLower(strings.TrimSpace(req.Backend))
		if reqBackend == "" || reqBackend == "auto" {
			if detected := detectPolystrataBackendFromSnapshot(s.Device().Snapshot); detected != "" {
				reqBackend = detected
				req.Backend = detected
			}
		}
		if strings.TrimSpace(req.PrebuiltSource) == "" && (strings.TrimSpace(req.Source) == "" || strings.TrimSpace(req.Source) == polystrataDefaultSourceURL) {
			if spec, ok := defaultPolystrataPrebuilt(CurrentPlatform()); ok {
				if reqBackend == "" || reqBackend == "auto" || reqBackend == spec.Backend {
					req.PrebuiltSource = spec.URL
					req.PrebuiltSHA256 = spec.SHA256
					if reqBackend == "" {
						req.Backend = spec.Backend
					}
				}
			}
		}
		if strings.TrimSpace(req.PrebuiltSource) == "" || !isHex64(req.PrebuiltSHA256) {
			return DownloadTask{}, &ApiError{
				Code:    "engine_update_manual_required",
				Message: l10n.TR("core.engine_update.err.manual_required"),
			}
		}
	}
	if failure := validatePolystrataSetupRequest(req); failure != nil {
		return DownloadTask{}, failure
	}
	u := s.userSettings()
	if !req.EngineOnly && strings.TrimSpace(req.ModelSource) == "" {
		req.ModelSource = NormalizeDownloadSource(u.DownloadSource)
	}
	root, apiErr := s.downloadRoot("engine", u)
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	p := s.probe(u)
	if p.Status != "ok" {
		return DownloadTask{}, cliProbeError(p)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if active, found := s.activePolystrataSetupLocked(); found {
		if active.Task.Kind == "polystrata" && samePolystrataRequest(active.polystrata, &req) && filepath.IsAbs(active.Task.OutDir) {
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
	var outName, outDir string
	var resume bool
	sourceURL := strings.TrimSpace(req.Source)
	if sourceURL == "" {
		sourceURL = polystrataDefaultSourceURL
	}
	if !req.EngineOnly && strings.TrimSpace(req.OutName) == "" && strings.TrimSpace(preferredBase) == "" && replaced == nil {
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
		outName, outDir, failure = s.downloadOutputLocked(root, req.OutName, base)
		if failure != nil {
			return DownloadTask{}, failure
		}
	}
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" && resume {
		if saved := existingPolystrataDataDir(outDir); saved != "" {
			dataDir = saved
		}
	}
	if dataDir == "" {
		if models := s.modelsRoot(u); models != nil && strings.TrimSpace(*models) != "" {
			dataDir = filepath.Join(*models, "polystrata-data")
		} else {
			dataDir = filepath.Join(filepath.Dir(outDir), "PolyStrata-data")
		}
	}
	reqCopy := req
	var followUpCopy *PolystrataModelRequest
	requestedModelURI := ""
	if followUp != nil {
		fc := *followUp
		followUpCopy = &fc
		requestedModelURI = "polystrata://" + strings.TrimSpace(fc.Family) + "/" + strings.TrimSpace(fc.Model)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d := &downloadEntry{
		Task: DownloadTask{
			Kind:               "polystrata",
			DisplayName:        polystrataDisplayName(req),
			TaskId:             uuid(),
			State:              "downloading",
			Stage:              "preflight",
			ModelSource:        strings.TrimSpace(req.ModelSource),
			SourceUrl:          sourceURL,
			RequestedSourceUrl: requestedModelURI,
			OutName:            outName,
			OutDir:             outDir,
			LogPath:            ptr(filepath.Join(outDir, ".inferyard-setup.log")),
			StartedAt:          now(),
		},
		cancel:         cancel,
		resume:         resume,
		polystrata:     &reqCopy,
		followUpModel:  followUpCopy,
		dataDir:        dataDir,
		replacedEngine: replaced,
	}
	s.downloads = append(s.downloads, d)
	s.Bus.Publish("download.state", map[string]any{"task": clone(d.Task)})
	go s.runPolystrataSetup(ctx, *p.Path, d)
	return clone(d.Task), nil
}

func polystrataPrepareArgs(outDir, dataDir string, req *PolystrataSetupRequest, resume bool, proxy string) []string {
	args := []string{
		"engine", "prepare-polystrata",
		"--out", outDir,
		"--data-dir", dataDir,
		"--progress-stream",
	}
	if req != nil && req.EngineOnly {
		args = append(args, "--engine-only")
		if v := strings.TrimSpace(req.PrebuiltSource); v != "" {
			args = append(args, "--prebuilt-source", v)
		}
		if v := strings.TrimSpace(req.PrebuiltSHA256); v != "" {
			args = append(args, "--prebuilt-expected-sha256", v)
		}
		if v := strings.TrimSpace(req.Backend); v != "" {
			args = append(args, "--backend", v)
		}
	} else if req != nil {
		if v := strings.TrimSpace(req.Family); v != "" {
			args = append(args, "--family", v)
		}
		if v := strings.TrimSpace(req.Model); v != "" {
			args = append(args, "--model", v)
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
		if v := strings.TrimSpace(req.GGUFPath); v != "" {
			args = append(args, "--gguf-path", v)
		}
	}
	src := ""
	if req != nil {
		src = strings.TrimSpace(req.Source)
	}
	if src == "" || src == polystrataDefaultSourceURL {
		args = append(
			args,
			"--source", polystrataDefaultSourceURL,
			"--expected-sha256", polystrataDefaultSourceSHA256,
		)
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
			s.applyTransferProgress(d, transferProgressLine{
				Stage:     "verifying_installation",
				Step:      ptr(4),
				StepTotal: ptr(4),
				Detail:    ptr(l10n.TR("core.polystrata.setup.verifying_installation")),
			})
			_, regErr := s.RegisterEngineInstallation(ctx, details.InstallationPath)
			instPath := details.InstallationPath
			if c, err := canonical(instPath); err == nil {
				instPath = c
			}
			if regErr == nil {
				s.cleanupReplacedManagedPolystrataEngine(d.replacedEngine, instPath)
				s.VerifyEngines()
			}
			s.mu.Lock()
			d.Task.FinishedAt = ptr(now())
			if details.LogPath != "" {
				d.Task.LogPath = ptr(details.LogPath)
			}
			d.Task.InstallationPath = ptr(instPath)
			if details.ModelConfigPath != "" {
				cfgPath := details.ModelConfigPath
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
			followUp := d.followUpModel
			taskSnap := clone(d.Task)
			s.mu.Unlock()
			s.Bus.Publish("download.state", map[string]any{"task": taskSnap})
			if doneOK {
				go func() {
					_ = s.RefreshAssets()
					s.publishEngineUpdatesEvent(false)
					if followUp != nil {
						nextReq := *followUp
						nextReq.Installation = instPath
						if _, err := s.CreatePolystrataModelAcquire(nextReq); err != nil {
							s.recordFailedPolystrataModelTask(nextReq, err)
						}
					}
				}()
			}
			return
		}
	}

	s.mu.Lock()
	var parsedBlockers []map[string]any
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
	if d.Task.LogPath == nil && d.Task.OutDir != "" {
		d.Task.LogPath = ptr(filepath.Join(d.Task.OutDir, ".inferyard-setup.log"))
	}
	if d.Task.LogPath != nil && !isRegularNonSymlink(*d.Task.LogPath) {
		d.Task.LogPath = nil
	}
	s.finishDownloadLocked(ctx, d, out, execErr, func(inferyard.CommandResult, error) bool {
		return false
	})
	if len(parsedBlockers) > 0 && d.Task.Error != nil {
		if d.Task.Error.Details == nil {
			d.Task.Error.Details = map[string]any{}
		}
		d.Task.Error.Details["blockers"] = parsedBlockers
		s.Bus.Publish("download.state", map[string]any{"task": clone(d.Task)})
	}
	s.mu.Unlock()
}
