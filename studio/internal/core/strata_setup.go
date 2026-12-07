package core

import (
	"cmp"
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	strataRuntimeReceiptDefinition = "strata-runtime.v1"
	strataRuntimeFeedURL           = strataCatalogDownload
	ManagedStrataInstallMode       = "strata"
)

type StrataSetupRequest struct {
	DisplayVersion string `json:"display_version,omitempty"`
	TerminalURL    string `json:"terminal_url,omitempty"`
	TerminalSHA256 string `json:"terminal_sha256,omitempty"`
	FeedURL        string `json:"feed_url,omitempty"`
	OutName        string `json:"out_name,omitempty"`
	DataDir        string `json:"data_dir,omitempty"`
}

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

type strataRuntimeReceipt struct {
	Definition      string `json:"definition"`
	Source          string `json:"source"`
	ArchiveSHA256   string `json:"archive_sha256"`
	Feed            string `json:"feed"`
	ReleaseVersion  string `json:"release_version"`
	TerminalVersion string `json:"terminal_version"`
}

func strataFeedURL(terminalURL string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(terminalURL), "/")
	if idx := strings.Index(trimmed, "/releases/download/"); idx > 0 {
		prefix := idx + len("/releases/download/")
		return trimmed[:prefix] + strings.SplitN(trimmed[prefix:], "/", 2)[0]
	}
	return ""
}

func validateStrataSetupRequest(req StrataSetupRequest) *ApiError {
	if (req.OutName != "" && !ValidDownloadName(req.OutName)) ||
		strings.ContainsAny(req.DisplayVersion+req.FeedURL, "\x00\r\n") ||
		(req.TerminalURL != "" && !validEngineSource(req.TerminalURL)) ||
		(req.FeedURL != "" && !validEngineSource(req.FeedURL)) ||
		(req.TerminalSHA256 != "" && !isHex64(req.TerminalSHA256)) ||
		(req.DataDir != "" && (!filepath.IsAbs(req.DataDir) || strings.ContainsAny(req.DataDir, "\x00\r\n"))) {
		return Err("invalid_request")
	}
	return nil
}

func sameStrataRequest(a, b *StrataSetupRequest) bool {
	if a == nil || b == nil {
		return a == b
	}
	return strings.TrimSpace(a.TerminalURL) == strings.TrimSpace(b.TerminalURL) &&
		strings.TrimSpace(a.TerminalSHA256) == strings.TrimSpace(b.TerminalSHA256) &&
		strings.TrimSpace(a.FeedURL) == strings.TrimSpace(b.FeedURL) &&
		strings.TrimSpace(a.OutName) == strings.TrimSpace(b.OutName) &&
		strings.TrimSpace(a.DataDir) == strings.TrimSpace(b.DataDir)
}

func strataSetupDisplayName(req StrataSetupRequest) string {
	if v := strings.TrimSpace(req.DisplayVersion); v != "" {
		return "Strata · " + v
	}
	return "Strata"
}

func (s *Service) activeStrataSetupLocked() (*downloadEntry, bool) {
	for _, d := range s.downloads {
		if d.Task.Kind == ManagedStrataInstallMode && d.Task.State == "downloading" {
			return d, true
		}
	}
	return nil, false
}

func (s *Service) CreateStrataSetup(req StrataSetupRequest, replaced *replacedEngineTarget) (DownloadTask, *ApiError) {
	return s.createStrataSetup(req, replaced, "")
}

func (s *Service) createStrataSetup(req StrataSetupRequest, replaced *replacedEngineTarget, resumeDir string) (DownloadTask, *ApiError) {
	if strings.TrimSpace(req.TerminalURL) == "" {
		if artifact, ok := strataTerminalArtifact(CurrentPlatform()); ok {
			req.TerminalURL, req.TerminalSHA256 = artifact.URL, artifact.SHA256
			req.DisplayVersion = cmp.Or(req.DisplayVersion, StrataCatalogVersion)
		}
	}
	req.FeedURL = cmp.Or(strings.TrimSpace(req.FeedURL), strataRuntimeFeedURL)
	if req.TerminalURL == "" || !isHex64(req.TerminalSHA256) {
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
	if failure := validateStrataSetupRequest(req); failure != nil {
		return DownloadTask{}, failure
	}
	u, root, cliPath, apiErr := s.prepareDownloadEnv(ManagedStrataInstallMode)
	if apiErr != nil {
		return DownloadTask{}, apiErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if _, found := s.activePolystrataSetupLocked(); found {
		return DownloadTask{}, Conflict("polystrata_setup_active")
	}
	if active, found := s.activeStrataSetupLocked(); found {
		if sameStrataRequest(active.strata, &req) && filepath.IsAbs(active.Task.OutDir) {
			if _, err := Resolve(root, active.Task.OutDir); err == nil {
				return clone(active.Task), nil
			}
		}
		return DownloadTask{}, Conflict("polystrata_setup_active")
	}
	preferredBase := "strata"
	if v := strings.TrimSpace(req.DisplayVersion); v != "" {
		preferredBase = sanitizeEngineUpdateOutName("strata", v)
	}
	outName, outDir, failure := s.downloadOutputLocked(root, req.OutName, preferredBase)
	if failure != nil {
		return DownloadTask{}, failure
	}
	resume := false
	if strings.TrimSpace(resumeDir) != "" && isNonSymlinkDir(resumeDir) {
		if _, err := Resolve(root, resumeDir); err == nil {
			outDir, resume = resumeDir, true
		}
	}
	dataDir := s.resolveManagedDataDir(u, req.DataDir, outDir, "Strata-data", "Strata-data")
	ctx, cancel := context.WithCancel(s.ctx)
	d := &downloadEntry{
		Task: DownloadTask{
			Kind: ManagedStrataInstallMode, DisplayName: strataSetupDisplayName(req), TaskId: uuid(),
			State: "downloading", Stage: "preflight", SourceUrl: req.TerminalURL, OutName: outName, OutDir: outDir, StartedAt: now(),
		},
		cancel: cancel, resume: resume, strata: &req, dataDir: dataDir, replacedEngine: replaced,
	}
	snap := s.registerDownloadLocked(d)
	go s.runStrataSetup(ctx, cliPath, d)
	return snap, nil
}

func strataPrepareArgs(outDir, dataDir string, req *StrataSetupRequest, resume bool, proxy string) []string {
	args := []string{"engine", "prepare-strata", "--out", outDir, "--data-dir", dataDir, "--progress-stream"}
	if req != nil {
		for _, pair := range [][2]string{
			{"--terminal", req.TerminalURL}, {"--expected-sha256", req.TerminalSHA256},
			{"--feed", req.FeedURL}, {"--release-version", req.DisplayVersion},
		} {
			if v := strings.TrimSpace(pair[1]); v != "" {
				args = append(args, pair[0], v)
			}
		}
	}
	if resume {
		args = append(args, "--resume")
	}
	if proxy != "" {
		args = append(args, "--proxy-origin", proxy)
	}
	return args
}

func (s *Service) runStrataSetup(ctx context.Context, binary string, d *downloadEntry) {
	defer d.cancel()
	var streamSeen atomic.Bool
	args := strataPrepareArgs(d.Task.OutDir, d.dataDir, d.strata, d.resume, s.downloadProxy())
	out, execErr := s.execStream(inferyard.WithDrainGrace(ctx, 8*time.Second), s.newStderrProgressHandler(d, &streamSeen), binary, args...)
	if out.ExitCode == inferyard.ExitComplete && execErr == nil && ctx.Err() == nil {
		cr, parseErr := inferyard.Parse(out.Stdout)
		var details struct {
			InstallationPath string `json:"installation_path"`
		}
		if parseErr == nil && json.Unmarshal(cr.Details, &details) == nil && strings.TrimSpace(details.InstallationPath) != "" {
			s.finishInstalledEngineSetup(ctx, d, details.InstallationPath, "", "", nil, func(asyncCtx context.Context, instPath string, _ *PolystrataModelRequest) {
				if asyncCtx.Err() != nil {
					return
				}
				s.cleanupReplacedManagedStrataEngine(d.replacedEngine, instPath)
				s.VerifyEngines()
				_ = s.RefreshAssets()
				s.publishEngineUpdatesEvent(false)
			})
			return
		}
	}
	s.finishSetupFailure(ctx, d, out, execErr, "", false)
}

func readStrataRuntimeReceipt(dir string) (strataRuntimeReceipt, bool) {
	receiptPath := filepath.Join(dir, ".inferyard-runtime.json")
	if !isRegularNonSymlink(receiptPath) {
		return strataRuntimeReceipt{}, false
	}
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		return strataRuntimeReceipt{}, false
	}
	var receipt strataRuntimeReceipt
	if json.Unmarshal(raw, &receipt) != nil || receipt.Definition != strataRuntimeReceiptDefinition ||
		!isHex64(receipt.ArchiveSHA256) || strings.TrimSpace(receipt.TerminalVersion) == "" {
		return strataRuntimeReceipt{}, false
	}
	return receipt, true
}

var strataReleaseDir = regexp.MustCompile(`^strata-v(\d+(?:\.\d+)+)$`)

func strataInstalledVersion(roots []string) string {
	for _, root := range roots {
		if receipt, ok := readStrataRuntimeReceipt(root); ok {
			if v := strings.TrimSpace(receipt.ReleaseVersion); v != "" {
				return v
			}
		}
	}
	for _, root := range roots {
		if m := strataReleaseDir.FindStringSubmatch(filepath.Base(strings.TrimSpace(root))); m != nil {
			return "v" + m[1]
		}
	}
	return ""
}

func hasStrataRuntimeReceipt(dir string) bool { _, ok := readStrataRuntimeReceipt(dir); return ok }

func managedStrataInstallDir(rawInstPath, canonInstPath, wsEnginesRoot string, resultsRoot *string) (string, bool) {
	if !hasStrataRuntimeReceipt(filepath.Dir(strings.TrimSpace(canonInstPath))) {
		return "", false
	}
	return managedEngineInstallDir(rawInstPath, canonInstPath, wsEnginesRoot, resultsRoot)
}

func validatePolystrataModelRequest(req PolystrataModelRequest) *ApiError {
	if strings.TrimSpace(req.Family) == "" || strings.TrimSpace(req.Model) == "" {
		return Err("invalid_request")
	}
	return validatePolystrataCommon(req.Context, req.Backend, req.ModelSource,
		[]string{req.Family, req.Model, req.Title, req.CatalogID}, []string{req.Installation, req.DataDir})
}

func polystrataModelDisplayName(req PolystrataModelRequest) string {
	return cmp.Or(strings.TrimSpace(req.Title), "PolyStrata · "+strings.TrimSpace(req.Family)+" · "+strings.TrimSpace(req.Model))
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
	reqCopy, ts := req, now()
	var instPtr *string
	if trimmed := strings.TrimSpace(instPath); trimmed != "" {
		instPtr = ptr(trimmed)
	}
	task := DownloadTask{
		Kind: "polystrata_model", DisplayName: polystrataModelDisplayName(req), TaskId: uuid(),
		State: state, Stage: "preflight", ModelSource: strings.TrimSpace(req.ModelSource),
		SourceUrl: "polystrata://" + strings.TrimSpace(req.Family) + "/" + strings.TrimSpace(req.Model),
		OutName:   sanitizeEngineUpdateOutName("polystrata", strings.TrimSpace(req.Family)+"-"+strings.TrimSpace(req.Model)),
		OutDir:    strings.TrimSpace(dataDir), TotalBytes: optPositiveInt64(req.TotalBytes), InstallationPath: instPtr, StartedAt: ts, Error: apiErr,
	}
	if apiErr != nil {
		task.FinishedAt = ptr(ts)
	}
	return &downloadEntry{Task: task, cancel: cancel, polystrataModel: &reqCopy, dataDir: strings.TrimSpace(dataDir)}
}

func (s *Service) findInstalledPolystrataInstallation() (instPath, dataDir string) {
	reg, checks := s.registry(), s.EngineChecks()
	var fallbackInst, fallbackData string
	for _, entry := range reg.engines {
		if entry.engine.Family != "polystrata" || strings.TrimSpace(entry.installation) == "" {
			continue
		}
		declWorkDir, declDataDir := readPolystrataInstallDirs(entry.installation)
		resolvedData := strings.TrimSpace(declDataDir)
		if resolvedData == "" || !filepath.IsAbs(resolvedData) {
			resolvedData = existingPolystrataDataDir(cmp.Or(strings.TrimSpace(declWorkDir), filepath.Dir(entry.installation)))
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
	req.ModelSource = cmp.Or(strings.TrimSpace(req.ModelSource), NormalizeDownloadSource(u.DownloadSource))
	instPath, dataDir := strings.TrimSpace(req.Installation), strings.TrimSpace(req.DataDir)
	if instPath == "" {
		var detectedData string
		instPath, detectedData = s.findInstalledPolystrataInstallation()
		dataDir = cmp.Or(dataDir, detectedData)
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
		if _, declData := readPolystrataInstallDirs(instPath); strings.TrimSpace(declData) != "" && filepath.IsAbs(strings.TrimSpace(declData)) {
			dataDir = strings.TrimSpace(declData)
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
		"model", "acquire-polystrata", "--installation", strings.TrimSpace(req.Installation),
		"--family", strings.TrimSpace(req.Family), "--model", strings.TrimSpace(req.Model),
		"--data-dir", dataDir, "--progress-stream",
	}
	if req.Context > 0 {
		args = append(args, "--context", strconv.Itoa(req.Context))
	}
	for _, pair := range [][2]string{{"--backend", req.Backend}, {"--model-source", req.ModelSource}, {"--proxy-origin", proxy}} {
		if v := strings.TrimSpace(pair[1]); v != "" {
			args = append(args, pair[0], v)
		}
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
			cfgPath := cleanOrCanonical(details.ModelConfigPath)
			instPath := cleanOrCanonical(details.InstallationPath)
			s.mu.Lock()
			d.Task.FinishedAt = ptr(now())
			d.Task.State, d.Task.Stage, d.Task.Percent, d.Task.ModelConfigPath = "done", "", ptr(100.0), ptr(cfgPath)
			if instPath != "" {
				d.Task.InstallationPath = ptr(instPath)
			}
			if details.LogPath != "" && isRegularNonSymlink(details.LogPath) {
				d.Task.LogPath = ptr(details.LogPath)
			}
			taskSnap := clone(d.Task)
			s.mu.Unlock()
			s.Bus.Publish("download.state", map[string]any{"task": taskSnap})
			s.goPostSetup(func(asyncCtx context.Context) {
				if asyncCtx.Err() == nil {
					_ = s.RefreshAssets()
				}
			})
			return
		}
	}
	s.finishSetupFailure(ctx, d, out, execErr, "", true)
}
