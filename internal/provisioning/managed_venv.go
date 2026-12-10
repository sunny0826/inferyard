package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"inferyard/internal/engines"
	"inferyard/internal/evidence"
)

const (
	defaultUVVenvTimeout    = 300 * time.Second
	defaultUVInstallTimeout = 1800 * time.Second
)

// ManagedVenvOptions configures PrepareManagedVenv (`engine prepare-venv`).
type ManagedVenvOptions struct {
	OutDir         string
	Family         string
	Packages       []string
	WheelURLs      []string
	Python         string // default "3.12"
	Version        string
	ReleaseID      string
	BuildID        string
	SourceURL      string
	ProxyOrigin    string
	Upgrade        bool
	UVPath         string
	UVTimeout      time.Duration
	ProgressStream io.Writer
	OnProgress     ProgressCallback
	Emitter        *ProgressEmitter
}

// FindUV locates a usable `uv` binary in INFERYARD_UV_DIR, user bin dirs, PATH, or INFERYARD_TOOLS_DIR.
func FindUV() string {
	isWin := runtime.GOOS == "windows"
	exe := "uv"
	if isWin {
		exe = "uv.exe"
	}
	var cands []string
	if uvDir := os.Getenv("INFERYARD_UV_DIR"); uvDir != "" {
		cands = append(cands, filepath.Join(uvDir, exe))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands,
			filepath.Join(home, ".local", "share", "inferyard", "bin", exe),
			filepath.Join(home, ".local", "bin", exe),
		)
	}
	if found, err := exec.LookPath("uv"); err == nil && found != "" {
		cands = append(cands, found)
	}
	if toolsDir := strings.TrimSpace(os.Getenv("INFERYARD_TOOLS_DIR")); toolsDir != "" {
		cands = append(cands, filepath.Join(toolsDir, exe))
	}
	seen := map[string]bool{}
	for _, cand := range cands {
		key := cand
		if isWin {
			key = strings.ToLower(cand)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		info, err := os.Stat(cand)
		if err != nil || !info.Mode().IsRegular() || (!isWin && info.Mode().Perm()&0o111 == 0) {
			continue
		}
		return cand
	}
	return ""
}

func managedVenvPython(venvDir string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(venvDir, "Scripts", "python.exe")
	}
	return filepath.Join(venvDir, "bin", "python3")
}

// ValidateManagedVenvTarget ensures unitDir is a non-symlink managed venv directory for expectedFamily.
func ValidateManagedVenvTarget(unitDir, expectedFamily string) error {
	if expectedFamily == "" {
		return errors.New("family is required for managed_venv upgrade")
	}
	info, err := os.Lstat(unitDir)
	if err != nil || isLinkedInfo(info) || !info.IsDir() {
		return errors.New("managed_venv directory is missing or symlinked")
	}
	doc := readJSONDictNoSymlink(filepath.Join(unitDir, "installation.json"))
	if doc == nil {
		return errors.New("managed_venv installation.json not found or invalid")
	}
	if fam, _ := doc["family"].(string); strings.TrimSpace(fam) != expectedFamily {
		return errors.New("managed_venv family mismatch")
	}
	venvDir := filepath.Join(unitDir, "venv")
	if !isRegularDir(venvDir) {
		return errors.New("managed_venv directory is missing or symlinked")
	}
	unitReal, err := evidence.ResolvePathStrict(unitDir)
	if err != nil {
		return errors.New("managed_venv directory is missing or symlinked")
	}
	venvPy := managedVenvPython(venvDir)
	if pyInfo, err := os.Stat(venvPy); err != nil || !pyInfo.Mode().IsRegular() {
		return errors.New("managed_venv python is missing or outside engine directory")
	}
	if parentReal, err := evidence.ResolvePathStrict(filepath.Dir(venvPy)); err != nil || !isRelativeTo(parentReal, unitReal) {
		return errors.New("managed_venv python is missing or outside engine directory")
	}
	return nil
}

func readJSONDictNoSymlink(p string) map[string]any {
	if !isRegularFile(p) {
		return nil
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return doc
}

func cleanVenvSpecs(raw []string) ([]string, error) {
	specs := make([]string, 0, len(raw))
	for _, item := range raw {
		if strings.ContainsAny(item, "\x00\r\n") {
			return nil, NewPrepError("invalid_input", 2, nil)
		}
		text := strings.TrimSpace(item)
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "-") {
			return nil, NewPrepError("invalid_input", 2, nil)
		}
		specs = append(specs, text)
	}
	return specs, nil
}

func refreshInstallationVersion(destDir, family, fallback string) string {
	instPath := filepath.Join(destDir, "installation.json")
	if !isRegularFile(instPath) {
		return ""
	}
	resolved := readVenvPackageVersion(filepath.Join(destDir, "venv"), family)
	if resolved == "" {
		resolved = strings.TrimSpace(fallback)
	}
	if resolved == "" {
		return ""
	}
	if doc := readJSONDictNoSymlink(instPath); doc != nil {
		doc["version"] = resolved
		if raw, err := marshalIndentedJSON(doc); err == nil {
			_ = atomicWriteFile(instPath, raw, ".installation.json.")
		}
	}
	return resolved
}

func fallbackReceiptField(value string, receipt map[string]any, key string) string {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		return trimmed
	}
	if receipt != nil {
		if s, ok := receipt[key].(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func runUVCommand(ctx context.Context, uvBin string, args, env []string, timeout time.Duration, quietStdout bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, uvBin, args...)
	cmd.Env, cmd.Stdin, cmd.WaitDelay = env, nil, 200*time.Millisecond
	if quietStdout {
		cmd.Stdout = io.Discard
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return NewPrepError("engine_install_failed", 2, map[string]any{"failure_cause": "uv_timeout"})
		}
		code := 1
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			code = exitErr.ExitCode()
		}
		return NewPrepError("engine_install_failed", 2, map[string]any{
			"failure_cause": extractSubprocessError(stderrBuf.Bytes(), code),
		})
	}
	return nil
}

func prepareVenvTargetDir(opts ManagedVenvOptions, family string) (target, createdRoot string, existing map[string]any, err error) {
	if opts.Upgrade {
		if err := ValidateManagedVenvTarget(opts.OutDir, family); err != nil {
			return "", "", nil, NewPrepError("invalid_input", 2, map[string]any{"failure_cause": err.Error()})
		}
		target, err = evidence.ResolvePathStrict(opts.OutDir)
		if err != nil {
			return "", "", nil, diskErr(err)
		}
		return target, "", ReadManagedEngineReceipt(target), nil
	}
	absTarget, err := evidence.AbsolutePreserveLinks(opts.OutDir)
	if err != nil {
		return "", "", nil, diskErr(err)
	}
	if info, lErr := os.Lstat(absTarget); lErr == nil && isLinkedInfo(info) {
		return "", "", nil, NewPrepError("unsafe_output_path", 2, nil)
	} else if errors.Is(lErr, os.ErrNotExist) {
		if mErr := os.MkdirAll(filepath.Dir(absTarget), 0o755); mErr != nil {
			return "", "", nil, diskErr(mErr)
		}
	}
	if target, err = validateNewPath(opts.OutDir, nil); err != nil {
		return "", "", nil, err
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		return "", "", nil, mapOutputTreeErr(err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(target, 0o700)
	}
	return target, target, nil, nil
}

// PrepareManagedVenv creates or upgrades a managed Python venv engine with installation.json and receipt.
func PrepareManagedVenv(ctx context.Context, opts ManagedVenvOptions) (map[string]any, error) {
	if err := checkCtx(ctx); err != nil {
		return nil, err
	}
	family := strings.TrimSpace(opts.Family)
	if _, ok := managedVenvFamilies[family]; !ok {
		return nil, NewPrepError("invalid_input", 2, map[string]any{"failure_cause": "unsupported_family"})
	}
	wheels, err := cleanVenvSpecs(opts.WheelURLs)
	if err != nil {
		return nil, err
	}
	pkgs, err := cleanVenvSpecs(opts.Packages)
	if err != nil {
		return nil, err
	}
	if len(wheels) == 0 && len(pkgs) == 0 {
		return nil, NewPrepError("invalid_input", 2, map[string]any{"failure_cause": "managed_venv_packages_required"})
	}
	if opts.UVTimeout < 0 {
		return nil, NewPrepError("invalid_input", 2, nil)
	}
	venvTimeout, installTimeout := defaultUVVenvTimeout, defaultUVInstallTimeout
	if opts.UVTimeout > 0 {
		venvTimeout, installTimeout = opts.UVTimeout, opts.UVTimeout
	}
	uvBin := strings.TrimSpace(opts.UVPath)
	if uvBin == "" {
		uvBin = FindUV()
	}
	if uvBin == "" {
		return nil, NewPrepError("engine_install_failed", 2, map[string]any{"failure_cause": "uv_not_found"})
	}
	env, err := ApplySubprocessProxyEnv(os.Environ(), strings.TrimSpace(opts.ProxyOrigin), "")
	if err != nil {
		return nil, err
	}
	emitter := resolveEngineEmitter(opts.Emitter, opts.ProgressStream, opts.OnProgress)
	quietStdout := opts.ProgressStream != nil || opts.Emitter != nil

	emitter.Emit("creating_venv", 0, nil, nil, nil, nil, "", false)
	target, createdRoot, existingReceipt, err := prepareVenvTargetDir(opts, family)
	if err != nil {
		return nil, err
	}
	succeeded := false
	defer func() {
		if !succeeded && createdRoot != "" {
			_ = os.RemoveAll(createdRoot)
		}
	}()

	venvDir := filepath.Join(target, "venv")
	venvPy := managedVenvPython(venvDir)
	if !opts.Upgrade {
		if strings.ContainsAny(opts.Python, "\x00\r\n") {
			return nil, NewPrepError("invalid_input", 2, nil)
		}
		pyVer := strings.TrimSpace(opts.Python)
		if pyVer == "" {
			pyVer = "3.12"
		}
		if strings.HasPrefix(pyVer, "-") {
			return nil, NewPrepError("invalid_input", 2, nil)
		}
		if err := runUVCommand(ctx, uvBin, []string{"venv", "--python", pyVer, venvDir}, env, venvTimeout, quietStdout); err != nil {
			return nil, err
		}
	}

	emitter.Emit("installing_packages", 0, nil, nil, nil, nil, "", false)
	pipArgs := []string{"pip", "install"}
	if opts.Upgrade {
		pipArgs = append(pipArgs, "--upgrade")
	}
	pipArgs = append(append(append(pipArgs, "--python", venvPy), wheels...), pkgs...)
	if err := runUVCommand(ctx, uvBin, pipArgs, env, installTimeout, quietStdout); err != nil {
		return nil, err
	}
	if len(findVenvDistInfos(venvDir, family)) == 0 {
		return nil, NewPrepError("engine_install_failed", 2, map[string]any{"failure_cause": "engine_package_missing:" + family})
	}

	emitter.Emit("registering_engine", 0, nil, nil, nil, nil, "", false)
	instPath := filepath.Join(target, "installation.json")
	if !opts.Upgrade || !isRegularFileFollow(instPath) {
		execRes, err := engines.InitInstallation(ctx, engines.InitInstallationOptions{
			Family: family, Executable: venvPy, OutPath: instPath,
			WorkingDirectory: target, RuntimeRoots: []string{venvDir},
		})
		if err != nil {
			return nil, NewPrepError("engine_install_failed", 2, map[string]any{"failure_cause": "io_error"})
		}
		if execRes.ExitCode != 0 {
			cause := "io_error"
			if len(execRes.Limitations) > 0 && execRes.Limitations[0] != "" {
				cause = execRes.Limitations[0]
			}
			return nil, NewPrepError("engine_install_failed", 2, map[string]any{"failure_cause": cause})
		}
	}

	fallbackVer := InferManagedVersion(family, opts.Version, "", pkgs, wheels, "")
	resolvedVer := refreshInstallationVersion(target, family, fallbackVer)
	effSource := SanitizeReceiptSourceURL(opts.SourceURL)
	if effSource == "" && len(wheels) > 0 {
		effSource = SanitizeReceiptSourceURL(wheels[0])
	}
	if effSource == "" {
		effSource = SanitizeReceiptSourceURL(fallbackReceiptField("", existingReceipt, "source_url"))
	}
	installedAt := ""
	if opts.Upgrade {
		installedAt = fallbackReceiptField("", existingReceipt, "installed_at")
	}
	receiptPath, err := WriteManagedEngineReceipt(target, ManagedEngineReceiptOptions{
		Family: family, InstallMode: ManagedVenvInstallMode, Version: resolvedVer,
		ReleaseID: fallbackReceiptField(opts.ReleaseID, existingReceipt, "release_id"),
		BuildID:   fallbackReceiptField(opts.BuildID, existingReceipt, "build_id"),
		SourceURL: effSource, InstalledAt: installedAt,
	})
	if err != nil {
		return nil, err
	}
	if err := SyncDirectory(target); err != nil {
		return nil, diskErr(err)
	}
	succeeded = true

	var verOut any
	if resolvedVer != "" {
		verOut = resolvedVer
	}
	return map[string]any{
		"out": target, "family": family, "installation_path": instPath,
		"managed_receipt": receiptPath, "install_mode": ManagedVenvInstallMode,
		"version": verOut, "status": "done",
	}, nil
}

func isRegularFileFollow(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}
