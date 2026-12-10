package provisioning

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func psEnvMap(override map[string]string) map[string]string {
	if override != nil {
		return override
	}
	out := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = v
		}
	}
	return out
}

func psLookupEnv(env map[string]string, key, system string) (string, bool) {
	if v, ok := env[key]; ok {
		return v, true
	}
	if system == "Windows" {
		for k, v := range env {
			if strings.EqualFold(k, key) {
				return v, true
			}
		}
	}
	return "", false
}

func psSearchPath(env map[string]string, system string) string {
	if env != nil {
		if v, ok := psLookupEnv(env, "PATH", system); ok {
			return v
		}
	}
	return os.Getenv("PATH")
}

func psLookPathIn(name, searchPath, system string) string {
	if searchPath == "" || name == "" {
		return ""
	}
	exts := []string{""}
	if system == "Windows" && filepath.Ext(name) == "" {
		exts = []string{".exe", ".cmd", ".bat", ""}
	}
	for _, dir := range filepath.SplitList(searchPath) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			cand := filepath.Join(dir, name+ext)
			if info, err := os.Stat(cand); err == nil && psFileExecutable(info, system) {
				if abs, aErr := filepath.Abs(cand); aErr == nil {
					return abs
				}
				return cand
			}
		}
	}
	return ""
}

func psPickVenvPython(venvDir, preferred, system string) string {
	type dirSpec struct {
		dir   string
		names []string
	}
	search := []dirSpec{{filepath.Join(venvDir, "bin"), []string{"python", "python3"}}}
	if system == "Windows" {
		search = []dirSpec{
			{filepath.Join(venvDir, "Scripts"), []string{"python.exe", "python"}},
			{venvDir, []string{"python.exe", "python"}},
		}
	}
	allowedParents := map[string]bool{}
	for _, s := range search {
		allowedParents[filepath.Clean(s.dir)] = true
	}
	var cands []string
	seen := map[string]bool{}
	add := func(p string) {
		if c := filepath.Clean(p); !seen[c] {
			seen[c] = true
			cands = append(cands, c)
		}
	}
	if preferred != "" && allowedParents[filepath.Clean(filepath.Dir(preferred))] {
		add(preferred)
	}
	for _, s := range search {
		for _, n := range s.names {
			add(filepath.Join(s.dir, n))
		}
	}
	for _, p := range cands {
		if info, err := os.Stat(p); err == nil && psFileExecutable(info, system) {
			return p
		}
	}
	return ""
}

// PolystrataCUDA13Wheels lists the pinned CUDA 13 Python runtime wheels for Linux/Windows CUDA engine-only installs.
var PolystrataCUDA13Wheels = []string{"nvidia-cublas==13.0.2.14", "nvidia-cuda-runtime==13.0.96"}

func psInstallVenvPackages(
	ctx context.Context, venvPy, reqFile string, extra []string,
	uvExe, proxyOrigin string, timeout time.Duration, envOverride map[string]string,
	pipInstaller func(string, string, []string) error,
) error {
	if reqFile == "" && len(extra) == 0 {
		return nil
	}
	if pipInstaller != nil {
		return pipInstaller(venvPy, reqFile, extra)
	}
	var cmd []string
	if uvExe != "" {
		cmd = []string{uvExe, "pip", "install", "--python", venvPy}
	} else {
		cmd = []string{venvPy, "-m", "pip", "install"}
	}
	if reqFile != "" {
		cmd = append(cmd, "-r", reqFile)
	}
	cmd = append(cmd, extra...)
	return psRunVenvSubprocess(ctx, cmd, proxyOrigin, envOverride, min(timeout, 600*time.Second), true)
}

// PreparePolystrataEngineOnly installs/upgrades PolyStrata runtime, `.venv`, and prebuilt `strata-poly` without models.
func PreparePolystrataEngineOnly(ctx context.Context, opts PolystrataPrepareOptions) (map[string]any, error) {
	prebuiltSHA, err := ValidateSHA256(opts.PrebuiltExpectedSHA256)
	if err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 1800 * time.Second
	}
	remote, localArchive, kind, expectedSHA, outPath, dataPath, err := psResolvePrepareSetup(opts, nil)
	if err != nil {
		return nil, err
	}
	pf, err := RunPolystrataPreflight(ctx, PolystrataPreflightOptions{
		OutDir: outPath, DataDir: dataPath, EngineOnly: true, PrebuiltSource: opts.PrebuiltSource,
		Backend: opts.Backend, ProxyOrigin: opts.ProxyOrigin, Timeout: timeout, Resume: opts.Resume,
		VenvPython: opts.Python, PlatformInfo: opts.PlatformInfo, MacOSVersion: opts.MacOSVersion,
		LinuxVenvCheck: opts.LinuxVenvCheck, GPUProbe: opts.GPUProbe, DiskFreeFn: opts.DiskFreeFn, Env: opts.Env,
	})
	if err != nil {
		return nil, err
	}
	sys, arch := pf.Platform, pf.Architecture
	reusedRuntime, err := psAcquirePolystrataRuntimeTree(ctx, outPath, remote, localArchive, kind, expectedSHA, opts.Resume, timeout, opts.ProxyOrigin, opts.Client, opts.Emitter)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataPath, 0o755); err != nil {
		return nil, diskErr(err)
	}
	s3, s4, st := 3, 4, 4
	venvDetail := "creating Python environment"
	if pf.ReuseExistingVenv {
		venvDetail = "reusing Python environment"
	}
	opts.Emitter.Emit("setup_engine", 0, nil, &s3, &st, nil, venvDetail, true)
	var venvBackup *psStagedBackup
	if opts.Resume && !pf.ReuseExistingVenv {
		if venvBackup, err = psStageDirBackup(filepath.Join(outPath, ".venv")); err != nil {
			return nil, err
		}
	}
	effBackend := opts.Backend
	var pub *psStagedBackup
	rollbackAll := func() {
		pub.rollback()
		venvBackup.rollback()
	}
	reuseFlag := pf.ReuseExistingVenv
	venvPy, err := psEnsurePolystrataVenv(ctx, outPath, sys, timeout, opts.VenvCreatorFn, opts.Python, pf.VenvCreator, &reuseFlag, opts.ProxyOrigin, opts.Env, opts.LinuxVenvCheck)
	if err != nil {
		rollbackAll()
		return nil, err
	}
	if opts.PrebuiltSource != "" {
		pub, err = psInstallPrebuiltBinary(ctx, outPath, opts.PrebuiltSource, prebuiltSHA, sys, arch, opts.Backend, timeout, opts.ProxyOrigin, opts.Client, opts.Emitter)
		if err != nil {
			rollbackAll()
			return nil, err
		}
		if pub.backend != "" {
			effBackend = pub.backend
		}
	}
	reqFile := ""
	for _, cand := range []string{filepath.Join(outPath, "terminal", "requirements.txt"), filepath.Join(outPath, "requirements.txt")} {
		if psIsRegularNonSymlink(cand) {
			reqFile = cand
			break
		}
	}
	var extraWheels []string
	if (sys == "Linux" || sys == "Windows") && effBackend == "cuda" {
		extraWheels = PolystrataCUDA13Wheels
	}
	uvExe := ""
	if pf.VenvCreator != nil && pf.VenvCreator.Kind == "uv" {
		uvExe = pf.VenvCreator.Executable
	} else {
		uvExe = psFindUVExecutable(ctx, opts.Env, sys, false, false)
	}
	opts.Emitter.Emit("setup_engine", 0, nil, &s3, &st, nil, "installing runtime packages", true)
	if err := psInstallVenvPackages(ctx, venvPy, reqFile, extraWheels, uvExe, opts.ProxyOrigin, timeout, opts.Env, opts.PipInstallerFn); err != nil {
		rollbackAll()
		return nil, err
	}
	opts.Emitter.Emit("verifying", 0, nil, &s4, &st, nil, "verifying PolyStrata engine", true)
	binaries, _, instMap, err := psVerifyPolystrataInstallation(outPath, dataPath, sys, false, "")
	if err != nil {
		rollbackAll()
		return nil, err
	}
	instPath, err := psWriteInstallationFile(filepath.Join(outPath, InstallationFileName), instMap, opts.Resume)
	if err != nil {
		rollbackAll()
		return nil, err
	}
	pub.commit()
	venvBackup.commit()
	pct := 100.0
	opts.Emitter.Emit("verifying", 0, nil, &s4, &st, &pct, "PolyStrata engine verified", true)
	var verVal, bkVal any
	if v := psReadBuildVersion(outPath, sys); v != "" {
		verVal = v
	}
	if b := firstNonEmpty(psReadBuildBackend(outPath, sys), effBackend); b != "" {
		bkVal = b
	}
	return map[string]any{
		"out": outPath, "data_dir": dataPath, "installation_path": instPath, "installation": instMap,
		"version": verVal, "backend": bkVal, "engine_only": true, "binaries": binaries,
		"resumed": opts.Resume && reusedRuntime, "ready_to_run": true, "model_requests_sent": 0,
	}, nil
}
