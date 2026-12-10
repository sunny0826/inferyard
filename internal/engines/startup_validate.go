package engines

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
)

const (
	omlxProcessTitle            = "omlx-server"
	managedMLXFormalCanonical   = "<managed:local_engine/mlx_server.py>"
	managedMLXDiagCanonical     = "<managed:engine_fit/mlx_server.py>"
	legacyArgMismatchReasonCode = "startup_arguments_mismatch"
)

// StartupValidationInput holds expected local-engine configuration and observed
// live process state for ValidateLocalStartup.
type StartupValidationInput struct {
	// Expected local-engine configuration and installation declaration.
	Family               string
	ExpectedExecutable   string
	ExpectedCWD          string
	DeclarationCWD       string
	StartupArgs          []string
	ModelPath            string
	ContextSize          int
	PolystrataConfigPath string
	BootstrapPath        string

	// Observed live process state.
	Executable string
	Argv       []string
	CWD        string

	// Optional Go-materialized MLX script layout for cross-version/legacy remapping.
	MaterializedMLX *embedded.MLXMaterialized

	// RejectOMLXRewrittenArgv rejects setproctitle("omlx-server") live argv.
	// Set true during `config create --service-pid` candidate adoption; keep
	// false during `config bind` so verified oMLX rewritten argv is accepted.
	RejectOMLXRewrittenArgv bool

	// PlatformSystem optionally overrides runtime.GOOS ("Darwin", "Linux", "Windows")
	// for venv base Python resolution.
	PlatformSystem string
}

// ValidateLocalStartup mirrors platforms/local_engines/startup.py:validate_startup.
func ValidateLocalStartup(in StartupValidationInput) error {
	if in.ExpectedCWD == "" || in.CWD == "" {
		return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
	}
	if !isStrataFamily(in.Family) && in.DeclarationCWD != "" && in.ExpectedCWD != in.DeclarationCWD {
		return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
	}
	expCWD, err := evidence.ResolvePath(in.ExpectedCWD)
	if err != nil {
		return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
	}
	obsCWD, err := evidence.ResolvePath(in.CWD)
	if err != nil || !sameResolvedPath(obsCWD, expCWD) {
		return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
	}
	if !executableMatches(in.Family, in.Executable, in.ExpectedExecutable, in.PlatformSystem) {
		return &evidence.PreflightError{Code: "local_engine_executable_mismatch"}
	}
	if len(in.Argv) == 0 {
		return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
	}
	if in.Family == "omlx" && IsOMLXRewrittenArgv(in.Argv) {
		if in.RejectOMLXRewrittenArgv {
			return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
		}
	} else {
		liveComp := comparableStartupArgs(in.Family, in.Argv[1:], in.MaterializedMLX, in.BootstrapPath)
		declComp := comparableStartupArgs(in.Family, in.StartupArgs, in.MaterializedMLX, in.BootstrapPath)
		if !slices.Equal(liveComp, declComp) {
			return &evidence.PreflightError{Code: "local_engine_startup_mismatch"}
		}
	}
	return validateLocalArguments(
		in.Family,
		in.StartupArgs,
		in.ModelPath,
		in.ContextSize,
		in.PolystrataConfigPath,
		in.ExpectedCWD,
		in.BootstrapPath,
		true,
	)
}

// IsOMLXRewrittenArgv reports whether argv was overwritten by oMLX's
// setproctitle("omlx-server"), including Darwin's trailing empty argv slots.
func IsOMLXRewrittenArgv(argv []string) bool {
	if len(argv) == 0 || argv[0] != omlxProcessTitle {
		return false
	}
	for _, arg := range argv[1:] {
		if arg != "" {
			return false
		}
	}
	return true
}

// ExecutableMatches mirrors startup.py:_executable_matches, including venv base Python resolution.
func ExecutableMatches(family, actual, declared string) bool {
	return executableMatches(family, actual, declared, "")
}

func executableMatches(family, actual, declared, system string) bool {
	if actual == "" || declared == "" {
		return false
	}
	actualRes, err := evidence.ResolvePath(actual)
	if err != nil {
		return false
	}
	declaredRes, err := evidence.ResolvePath(declared)
	if err != nil {
		return false
	}
	if sameResolvedPath(actualRes, declaredRes) {
		return true
	}
	if isDirectoryFamily(family) || isStrataFamily(family) {
		if basePy := venvBasePython(declared, system); basePy != "" && sameResolvedPath(actualRes, basePy) {
			return true
		}
		_, base := splitParentBaseRaw(actualRes)
		return strings.Contains(strings.ToLower(base), "python")
	}
	return false
}

func venvBasePython(declared, system string) string {
	if system == "" {
		system, _ = currentPlatform()
	}
	parentRaw, _ := splitParentBaseRaw(declared)
	if parentRaw == "" {
		return ""
	}
	grandParentRaw, _ := splitParentBaseRaw(parentRaw)
	if grandParentRaw == "" {
		return ""
	}
	cfg := readPyvenvCfg(evidence.JoinRaw(grandParentRaw, "pyvenv.cfg"), false)
	if cfg == nil {
		return ""
	}
	homeDir := cfg["home"]
	if homeDir == "" || !isDir(homeDir) {
		return ""
	}
	names := []string{"python3", "python"}
	if system == "Windows" {
		names = []string{"python.exe", "python"}
	}
	for _, name := range names {
		cand := evidence.JoinRaw(homeDir, name)
		if isRegularFile(cand) {
			if res, ok := safeResolve(cand); ok {
				return res
			}
		}
	}
	return ""
}

// NormalizeLegacyStartupArgs mirrors startup.py:normalize_legacy_startup_args and
// remaps managed Python/Go MLX script paths via embedded.RemapManagedMLXScript.
func NormalizeLegacyStartupArgs(
	family string,
	args []string,
	materialized *embedded.MLXMaterialized,
) []string {
	return normalizeLegacyStartupArgs(family, args, materialized, "")
}

func comparableStartupArgs(
	family string,
	args []string,
	materialized *embedded.MLXMaterialized,
	bootstrapPath string,
) []string {
	if family == "omlx" {
		rest := args[skipPythonFlags(args):]
		if stripped, ok := stripOMLXEntrypoint(rest); ok {
			out := make([]string, 0, 1+len(stripped))
			out = append(out, "serve")
			return append(out, stripped...)
		}
		return append([]string(nil), args...)
	}
	return normalizeLegacyStartupArgs(family, args, materialized, bootstrapPath)
}

func normalizeLegacyStartupArgs(
	family string,
	args []string,
	materialized *embedded.MLXMaterialized,
	bootstrapPath string,
) []string {
	if family != "mlx-lm" && family != "vllm" {
		return append([]string(nil), args...)
	}
	start := skipPythonFlags(args)
	rest := args[start:]
	if len(rest) >= 2 && isLegacyBootstrapPath(rest[0], bootstrapPath) && rest[1] == family {
		tail := rest[2:]
		if family == "mlx-lm" {
			eff := effectiveMLXMaterialized(materialized)
			out := make([]string, 0, 1+len(tail))
			out = append(out, eff.FormalPath)
			return append(out, tail...)
		}
		out := make([]string, 0, 2+len(tail))
		out = append(out, "-m", "vllm.entrypoints.openai.api_server")
		return append(out, tail...)
	}
	if family == "mlx-lm" && len(rest) >= 1 {
		if remapped, ok := remapMLXScriptArg(rest[0], materialized); ok {
			out := append([]string(nil), args...)
			out[start] = remapped
			return out
		}
	}
	return append([]string(nil), args...)
}

func effectiveMLXMaterialized(mat *embedded.MLXMaterialized) embedded.MLXMaterialized {
	eff := embedded.MLXMaterialized{
		FormalPath:     managedMLXFormalCanonical,
		DiagnosticPath: managedMLXDiagCanonical,
	}
	if mat != nil {
		if mat.FormalPath != "" {
			eff.FormalPath = mat.FormalPath
		}
		if mat.DiagnosticPath != "" {
			eff.DiagnosticPath = mat.DiagnosticPath
		}
	}
	return eff
}

func remapMLXScriptArg(raw string, mat *embedded.MLXMaterialized) (string, bool) {
	eff := effectiveMLXMaterialized(mat)
	if remapped, ok := embedded.RemapManagedMLXScript(raw, eff); ok {
		return remapped, true
	}
	if mat == nil || !filepath.IsAbs(raw) {
		return raw, false
	}
	rawRes, err := evidence.ResolvePath(raw)
	if err != nil {
		return raw, false
	}
	if mat.FormalPath != "" && filepath.IsAbs(mat.FormalPath) {
		if formalRes, fErr := evidence.ResolvePath(mat.FormalPath); fErr == nil && sameResolvedPath(rawRes, formalRes) {
			return eff.FormalPath, true
		}
	}
	if mat.DiagnosticPath != "" && filepath.IsAbs(mat.DiagnosticPath) {
		if diagRes, dErr := evidence.ResolvePath(mat.DiagnosticPath); dErr == nil && sameResolvedPath(rawRes, diagRes) {
			return eff.DiagnosticPath, true
		}
	}
	return raw, false
}

// ValidateOfflineEndpoint mirrors contracts/endpoint.py and offline.py loopback policy checks.
func ValidateOfflineEndpoint(endpoint string) error {
	return config.ValidateEndpoint(endpoint)
}

// IsLoopbackEndpoint reports whether endpoint satisfies the offline loopback origin contract.
func IsLoopbackEndpoint(endpoint string) bool {
	return ValidateOfflineEndpoint(endpoint) == nil
}

// MatchLegacyStartupArgs mirrors config/service_binding.py: replaces existing
// --host/--port values on expectedArgs and compares against sanitized liveCommand[1:].
func MatchLegacyStartupArgs(expectedArgs, liveCommand []string, host string, port int) error {
	if len(liveCommand) == 0 {
		return &config.PreparationError{Code: 2, Reason: legacyArgMismatchReasonCode}
	}
	replacements := make(map[string]string, 2)
	if host != "" {
		replacements["--host"] = host
	}
	if port > 0 {
		replacements["--port"] = strconv.Itoa(port)
	}
	expected := ReplaceStartupArguments(expectedArgs, replacements)
	if !slices.Equal(SanitizedStartupArguments(liveCommand[1:]), expected) {
		return &config.PreparationError{Code: 2, Reason: legacyArgMismatchReasonCode}
	}
	return nil
}

// CanonicalArgvSHA256 computes SHA-256 over NUL-delimited, NUL-terminated argv bytes,
// matching service.py / offline.py: hashlib.sha256(b"\0".join(os.fsencode(a)...) + b"\0").
func CanonicalArgvSHA256(argv []string) string {
	var buf bytes.Buffer
	for i, arg := range argv {
		if i > 0 {
			buf.WriteByte(0)
		}
		buf.WriteString(arg)
	}
	buf.WriteByte(0)
	return sha256Hex(buf.Bytes())
}

// CanonicalPathSHA256 computes SHA-256 over the raw path string bytes,
// matching service.py / offline.py: hashlib.sha256(os.fsencode(path)).
func CanonicalPathSHA256(path string) string {
	return sha256Hex([]byte(path))
}

// ReconcilePolystrataSiblingConfig mirrors config/local_engines/binding.py's
// _reconcile_polystrata_sibling_config for hash-verified sibling --config paths.
func ReconcilePolystrataSiblingConfig(
	family string,
	startupArgs []string,
	configPath string,
	configSHA256 string,
	liveArgv []string,
) ([]string, string, bool) {
	if !isStrataFamily(family) || len(liveArgv) < 2 {
		return startupArgs, configPath, false
	}
	liveCfgRaw, found, err := OptionalStartupArgValue(liveArgv[2:], []string{"--config"})
	if err != nil || !found || liveCfgRaw == "" || liveCfgRaw == configPath {
		return startupArgs, configPath, false
	}
	if _, _, absOK := parseAbsPathStrict(liveCfgRaw); !absOK {
		return startupArgs, configPath, false
	}
	if isSymlink(liveCfgRaw) || !isRegularFile(liveCfgRaw) {
		return startupArgs, configPath, false
	}
	if _, err := config.HashFile(context.Background(), liveCfgRaw, configSHA256); err != nil {
		return startupArgs, configPath, false
	}
	rewritten := ReplaceStartupArguments(startupArgs, map[string]string{"--config": liveCfgRaw})
	if !slices.Equal(rewritten, liveArgv[1:]) {
		return startupArgs, configPath, false
	}
	return rewritten, liveCfgRaw, true
}

func sameResolvedPath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
