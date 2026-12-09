package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

const (
	uvToolDirTimeout        = 5 * time.Second
	autostartRefreshTimeout = 15 * time.Second
	pyAutostartRefreshCode  = "import json,os,sys; from pathlib import Path; from inferyard.node.autostart import AutostartManager, installation_marker; p=json.load(sys.stdin); sd=Path(p['state_dir']); res=AutostartManager(sd).install(activate=(os.name=='nt'), command=p['command']); installation_marker(sd, res)"
)

// LastUpgradedProcess returns the PID and start ticks of the most recently
// spawned upgraded inferyardd child process, if any.
func (a *Agent) LastUpgradedProcess() (int64, int64) {
	return a.upgradedPID.Load(), a.upgradedStartTicks.Load()
}

func (a *Agent) handleNodeCLIUpgrade(ctx context.Context, rawParams json.RawMessage) (any, *remote.RPCError) {
	ver, proxyOrigin, rpcErr := parseUpgradeParams(rawParams)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if rpcErr := a.tryBeginUpgrade(); rpcErr != nil {
		return nil, rpcErr
	}
	succeeded := false
	defer func() {
		if !succeeded {
			a.endUpgrade()
		}
	}()

	uvPath, rpcErr := a.prepareUVToolUpgrade(ctx)
	if rpcErr != nil {
		return nil, rpcErr
	}
	binBytes, rpcErr := a.downloadVerifiedUpgradeBinary(ctx, ver, proxyOrigin)
	if rpcErr != nil {
		return nil, rpcErr
	}
	stagedBin, rpcErr := stageUpgradeBinary(a.creds.StateDir, ver, binBytes)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if rpcErr := a.runUVToolUpgrade(ctx, uvPath, ver, proxyOrigin); rpcErr != nil {
		return nil, rpcErr
	}
	if rpcErr := updateMigrationStagedBinaryIfExists(a.creds.StateDir, stagedBin); rpcErr != nil {
		return nil, rpcErr
	}
	a.refreshAutostartManifestBestEffort(ctx, stagedBin)
	a.recordPendingAutostartHandoff()
	if rpcErr := a.spawnUpgradedAgent(stagedBin); rpcErr != nil {
		return nil, rpcErr
	}
	succeeded = true
	return map[string]any{"state": "restarting", "version": ver}, nil
}

func (a *Agent) downloadVerifiedUpgradeBinary(ctx context.Context, ver, proxyOrigin string) ([]byte, *remote.RPCError) {
	assetName := officialInferyarddAssetName(ver, runtime.GOOS, runtime.GOARCH)
	sumsURL, binURL := officialInferyarddReleaseURLs(ver, assetName)
	sumsBytes, rpcErr := a.fetchUpgradeResource(ctx, sumsURL, proxyOrigin)
	if rpcErr != nil {
		return nil, rpcErr
	}
	expectedDigest, rpcErr := parseUpgradeSHA256Sums(sumsBytes, assetName)
	if rpcErr != nil {
		return nil, rpcErr
	}
	binBytes, rpcErr := a.fetchUpgradeResource(ctx, binURL, proxyOrigin)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if rpcErr := verifyUpgradeSHA256(binBytes, expectedDigest, assetName); rpcErr != nil {
		return nil, rpcErr
	}
	return binBytes, nil
}

func (a *Agent) fetchUpgradeResource(ctx context.Context, rawURL, proxyOrigin string) ([]byte, *remote.RPCError) {
	if _, rpcErr := validateTrustedUpgradeURL(rawURL); rpcErr != nil {
		return nil, rpcErr
	}
	fetcher := fetchTrustedUpgradeBytes
	if a.opts.UpgradeFetcher != nil {
		fetcher = a.opts.UpgradeFetcher
	}
	data, err := fetcher(ctx, rawURL, proxyOrigin)
	if err != nil {
		return nil, classifyUpgradeFetchError(ctx, err)
	}
	if int64(len(data)) > maxUpgradeBinaryBytes {
		return nil, &remote.RPCError{Code: "cli_upgrade_failed", Message: "downloaded runtime exceeds maximum allowed size"}
	}
	return data, nil
}

func updateMigrationStagedBinaryIfExists(stateDir, stagedBin string) *remote.RPCError {
	migPath := filepath.Join(stateDir, MigrationFileName)
	info, err := os.Lstat(migPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &remote.RPCError{Code: "cli_upgrade_failed", Message: err.Error()}
	}
	if isLinkOrReparse(info) || !info.Mode().IsRegular() {
		return &remote.RPCError{Code: "runtime_symlink_refused", Message: "migration.json must be a regular non-symlink file"}
	}
	doc, err := readExistingJSONMap(migPath)
	if err != nil {
		return &remote.RPCError{Code: "cli_upgrade_failed", Message: err.Error()}
	}
	doc["staged_binary"] = stagedBin
	doc["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	if err := writeAtomicPrivateJSON(migPath, doc); err != nil {
		return &remote.RPCError{Code: "cli_upgrade_failed", Message: err.Error()}
	}
	return nil
}

func (a *Agent) prepareUVToolUpgrade(ctx context.Context) (string, *remote.RPCError) {
	if a.opts.UpgradeSkipUV {
		return "", nil
	}
	pyExe, err := ResolvePythonExecutable(a.pythonOpts())
	if err != nil {
		return "", nil
	}
	uvPath, ok := resolveUVExecutable(a.creds.Config.UVPath)
	if !ok || !isUVManagedInferyardPython(ctx, uvPath, pyExe) {
		return "", &remote.RPCError{
			Code:    "cli_upgrade_unsupported",
			Message: "agent Python CLI is not running from a uv tool install",
			Details: upgradeUnsupportedDetails(a.creds.StateDir),
		}
	}
	return uvPath, nil
}

func upgradeUnsupportedDetails(stateDir string) map[string]any {
	resolvedStateDir := resolvePathLikePython(stateDir)
	isDefault := false
	if defaultDir, err := DefaultStateDir(); err == nil && defaultDir != "" {
		isDefault = sameNormalizedPath(resolvedStateDir, defaultDir)
	}
	return map[string]any{
		"state_dir":         resolvedStateDir,
		"default_state_dir": isDefault,
	}
}

func (a *Agent) runUVToolUpgrade(ctx context.Context, uvPath, ver, proxyOrigin string) *remote.RPCError {
	if uvPath == "" {
		return nil
	}
	cmd := exec.CommandContext(
		ctx, uvPath, "tool", "install", "--color", "never", "--python", "3.15", "--upgrade", "inferyard=="+ver,
	)
	cmd.Env = envWithOptionalProxy(os.Environ(), proxyOrigin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
		}
		return &remote.RPCError{Code: "cli_upgrade_failed", Message: formatUpgradeCmdError(stderr.String(), stdout.String(), err)}
	}
	return nil
}

func resolveUVExecutable(configured string) (string, bool) {
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		if resolved, ok := resolveExecutablePath(trimmed); ok {
			return resolved, true
		}
	}
	return resolveExecutablePath("uv")
}

func isUVManagedInferyardPython(ctx context.Context, uvPath, pyExe string) bool {
	cleanPy := filepath.Clean(pyExe)
	prefix := filepath.Dir(filepath.Dir(cleanPy))
	if prefix == "" || prefix == "." || prefix == string(filepath.Separator) {
		return false
	}
	for _, toolDir := range resolveUVToolDirs(ctx, uvPath) {
		expected := filepath.Join(toolDir, "inferyard")
		if sameNormalizedPath(prefix, expected) {
			return true
		}
	}
	return false
}

func resolveUVToolDirs(ctx context.Context, uvPath string) []string {
	dirs := make([]string, 0, 6)
	if queried := queryUVToolDir(ctx, uvPath); queried != "" {
		dirs = append(dirs, queried)
	}
	if envDir := strings.TrimSpace(os.Getenv("UV_TOOL_DIR")); envDir != "" {
		dirs = append(dirs, envDir)
	}
	if uvDir := filepath.Dir(uvPath); uvDir != "" {
		dirs = append(dirs, filepath.Join(filepath.Dir(uvDir), "tools"))
	}
	dirs = append(dirs, defaultUVToolDirs()...)
	return dedupeStrings(dirs)
}

func queryUVToolDir(ctx context.Context, uvPath string) string {
	if ctx == nil {
		ctx = context.Background()
	}
	qCtx, cancel := context.WithTimeout(ctx, uvToolDirTimeout)
	defer cancel()
	out, err := exec.CommandContext(qCtx, uvPath, "tool", "dir").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func defaultUVToolDirs() []string {
	if runtime.GOOS == "windows" {
		out := make([]string, 0, 2)
		for _, envName := range []string{"APPDATA", "LOCALAPPDATA"} {
			if base := strings.TrimSpace(os.Getenv(envName)); base != "" {
				out = append(out, filepath.Join(base, "uv", "tools"))
			}
		}
		return out
	}
	out := make([]string, 0, 2)
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		out = append(out, filepath.Join(xdg, "uv", "tools"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		out = append(out, filepath.Join(home, ".local", "share", "uv", "tools"))
	}
	return out
}

func sameNormalizedPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	ra, rb := resolvePathLikePython(ca), resolvePathLikePython(cb)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb) || strings.EqualFold(ra, rb)
	}
	return ca == cb || ra == rb
}

func envWithOptionalProxy(base []string, proxyOrigin string) []string {
	if proxyOrigin == "" {
		return base
	}
	out := make([]string, 0, len(base)+4)
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if ok && isProxyEnvKey(k) {
			continue
		}
		out = append(out, entry)
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		out = append(out, key+"="+proxyOrigin)
	}
	return out
}

func isProxyEnvKey(key string) bool {
	return strings.EqualFold(key, "HTTP_PROXY") || strings.EqualFold(key, "HTTPS_PROXY")
}

func formatUpgradeCmdError(stderr, stdout string, err error) string {
	if msg := strings.TrimSpace(stderr); msg != "" {
		return msg
	}
	if msg := strings.TrimSpace(stdout); msg != "" {
		return msg
	}
	return err.Error()
}

func (a *Agent) refreshAutostartManifestBestEffort(ctx context.Context, stagedBin string) {
	if a.opts.UpgradeSkipUV || !a.autostartInstalled() {
		return
	}
	pyExe, err := ResolvePythonExecutable(a.pythonOpts())
	if err != nil {
		return
	}
	payload := map[string]any{
		"state_dir": a.creds.StateDir,
		"command":   []string{stagedBin, "node", "connect", "--state-dir", a.creds.StateDir},
	}
	rawIn, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	refreshCtx, cancel := context.WithTimeout(ctx, autostartRefreshTimeout)
	defer cancel()
	cmd := exec.CommandContext(refreshCtx, pyExe, "-P", "-c", pyAutostartRefreshCode)
	cmd.Env = append(statelessPythonEnv(a.pythonOpts().Env), "INFERYARD_AUTOSTART_NO_SPAWN=1")
	cmd.Stdin = bytes.NewReader(rawIn)
	_ = cmd.Run()
}

func (a *Agent) buildUpgradedAgentArgs() []string {
	args := []string{"node", "connect", "--state-dir", a.creds.StateDir}
	if len(a.opts.HubAddrs) == 0 {
		return args
	}
	for _, addr := range a.hubAddrs {
		args = append(args, "--hub", addr)
	}
	return args
}

func (a *Agent) spawnUpgradedAgent(stagedBin string) *remote.RPCError {
	cmd := exec.Command(stagedBin, a.buildUpgradedAgentArgs()...)
	cmd.Env = os.Environ()
	cmd.Stdin = nil
	configureDetachedUpgradeCmd(cmd)
	if err := cmd.Start(); err != nil {
		return &remote.RPCError{Code: "cli_upgrade_failed", Message: err.Error()}
	}
	pid := int64(cmd.Process.Pid)
	a.upgradedPID.Store(pid)
	if ticks, err := proctree.StartTicks(pid); err == nil && ticks > 0 {
		a.upgradedStartTicks.Store(ticks)
	} else {
		a.upgradedStartTicks.Store(0)
	}
	go func() {
		_ = cmd.Wait()
		if !a.superseded.Load() {
			a.endUpgrade()
		}
	}()
	return nil
}
