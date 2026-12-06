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
		if raw != "" && !validEngineSource(raw) {
			return Err("invalid_request")
		}
	}
	if (req.TerminalSHA256 != "" && !isHex64(req.TerminalSHA256)) ||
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
			if req.DisplayVersion == "" {
				req.DisplayVersion = StrataCatalogVersion
			}
		}
	}
	if strings.TrimSpace(req.FeedURL) == "" {
		req.FeedURL = strataRuntimeFeedURL
	}
	if req.TerminalURL == "" || !isHex64(req.TerminalSHA256) {
		return DownloadTask{}, &ApiError{Code: "engine_update_manual_required", Message: l10n.TR("core.engine_update.err.manual_required")}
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
	if strings.TrimSpace(resumeDir) != "" {
		if info, statErr := os.Lstat(resumeDir); statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			if _, err := Resolve(root, resumeDir); err == nil {
				outDir, resume = resumeDir, true
			}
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
			{"--terminal", req.TerminalURL},
			{"--expected-sha256", req.TerminalSHA256},
			{"--feed", req.FeedURL},
			{"--release-version", req.DisplayVersion},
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
	execCtx := inferyard.WithDrainGrace(ctx, 8*time.Second)
	out, execErr := s.execStream(execCtx, s.newStderrProgressHandler(d, &streamSeen), binary, args...)
	if out.ExitCode == inferyard.ExitComplete && execErr == nil && ctx.Err() == nil {
		cr, parseErr := inferyard.Parse(out.Stdout)
		var details struct {
			InstallationPath string `json:"installation_path"`
		}
		if parseErr == nil && json.Unmarshal(cr.Details, &details) == nil && strings.TrimSpace(details.InstallationPath) != "" {
			s.finishInstalledEngineSetup(ctx, d, details.InstallationPath, "", "", nil, func(instPath string) {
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
		if best == nil || newerStrataAsset(a, *best) {
			best = &a
		}
	}
	if best == nil {
		return remoteReleaseAsset{}, false
	}
	return *best, true
}

func newerStrataAsset(candidate, current remoteReleaseAsset) bool {
	parse := func(name string) []int {
		rest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "strata-control-")
		var out []int
		for part := range strings.SplitSeq(strings.SplitN(rest, "-", 2)[0], ".") {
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
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return len(a) > len(b)
}
