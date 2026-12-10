package preparation

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"inferyard/internal/config"
	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/provisioning"
)

var hfQuantMethods = map[string]bool{
	"awq":                true,
	"awq_marlin":         true,
	"bitsandbytes":       true,
	"compressed-tensors": true,
	"eetq":               true,
	"exl2":               true,
	"fbgemm_fp8":         true,
	"fp8":                true,
	"gptq":               true,
	"gptq_marlin":        true,
	"hqq":                true,
	"marlin":             true,
	"modelopt":           true,
	"quark":              true,
	"smoothquant":        true,
}

func expandUserStatePath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

// ResolveMLXStateDir resolves the runtime state directory used for materializing
// embedded MLX scripts, matching INFERYARD_NODE_STATE_DIR or ~/.inferyard/node.
func ResolveMLXStateDir() string {
	if configured := strings.TrimSpace(os.Getenv(stateDirEnvVar)); configured != "" {
		return expandUserStatePath(configured)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return expandUserStatePath(filepath.Join(home, ".inferyard", "node"))
	}
	return filepath.Clean(filepath.Join(os.TempDir(), "inferyard-node"))
}

// MaterializeFormalMLXScript materializes the embedded dual MLX adapter scripts
// under stateDir (defaulting to ResolveMLXStateDir when blank).
func MaterializeFormalMLXScript(stateDir string) (embedded.MLXMaterialized, error) {
	resolved := strings.TrimSpace(stateDir)
	if resolved == "" {
		resolved = ResolveMLXStateDir()
	} else {
		resolved = expandUserStatePath(resolved)
	}
	return embedded.MaterializeMLX(resolved)
}

func decodeJSONValueFile(path string) (any, bool) {
	raw, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(raw) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return val, true
}

func quantMethodOf(section any) string {
	m, ok := section.(map[string]any)
	if !ok || m == nil {
		return ""
	}
	qm, ok := m["quant_method"].(string)
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(qm))
}

func isMLXQuantSection(section any) bool {
	m, ok := section.(map[string]any)
	if !ok || m == nil || quantMethodOf(m) != "" {
		return false
	}
	_, okBits := strictInt(m["bits"])
	_, okGroup := strictInt(m["group_size"])
	return okBits && okGroup
}

func classifyDirectoryQuant(data any, hasSafetensors, hasPytorchBin, hasQuantizeConfig bool) string {
	if m, ok := data.(map[string]any); ok && m != nil {
		qc, q := m["quantization_config"], m["quantization"]
		if hfQuantMethods[quantMethodOf(qc)] || hfQuantMethods[quantMethodOf(q)] {
			return "hf_quant"
		}
		if hasQuantizeConfig {
			return "hf_quant"
		}
		if hasSafetensors && (isMLXQuantSection(q) || isMLXQuantSection(qc)) {
			return "mlx"
		}
	} else if hasQuantizeConfig {
		return "hf_quant"
	}
	if hasPytorchBin && !hasSafetensors {
		return "pytorch_bin"
	}
	return ""
}

func scanDirectoryWeightFlags(modelDir string) (hasSt, hasBin, hasQcfg, ok bool) {
	entries, err := os.ReadDir(modelDir)
	if err != nil {
		return false, false, false, false
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if strings.HasSuffix(name, ".safetensors") {
			hasSt = true
		}
		if strings.HasPrefix(name, "pytorch_model") && strings.HasSuffix(name, ".bin") {
			hasBin = true
		}
		if name == "quantize_config.json" || name == "quantization_config.json" {
			hasQcfg = true
		}
	}
	return hasSt, hasBin, hasQcfg, true
}

// CheckDirectoryEngineCompat verifies that directory model weight quantization is compatible
// with the requested local engine family on hostOS, matching serve_plan.py:_check_directory_engine_compat.
func CheckDirectoryEngineCompat(family, modelDir string, hostOS string, hasVLLMMetal bool) error {
	hasSt, hasBin, hasQcfg, ok := scanDirectoryWeightFlags(modelDir)
	if !ok {
		return nil
	}
	var cfgData any
	cfgPath := evidence.JoinRaw(modelDir, "config.json")
	if isRegularFile(cfgPath) {
		if decoded, decOK := decodeJSONValueFile(cfgPath); decOK {
			cfgData = decoded
		}
	}
	quant := classifyDirectoryQuant(cfgData, hasSt, hasBin, hasQcfg)
	if (family == "mlx-lm" || family == "omlx") && (quant == "hf_quant" || quant == "pytorch_bin") {
		return provisioning.NewPrepError("directory_quant_incompatible", 2, nil)
	}
	if family == "vllm" && quant == "mlx" {
		if normalizeHostOS(hostOS) != "Darwin" || !hasVLLMMetal {
			return provisioning.NewPrepError("directory_quant_incompatible", 2, nil)
		}
	}
	return nil
}

func darwinConfirmedNoMetal(ctx context.Context, system string, override *bool) bool {
	if override != nil {
		return *override
	}
	if system != "Darwin" {
		return false
	}
	return darwinConfirmedNoMetalHost(ctx)
}

func startupStrata(cwd string, network []string, opts LocalLaunchOptions) ([]string, error) {
	if opts.PolystrataConfig == "" {
		return nil, provisioning.NewPrepError("polystrata_config_required", 2, nil)
	}
	serverPy := config.ResolvePolystrataServerScript(cwd)
	if serverPy == "" {
		serverPy = filepath.Join(cwd, "serve", "server.py")
	}
	args := []string{serverPy, "--engine", "strata", "--config", opts.PolystrataConfig}
	return append(args, network...), nil
}

func startupOMLX(inst map[string]any, model string, network []string, opts LocalLaunchOptions) []string {
	exeName := strings.ToLower(pathBaseRaw(strVal(inst["executable"])))
	var args []string
	if isPythonBinaryName(exeName) {
		args = []string{"-m", "omlx.cli", "serve"}
	} else {
		args = []string{"serve"}
	}
	args = append(args, "--model-dir", model)
	args = append(args, network...)
	if opts.OMLXBasePath != "" {
		args = append(args, "--base-path", opts.OMLXBasePath)
	}
	if !opts.Standalone {
		args = append(args, "--headless", "--max-concurrent-requests", "1", "--no-cache")
	}
	return args
}

func startupLlamaCpp(model, servedModel string, contextSize int, network []string, system string, opts LocalLaunchOptions) []string {
	ngl := "99"
	if opts.Backend == "cpu" {
		ngl = "0"
	} else if opts.Standalone && system != "Darwin" {
		ngl = "auto"
	}
	args := []string{"-m", model, "-ngl", ngl, "-c", strconv.Itoa(contextSize)}
	if opts.Standalone {
		args = append(args, "--metrics")
	} else {
		args = append(args, "-np", "1", "--metrics", "--no-context-shift")
	}
	args = append(args, "--alias", servedModel)
	return append(args, network...)
}

func startupNinfer(model, servedModel string, contextSize int, network []string, opts LocalLaunchOptions) ([]string, error) {
	if !opts.Standalone {
		return nil, provisioning.NewPrepError("local_engine_family_unsupported", 2, nil)
	}
	info := platforms.InspectNinferFile(model, "")
	hasMTP, _ := info["has_mtp"].(bool)
	args := []string{model, "--max-context", strconv.Itoa(contextSize), "--model-id", servedModel, "--kv-dtype", "int8"}
	if hasMTP {
		args = append(args, "--spec", "mtp", "--draft-tokens", "4", "--adaptive-mtp")
	}
	return append(args, network...), nil
}

func startupPythonOpenAI(
	family, model, servedModel string, contextSize int, network []string, system string, opts LocalLaunchOptions,
) ([]string, error) {
	if family == "mlx-lm" {
		if opts.Standalone {
			args := []string{"-m", "mlx_lm.server", "--model", model}
			return append(args, network...), nil
		}
		mat, err := MaterializeFormalMLXScript(opts.StateDir)
		if err != nil {
			return nil, err
		}
		args := []string{mat.FormalPath, "--model", model, "--max-model-len", strconv.Itoa(contextSize), "--served-model-name", servedModel}
		return append(args, network...), nil
	}
	useEager := opts.Backend == "cpu" || (opts.Standalone && opts.Backend == "" && darwinConfirmedNoMetal(context.Background(), system, opts.DarwinNoMetal))
	args := []string{"-m", "vllm.entrypoints.openai.api_server", "--model", model, "--max-model-len", strconv.Itoa(contextSize)}
	if !opts.Standalone {
		args = append(args, "--max-num-seqs", "1")
	}
	if useEager {
		args = append(args, "--enforce-eager")
	}
	args = append(args, "--gpu-memory-utilization", "0.40", "--served-model-name", servedModel)
	return append(args, network...), nil
}

// BuildLocalLaunchSpec constructs concrete startup arguments and argv for a local engine
// installation, matching config/local_engines/launch.py:startup for both standalone serve
// plans and non-standalone candidate configs.
func BuildLocalLaunchSpec(opts LocalLaunchOptions) (LocalLaunchSpec, error) {
	family := strVal(opts.Installation["family"])
	cwd := strVal(opts.Installation["working_directory"])
	exe := strVal(opts.Installation["executable"])
	system := normalizeHostOS(opts.System)
	network := []string{"--host", "127.0.0.1", "--port", strconv.Itoa(opts.Port)}

	var (
		args []string
		err  error
	)
	switch {
	case isStrataFamily(family):
		args, err = startupStrata(cwd, network, opts)
	case family == "omlx":
		args = startupOMLX(opts.Installation, opts.ModelPath, network, opts)
	case family == "llama-cpp":
		args = startupLlamaCpp(opts.ModelPath, opts.ServedModel, opts.ContextSize, network, system, opts)
	case family == "ninfer":
		args, err = startupNinfer(opts.ModelPath, opts.ServedModel, opts.ContextSize, network, opts)
	case family == "mlx-lm" || family == "vllm":
		args, err = startupPythonOpenAI(family, opts.ModelPath, opts.ServedModel, opts.ContextSize, network, system, opts)
	default:
		return LocalLaunchSpec{}, provisioning.NewPrepError("local_engine_family_unsupported", 2, nil)
	}
	if err != nil {
		return LocalLaunchSpec{}, err
	}
	var argv []string
	if exe != "" {
		argv = make([]string, 0, 1+len(args))
		argv = append(argv, exe)
		argv = append(argv, args...)
	}
	return LocalLaunchSpec{
		Executable:       exe,
		StartupArgs:      args,
		Argv:             argv,
		WorkingDirectory: cwd,
	}, nil
}
