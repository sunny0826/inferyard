package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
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

// StrataSetupRequest describes a managed install or upgrade of the official Strata Terminal.
type StrataSetupRequest struct {
	DisplayVersion string `json:"display_version,omitempty"`
	TerminalURL    string `json:"terminal_url,omitempty"`
	TerminalSHA256 string `json:"terminal_sha256,omitempty"`
	FeedURL        string `json:"feed_url,omitempty"`
	OutName        string `json:"out_name,omitempty"`
	DataDir        string `json:"data_dir,omitempty"`
}

type strataRuntimeReceipt struct {
	Definition      string `json:"definition"`
	Source          string `json:"source"`
	ArchiveSHA256   string `json:"archive_sha256"`
	Feed            string `json:"feed"`
	ReleaseVersion  string `json:"release_version"`
	TerminalVersion string `json:"terminal_version"`
}

// strataFeedURL derives the signed release feed folder that publishes a Terminal archive.
func strataFeedURL(terminalURL string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(terminalURL), "/")
	if idx := strings.Index(trimmed, "/releases/download/"); idx > 0 {
		return trimmed[:idx+len("/releases/download/")] + strings.SplitN(trimmed[idx+len("/releases/download/"):], "/", 2)[0]
	}
	return ""
}

func validateStrataSetupRequest(req StrataSetupRequest) *ApiError {
	if req.OutName != "" && !ValidDownloadName(req.OutName) {
		return Err("invalid_request")
	}
	for _, value := range []string{req.DisplayVersion, req.FeedURL} {
		if strings.ContainsAny(value, "\x00\r\n") {
			return Err("invalid_request")
		}
	}
	for _, raw := range []string{req.TerminalURL, req.FeedURL} {
		if raw == "" {
			continue
		}
		if !validEngineSource(raw) {
			return Err("invalid_request")
		}
	}
	if req.TerminalSHA256 != "" && !isHex64(req.TerminalSHA256) {
		return Err("invalid_request")
	}
	if req.DataDir != "" && (!filepath.IsAbs(req.DataDir) || strings.ContainsAny(req.DataDir, "\x00\r\n")) {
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

// CreateStrataSetup starts a managed Strata Terminal install into the engines root.
func (s *Service) CreateStrataSetup(req StrataSetupRequest, replaced *replacedEngineTarget) (DownloadTask, *ApiError) {
	return s.createStrataSetup(req, replaced, "")
}

func (s *Service) createStrataSetup(req StrataSetupRequest, replaced *replacedEngineTarget, resumeDir string) (DownloadTask, *ApiError) {
	platform := CurrentPlatform()
	if strings.TrimSpace(req.TerminalURL) == "" {
		if artifact, ok := strataTerminalArtifact(platform); ok {
			req.TerminalURL, req.TerminalSHA256 = artifact.URL, artifact.SHA256
			if req.DisplayVersion == "" {
				req.DisplayVersion = StrataCatalogVersion
			}
		}
	}
	if strings.TrimSpace(req.FeedURL) == "" {
		req.FeedURL = strataRuntimeFeedURL
	}
	if req.TerminalURL == "" || !isHex64(req.TerminalSHA256) {
		return DownloadTask{}, &ApiError{
			Code:    "engine_update_manual_required",
			Message: l10n.TR("core.engine_update.err.manual_required"),
		}
	}
	if failure := validateStrataSetupRequest(req); failure != nil {
		return DownloadTask{}, failure
	}
	u := s.userSettings()
	root, apiErr := s.downloadRoot(ManagedStrataInstallMode, u)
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
	if strings.TrimSpace(resumeDir) != "" {
		if info, statErr := os.Lstat(resumeDir); statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if _, err := Resolve(root, resumeDir); err == nil {
				outDir, resume = resumeDir, true
			}
		}
	}
	dataDir := strings.TrimSpace(req.DataDir)
	if dataDir == "" {
		if models := s.modelsRoot(u); models != nil && strings.TrimSpace(*models) != "" {
			dataDir = filepath.Join(*models, "Strata-data")
		} else {
			dataDir = filepath.Join(filepath.Dir(outDir), "Strata-data")
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d := &downloadEntry{
		Task: DownloadTask{
			Kind:        ManagedStrataInstallMode,
			DisplayName: strataSetupDisplayName(req),
			TaskId:      uuid(),
			State:       "downloading",
			Stage:       "preflight",
			SourceUrl:   req.TerminalURL,
			OutName:     outName,
			OutDir:      outDir,
			StartedAt:   now(),
		},
		cancel:         cancel,
		resume:         resume,
		strata:         &req,
		dataDir:        dataDir,
		replacedEngine: replaced,
	}
	s.downloads = append(s.downloads, d)
	s.Bus.Publish("download.state", map[string]any{"task": clone(d.Task)})
	go s.runStrataSetup(ctx, *p.Path, d)
	return clone(d.Task), nil
}

func strataPrepareArgs(outDir, dataDir string, req *StrataSetupRequest, resume bool, proxy string) []string {
	args := []string{
		"engine", "prepare-strata",
		"--out", outDir,
		"--data-dir", dataDir,
		"--progress-stream",
	}
	if req != nil {
		if v := strings.TrimSpace(req.TerminalURL); v != "" {
			args = append(args, "--terminal", v)
		}
		if v := strings.TrimSpace(req.TerminalSHA256); v != "" {
			args = append(args, "--expected-sha256", v)
		}
		if v := strings.TrimSpace(req.FeedURL); v != "" {
			args = append(args, "--feed", v)
		}
		if v := strings.TrimSpace(req.DisplayVersion); v != "" {
			args = append(args, "--release-version", v)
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
	execCtx := inferyard.WithDrainGrace(ctx, 8*time.Second)
	out, execErr := s.execStream(execCtx, s.newStderrProgressHandler(d, &streamSeen), binary, args...)
	if out.ExitCode == inferyard.ExitComplete && execErr == nil && ctx.Err() == nil {
		cr, parseErr := inferyard.Parse(out.Stdout)
		var details struct {
			InstallationPath string `json:"installation_path"`
		}
		if parseErr == nil && json.Unmarshal(cr.Details, &details) == nil && strings.TrimSpace(details.InstallationPath) != "" {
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
			s.mu.Lock()
			d.Task.FinishedAt = ptr(now())
			d.Task.InstallationPath = ptr(instPath)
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
			if doneOK {
				go func() {
					// The old version is removed only after this task leaves the downloading state; the
					// workspace-busy guard still protects running services, benchmarks, and sweeps.
					s.cleanupReplacedManagedStrataEngine(d.replacedEngine, instPath)
					s.VerifyEngines()
					_ = s.RefreshAssets()
					s.publishEngineUpdatesEvent(false)
				}()
			}
			return
		}
	}

	s.mu.Lock()
	if d.Task.LogPath != nil && !isRegularNonSymlink(*d.Task.LogPath) {
		d.Task.LogPath = nil
	}
	s.finishDownloadLocked(ctx, d, out, execErr, func(inferyard.CommandResult, error) bool { return false })
	taskSnap := clone(d.Task)
	s.mu.Unlock()
	s.Bus.Publish("download.state", map[string]any{"task": taskSnap})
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
	if json.Unmarshal(raw, &receipt) != nil || receipt.Definition != strataRuntimeReceiptDefinition {
		return strataRuntimeReceipt{}, false
	}
	if !isHex64(receipt.ArchiveSHA256) || strings.TrimSpace(receipt.TerminalVersion) == "" {
		return strataRuntimeReceipt{}, false
	}
	return receipt, true
}

var strataReleaseDir = regexp.MustCompile(`^strata-v(\d+(?:\.\d+)+)$`)

// strataInstalledVersion reads the release version from a managed receipt or a versioned install directory.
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

func hasStrataRuntimeReceipt(dir string) bool {
	_, ok := readStrataRuntimeReceipt(dir)
	return ok
}

func managedStrataInstallDir(rawInstPath, canonInstPath, wsEnginesRoot string, resultsRoot *string) (string, bool) {
	if !hasStrataRuntimeReceipt(filepath.Dir(strings.TrimSpace(canonInstPath))) {
		return "", false
	}
	return managedEngineInstallDir(rawInstPath, canonInstPath, wsEnginesRoot, resultsRoot)
}

// strataTerminalArtifact returns the pinned official Terminal archive for a platform.
func strataTerminalArtifact(platform string) (EngineArtifact, bool) {
	family, ok := DefaultEngineCatalog().FamilyByID("strata")
	if !ok {
		return EngineArtifact{}, false
	}
	for _, rel := range family.Releases {
		for _, build := range rel.BuildsForPlatform(platform) {
			for _, artifact := range build.Artifacts {
				if artifact.Role == "engine" {
					return artifact, true
				}
			}
		}
	}
	return EngineArtifact{}, false
}

// matchStrataTerminalAsset picks the official Terminal archive from a GitHub release.
func matchStrataTerminalAsset(assets []remoteReleaseAsset, platform string) (remoteReleaseAsset, bool) {
	markers := map[string][]string{
		"darwin/arm64":  {"macos-arm64"},
		"linux/amd64":   {"linux-x86_64"},
		"windows/amd64": {"windows-x86_64"},
	}
	var best *remoteReleaseAsset
	for _, a := range assets {
		name := strings.ToLower(strings.TrimSpace(a.Name))
		if name == "" {
			name = strings.ToLower(path.Base(strings.TrimSpace(a.URL)))
		}
		if !strings.HasPrefix(name, "strata-control-") || !(strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".zip")) {
			continue
		}
		if !slices.ContainsFunc(markers[strings.TrimSpace(platform)], func(marker string) bool { return strings.Contains(name, marker) }) {
			continue
		}
		// One release can ship several Terminal builds per platform; the newest wins, as install-manifest.txt does.
		if best == nil {
			best = &a
		} else if newerStrataAsset(a, *best) {
			best = &a
		}
	}
	if best == nil {
		return remoteReleaseAsset{}, false
	}
	return *best, true
}

// newerStrataAsset orders Terminal archives by numeric version segments; Terminal versions such as
// "0.1.74.1" have four segments and are not engine release tags.
func newerStrataAsset(candidate, current remoteReleaseAsset) bool {
	parse := func(name string) []int {
		rest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "strata-control-")
		var out []int
		for _, part := range strings.Split(strings.SplitN(rest, "-", 2)[0], ".") {
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	a, b := parse(candidate.Name), parse(current.Name)
	if a == nil || b == nil {
		return false
	}
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return len(a) > len(b)
}

func (s *Service) resolveReplacedManagedStrataTarget(name string, entry registryEntry) *replacedEngineTarget {
	if entry.installation == "" || strings.TrimSpace(entry.path) == "" {
		return nil
	}
	u := s.userSettings()
	rawPath := entry.rawPath
	if strings.TrimSpace(rawPath) == "" {
		rawPath = entry.path
	}
	installDir, ok := managedStrataInstallDir(rawPath, entry.path, workspaceEnginesRoot(u, s.paths), derivedResultsRoot(u, s.paths))
	if !ok {
		return nil
	}
	return &replacedEngineTarget{
		name:    name,
		dir:     installDir,
		exePath: resolveEngineExecutablePath(entry),
		entry:   entry,
	}
}

func (s *Service) cleanupReplacedManagedStrataEngine(replaced *replacedEngineTarget, newInstPath string) {
	if replaced == nil || strings.TrimSpace(replaced.dir) == "" || strings.TrimSpace(newInstPath) == "" {
		return
	}
	canonNewInst, err := canonical(newInstPath)
	if err != nil {
		return
	}
	newInstallDir := filepath.Dir(canonNewInst)
	if sameFileOrPath(replaced.dir, newInstallDir) || withinCanonicalDir(replaced.dir, newInstallDir) || withinCanonicalDir(newInstallDir, replaced.dir) {
		return
	}
	if managedVenvHasExternalDependents(replaced.dir, replaced.entry.path, s.registry().engines) {
		return
	}
	_ = s.runDeleteManagedDirEngine(replaced.entry.engine, "", "", managedStrataScope, managedStrataInstallDirResolver)
	if s.engineUpdater != nil && replaced.exePath != "" {
		s.engineUpdater.clearBinaryVersion(replaced.exePath)
	}
}
