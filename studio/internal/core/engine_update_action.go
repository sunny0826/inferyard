package core

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/core/sysproxy"
	"inferyard/studio/internal/core/version"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func sanitizeEngineUpdateOutName(prefix, version string) string {
	var b strings.Builder
	b.WriteString(prefix)
	trimmed := strings.TrimSpace(version)
	if prefix == "llama-cpp-prism" && len(trimmed) >= len("prism-") && strings.EqualFold(trimmed[:len("prism-")], "prism-") {
		trimmed = strings.TrimSpace(trimmed[len("prism-"):])
	}
	if trimmed != "" {
		b.WriteByte('-')
		for _, r := range trimmed {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
				b.WriteRune(r)
			} else {
				b.WriteByte('-')
			}
		}
	}
	out := strings.Trim(b.String(), "-._")
	if out == "" || !ValidDownloadName(out) {
		return prefix
	}
	return out
}

func engineUpdateDisplayTitle(familyID, engineName string) string {
	if title, ok := map[string]string{
		"llama-cpp": "llama.cpp", "polystrata": "PolyStrata", "strata": "Strata", "mlx-lm": "mlx-lm", "omlx": "oMLX", "vllm": "vLLM",
	}[familyID]; ok {
		return title
	}
	return cmp.Or(strings.TrimSpace(engineName), familyID)
}

func engineUpdateManualRequiredErr() *ApiError {
	return &ApiError{Code: "engine_update_manual_required", Message: l10n.TR("core.engine_update.err.manual_required")}
}

func readPolystrataBackend(dir string) string {
	for _, sub := range polystrataBuildJSONSubpaths() {
		raw, err := os.ReadFile(filepath.Join(dir, sub))
		if err != nil {
			continue
		}
		var doc struct {
			Backend string `json:"backend"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			if b := strings.ToLower(strings.TrimSpace(doc.Backend)); b == "cuda" || b == "hip" || b == "metal" {
				return b
			}
		}
	}
	return "auto"
}

func pathWithinRel(base, target string) bool {
	if base == "" || base == "." || !filepath.IsAbs(target) {
		return false
	}
	rel, err := filepath.Rel(base, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Service) isEngineActiveLocked(engineName string, entry registryEntry) bool {
	entryExe := filepath.Clean(strings.TrimSpace(resolveEngineExecutablePath(entry)))
	entryPath := filepath.Clean(strings.TrimSpace(entry.path))
	entryInst := filepath.Clean(strings.TrimSpace(entry.installation))
	entryVenv := filepath.Clean(strings.TrimSpace(venvRootFromEntry(entry)))
	matchesPath := func(raw string) bool {
		cand := filepath.Clean(strings.TrimSpace(raw))
		if cand == "" || cand == "." {
			return false
		}
		if (entryExe != "" && cand == entryExe) || (entryPath != "" && cand == entryPath) || (entryInst != "" && cand == entryInst) {
			return true
		}
		return pathWithinRel(entryVenv, cand)
	}
	matchesEntry := func(e *engineEntry) bool {
		return e != nil && isActiveServiceState(e.state.State) && (strings.TrimSpace(e.state.EngineName) == engineName || matchesPath(e.state.Executable) || (e.cmd != nil && matchesPath(e.cmd.Path)))
	}
	if matchesEntry(s.engine) {
		return true
	}
	for _, svc := range s.services {
		if matchesEntry(svc) {
			return true
		}
	}
	if s.runsActiveLocked() {
		for _, r := range s.runs {
			if r == nil || terminal(r.Task.State) {
				continue
			}
			if r.Task.CandidatePath != nil {
				cand := filepath.Clean(strings.TrimSpace(*r.Task.CandidatePath))
				if (entryPath != "" && cand == entryPath) || (entryInst != "" && cand == entryInst) {
					return true
				}
			}
			if strings.TrimSpace(r.Task.EngineFamily) != "" && strings.EqualFold(r.Task.EngineFamily, entry.engine.Family) {
				return true
			}
		}
	}
	return false
}

func (s *Service) hasActiveVenvUpgradeLocked() bool {
	for _, d := range s.downloads {
		if d != nil && d.Task.Kind == "engine_update" && d.Task.State == "downloading" {
			return true
		}
	}
	return false
}

func (s *Service) isEngineUpgradingLocked(engineName, exePath string) bool {
	cleanExe := filepath.Clean(strings.TrimSpace(exePath))
	for _, d := range s.downloads {
		if d == nil || d.Task.Kind != "engine_update" || d.Task.State != "downloading" {
			continue
		}
		if (engineName != "" && d.Task.OutName == engineName) || (cleanExe != "" && d.Task.OutDir != "" && pathWithinRel(filepath.Clean(d.Task.OutDir), cleanExe)) {
			return true
		}
	}
	return false
}

func engineUpdatingError() *ApiError {
	return &ApiError{Code: "engine_updating", Message: l10n.TR("core.engine_update.err.engine_updating")}
}

func (s *Service) UpdateEngine(engineName string) (DownloadTask, *ApiError) {
	name := strings.TrimSpace(engineName)
	if name == "" {
		return DownloadTask{}, Err("invalid_request")
	}
	info, ok := s.EngineUpdates()[name]
	if !ok {
		return DownloadTask{}, Err("not_found")
	}
	if !info.HasUpdate || info.LatestInstalled {
		return DownloadTask{}, &ApiError{Code: "engine_up_to_date", Message: l10n.TR("core.engine_update.err.up_to_date")}
	}
	reg := s.registry()
	entry, hasEntry := findRegistryEngineByName(reg.engines, name)
	switch info.Action {
	case EngineUpdateActionDownload:
		return s.startDownloadEngineUpdate(name, info, entry, hasEntry, reg.engines)
	case EngineUpdateActionManaged:
		return s.startManagedEngineUpdate(name, info, entry, hasEntry)
	case EngineUpdateActionVenv:
		return s.startVenvUpdateIfWritable(name, info, entry, hasEntry)
	default:
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
}

func findRegistryEngineByName(engines []registryEntry, name string) (registryEntry, bool) {
	for _, e := range engines {
		if e.engine.Name == name {
			return e, true
		}
	}
	return registryEntry{}, false
}

func (s *Service) startDownloadEngineUpdate(
	name string, info EngineUpdateInfo, entry registryEntry, hasEntry bool, engines []registryEntry,
) (DownloadTask, *ApiError) {
	if strings.TrimSpace(info.DownloadURL) == "" {
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
	if existing, found := s.activeEngineDownloadForURL(info.DownloadURL); found {
		return existing, nil
	}
	prefix := "llama-cpp"
	if strings.EqualFold(info.Distribution, "PrismML") {
		prefix = "llama-cpp-prism"
	}
	var replaced *replacedEngineTarget
	if hasEntry && entry.installation == "" {
		replaced = s.resolveReplacedManagedBinaryTarget(name, entry, engines)
	}
	displayName := fmt.Sprintf("%s · %s", engineUpdateDisplayTitle(info.Family, name), info.LatestVersion)
	return s.createEngineDownloadTask(info.DownloadURL, "", sanitizeEngineUpdateOutName(prefix, info.LatestVersion), displayName, info.AssetBytes, replaced)
}

func (s *Service) startManagedEngineUpdate(
	name string, info EngineUpdateInfo, entry registryEntry, hasEntry bool,
) (DownloadTask, *ApiError) {
	if info.Family == "strata" {
		return s.startStrataEngineUpdate(name, info, entry, hasEntry)
	}
	if strings.TrimSpace(info.DownloadURL) == "" || strings.TrimSpace(info.PrebuiltURL) == "" {
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
	var dataDir, backend string
	var replaced *replacedEngineTarget
	if hasEntry && entry.installation != "" {
		declWorkDir, declDataDir := readPolystrataInstallDirs(entry.installation)
		instDir := cmp.Or(strings.TrimSpace(declWorkDir), filepath.Dir(entry.installation))
		backend = readPolystrataBackend(instDir)
		if !isReadOnlyEnginePath(entry.rawPath, entry.path, s.paths) {
			dataDir = strings.TrimSpace(declDataDir)
			if dataDir == "" || !filepath.IsAbs(dataDir) {
				dataDir = existingPolystrataDataDir(instDir)
			}
			replaced = s.resolveReplacedManagedPolystrataTarget(name, entry)
		}
	}
	return s.createPolystrataSetup(PolystrataSetupRequest{
		EngineOnly: true, DisplayVersion: info.LatestVersion, Source: info.DownloadURL,
		PrebuiltSource: info.PrebuiltURL, PrebuiltSHA256: info.PrebuiltSHA256, DataDir: dataDir, Backend: backend,
	}, sanitizeEngineUpdateOutName("polystrata", info.LatestVersion), replaced, nil)
}

func (s *Service) startStrataEngineUpdate(
	name string, info EngineUpdateInfo, entry registryEntry, hasEntry bool,
) (DownloadTask, *ApiError) {
	if strings.TrimSpace(info.DownloadURL) == "" || !isHex64(info.ArchiveSHA256) {
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
	var dataDir string
	var replaced *replacedEngineTarget
	if hasEntry && entry.installation != "" && !isReadOnlyEnginePath(entry.rawPath, entry.path, s.paths) {
		_, declDataDir := readPolystrataInstallDirs(entry.installation)
		dataDir = strings.TrimSpace(declDataDir)
		replaced = s.resolveReplacedManagedStrataTarget(name, entry)
	}
	return s.createStrataSetup(StrataSetupRequest{
		DisplayVersion: info.LatestVersion, TerminalURL: info.DownloadURL, TerminalSHA256: info.ArchiveSHA256,
		FeedURL: strataFeedURL(info.DownloadURL), DataDir: dataDir,
	}, replaced, "")
}

func (s *Service) startVenvUpdateIfWritable(
	name string, info EngineUpdateInfo, entry registryEntry, hasEntry bool,
) (DownloadTask, *ApiError) {
	if !hasEntry {
		return DownloadTask{}, Err("not_found")
	}
	if isReadOnlyEnginePath(entry.rawPath, entry.path, s.paths) {
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
	venvPython, pkg := venvPythonPath(entry), venvPackageInstallName(info.Family)
	if venvPython == "" || (pkg == "" && len(info.WheelURLs) == 0) {
		return DownloadTask{}, engineUpdateManualRequiredErr()
	}
	return s.startVenvEngineUpgrade(name, entry, info, venvPython, pkg)
}

func (s *Service) activeEngineDownloadForURL(sourceURL string) (DownloadTask, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.downloads {
		if d.Task.Kind == "engine" && d.Task.State == "downloading" && d.Task.SourceUrl == sourceURL {
			return clone(d.Task), true
		}
	}
	return DownloadTask{}, false
}

func (s *Service) startVenvEngineUpgrade(engineName string, entry registryEntry, info EngineUpdateInfo, venvPython, pkg string) (DownloadTask, *ApiError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiErr := s.admitDownloadLocked(); apiErr != nil {
		return DownloadTask{}, apiErr
	}
	if s.isEngineActiveLocked(engineName, entry) {
		return DownloadTask{}, &ApiError{Code: "engine_in_use", Message: l10n.TR("core.engine_update.err.engine_in_use")}
	}
	for _, existing := range s.downloads {
		if existing.Task.Kind == "engine_update" && existing.Task.State == "downloading" && existing.Task.OutName == engineName {
			return clone(existing.Task), nil
		}
	}

	title := engineUpdateDisplayTitle(info.Family, engineName)
	displayName := fmt.Sprintf("%s · %s", title, info.LatestVersion)
	if info.InstalledVersion != "" && info.LatestVersion != "" {
		displayName = fmt.Sprintf("%s · %s -> %s", title, info.InstalledVersion, info.LatestVersion)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	d := &downloadEntry{
		Task: DownloadTask{
			Kind: "engine_update", DisplayName: displayName, TaskId: uuid(), State: "downloading", Stage: "upgrading",
			SourceUrl: info.ReleaseURL, OutName: engineName, OutDir: venvRootFromEntry(entry),
			StartedAt: now(), ProgressReason: ptr("engine_upgrade_in_progress"),
		},
		cancel: cancel,
	}
	s.downloads = append(s.downloads, d)
	s.Bus.Publish("download.state", map[string]any{"task": clone(d.Task)})
	go s.runVenvEngineUpgrade(ctx, d, entry, info, venvPython, pkg)
	return clone(d.Task), nil
}

func venvUpgradeTargetSpecs(info EngineUpdateInfo, pkg string) []string {
	if len(info.WheelURLs) > 0 {
		return append([]string(nil), info.WheelURLs...)
	}
	targetSpec := pkg
	if ver := strings.TrimPrefix(strings.TrimSpace(info.LatestVersion), "v"); ver != "" {
		if _, ok := version.ParseSemverVersion(ver); ok {
			targetSpec = pkg + "==" + ver
		}
	}
	return []string{targetSpec}
}

func venvUpgradeError(out inferyard.Execution, execErr error) *ApiError {
	rawOut := string(out.Stderr)
	if strings.TrimSpace(rawOut) == "" {
		rawOut = string(out.Stdout)
	}
	var details map[string]any
	if tail := summarizeLogTail(rawOut, 8); tail != "" {
		details = map[string]any{"log_tail": tail}
	} else if execErr != nil {
		if detail := sanitizeErrorDetail(execErr.Error()); detail != "" {
			details = map[string]any{"detail": detail}
		}
	}
	return &ApiError{Code: "engine_upgrade_failed", Message: l10n.TR("core.engine_update.err.upgrade_failed"), Details: details}
}

func (s *Service) finalizeVenvEngineUpgrade(entry registryEntry, info EngineUpdateInfo) {
	if entry.installation != "" {
		installDir := filepath.Dir(entry.installation)
		if receipt, ok := readManagedEngineReceipt(installDir); ok && receipt.InstallMode == managedEngineVenvInstallMode {
			if ver := cmp.Or(readVenvPackageVersion(entry, info.Family), strings.TrimSpace(info.LatestVersion)); ver != "" {
				receipt.Version = ver
			}
			_ = writeManagedEngineReceipt(installDir, receipt)
		}
	}
	if s.engineUpdater != nil {
		s.engineUpdater.clearBinaryVersion(resolveEngineExecutablePath(entry))
	}
	s.InvalidateEngineChecks()
	_ = s.RefreshAssets()
}

func (s *Service) runVenvEngineUpgrade(ctx context.Context, d *downloadEntry, entry registryEntry, info EngineUpdateInfo, venvPython, pkg string) {
	defer d.cancel()
	out, execErr := s.executeVenvUpgrade(ctx, venvPython, venvUpgradeTargetSpecs(info, pkg)...)
	cancelled := ctx.Err() != nil || out.ExitCode == inferyard.ExitCancelled
	failed := !cancelled && (execErr != nil || out.ExitCode != 0)
	if !cancelled && !failed {
		s.finalizeVenvEngineUpgrade(entry, info)
	}

	s.mu.Lock()
	d.Task.FinishedAt = ptr(now())
	d.Task.Stage = ""
	switch {
	case cancelled:
		d.Task.State = "cancelled"
	case failed:
		d.Task.State = "failed"
		d.Task.Error = venvUpgradeError(out, execErr)
	default:
		d.Task.State = "done"
	}
	doneOK, taskSnap := d.Task.State == "done", clone(d.Task)
	s.mu.Unlock()

	if doneOK {
		s.publishEngineUpdatesEvent(false)
	}
	s.Bus.Publish("download.state", map[string]any{"task": taskSnap})
}

func (s *Service) venvHasPip(ctx context.Context, venvPython string) bool {
	if !s.beginExec() {
		return false
	}
	defer s.execWG.Done()
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, venvPython, "-m", "pip", "--version")
	proctree.ConfigureSubprocessGroup(cmd)
	return cmd.Run() == nil
}

func (s *Service) executeVenvUpgrade(ctx context.Context, venvPython string, targetSpecs ...string) (inferyard.Execution, error) {
	toolsDir := ""
	if strings.TrimSpace(s.settingsPath) != "" {
		toolsDir = filepath.Join(filepath.Dir(s.settingsPath), "tools")
	}
	hasMockExec := s.engineUpdater != nil && s.engineUpdater.opts.ExecUpgrade != nil
	uvPath := FindUV(toolsDir)
	if uvPath == "" && !hasMockExec && toolsDir != "" && !s.venvHasPip(ctx, venvPython) {
		if dlUV, failure := managedEngineDownloadUV(sysproxy.WithInstallProxy(ctx, s.downloadProxy()), toolsDir); failure == nil {
			uvPath = dlUV
		}
	}
	cmdName, args := venvPython, append([]string{"-m", "pip", "install", "--upgrade"}, targetSpecs...)
	if uvPath != "" {
		cmdName, args = uvPath, append([]string{"pip", "install", "--python", venvPython, "--upgrade"}, targetSpecs...)
	}
	if !s.beginExec() {
		return inferyard.Execution{ExitCode: inferyard.ExitCancelled}, context.Canceled
	}
	defer s.execWG.Done()
	if hasMockExec {
		return s.engineUpdater.opts.ExecUpgrade(ctx, cmdName, args...)
	}
	cmd := exec.CommandContext(ctx, cmdName, args...)
	proctree.ConfigureSubprocessGroup(cmd)
	cmd.Env = sysproxy.ApplyInstallProxyConfigEnv(os.Environ(), sysproxy.EffectiveSubprocessConfig(s.downloadProxy()))
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode, err = exitErr.ExitCode(), nil
		} else {
			exitCode = 1
		}
	}
	return inferyard.Execution{Stdout: []byte(stdout.String()), Stderr: []byte(stderr.String()), ExitCode: exitCode}, err
}
