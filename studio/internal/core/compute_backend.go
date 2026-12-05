package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NormalizeComputeBackend canonicalizes raw backend/variant strings into one of:
// "cuda", "metal", "hip", "vulkan", "sycl", "gpu", "cpu", or "".
func NormalizeComputeBackend(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	switch s {
	case "cuda", "metal", "hip", "vulkan", "sycl", "gpu", "cpu":
		return s
	case "rocm":
		return "hip"
	}
	// Prefer specific GPU accelerator tokens over CPU when a build supports both
	// (e.g. "Metal / CPU" or "CPU / CUDA").
	switch {
	case strings.Contains(s, "cuda"):
		return "cuda"
	case strings.Contains(s, "rocm") || hasWordToken(s, "hip"):
		return "hip"
	case strings.Contains(s, "vulkan"):
		return "vulkan"
	case strings.Contains(s, "sycl"):
		return "sycl"
	case strings.Contains(s, "metal"):
		return "metal"
	case hasWordToken(s, "gpu"):
		return "gpu"
	case hasWordToken(s, "cpu"):
		return "cpu"
	default:
		return ""
	}
}

// ComputeBackendClass returns "gpu", "cpu", or "" for a backend value.
func ComputeBackendClass(backend string) string {
	switch NormalizeComputeBackend(backend) {
	case "cpu":
		return "cpu"
	case "cuda", "metal", "hip", "vulkan", "sycl", "gpu":
		return "gpu"
	default:
		return ""
	}
}

// ComputeBackendList extracts all distinct normalized backends from a single or
// multi-backend variant string (e.g. "NVIDIA CUDA / AMD HIP" -> ["cuda", "hip"]).
func ComputeBackendList(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '/' || r == ',' || r == '|' || r == '+'
	})
	seen := map[string]bool{}
	var out []string
	for _, part := range parts {
		b := NormalizeComputeBackend(part)
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		out = append(out, b)
	}
	if len(out) == 0 {
		if b := NormalizeComputeBackend(s); b != "" {
			return []string{b}
		}
	}
	return out
}

// ComputeBackendLabel formats a canonical compute badge label:
// "CPU", "GPU · CUDA", "GPU · Metal", "GPU · HIP", "GPU · Vulkan", "GPU · SYCL", "GPU", or "".
func ComputeBackendLabel(backend string) string {
	switch NormalizeComputeBackend(backend) {
	case "cpu":
		return "CPU"
	case "cuda":
		return "GPU · CUDA"
	case "metal":
		return "GPU · Metal"
	case "hip":
		return "GPU · HIP"
	case "vulkan":
		return "GPU · Vulkan"
	case "sycl":
		return "GPU · SYCL"
	case "gpu":
		return "GPU"
	default:
		return ""
	}
}

// BackendFromEligibility extracts the primary compute backend from an engine eligibility check.
func BackendFromEligibility(el EngineEligibility) string {
	if b := NormalizeComputeBackend(el.Mode); b != "" {
		return b
	}
	for _, key := range []string{"cuda", "metal", "hip", "rocm", "vulkan", "sycl", "cpu"} {
		if el.Modes[key] {
			return NormalizeComputeBackend(key)
		}
	}
	return ""
}

// DetectEngineBackend infers an engine's compute backend from metadata, path, local libraries, and family/platform.
func DetectEngineBackend(family, enginePath, name, distribution, variant, platform string, checkLocalFS bool) string {
	for _, candidate := range []string{variant, distribution, name, enginePath} {
		if b := NormalizeComputeBackend(candidate); b != "" {
			return b
		}
	}
	if checkLocalFS && enginePath != "" {
		if b := detectBackendFromLocalDir(enginePath); b != "" {
			return b
		}
	}
	if platform == "" && checkLocalFS {
		platform = runtime.GOOS + "/" + runtime.GOARCH
	}
	fam := strings.ToLower(strings.TrimSpace(family))
	switch fam {
	case "mlx-lm":
		return "metal"
	case "vllm":
		if platform == "darwin/arm64" {
			return "metal"
		}
	case "ninfer":
		return "cuda"
	case "llama-cpp":
		if platform == "darwin/arm64" {
			return "metal"
		}
		if checkLocalFS && enginePath != "" && platform != "" {
			return "cpu"
		}
	case "polystrata", "strata":
		if platform == "darwin/arm64" {
			return "metal"
		}
	}
	return ""
}

// DetectServiceBackend determines the effective compute backend for a running or recent service.
// When llama.cpp is explicitly configured with gpu_layers == 0, it runs on CPU even on a GPU-capable build.
func DetectServiceBackend(state EngineState, asset *EngineAsset, el *EngineEligibility) string {
	if state.GPULayers != nil && *state.GPULayers == 0 && (state.Family == "llama-cpp" || state.Family == "") {
		return "cpu"
	}
	if el != nil {
		if b := BackendFromEligibility(*el); b != "" {
			return b
		}
	}
	if asset != nil {
		if b := NormalizeComputeBackend(asset.Backend); b != "" {
			return b
		}
	}
	return DetectEngineBackend(state.Family, state.Executable, state.EngineName, "", "", "", false)
}

// BackendFromConfigTOML reads [engine].backend from a config.toml / candidate.toml file if present.
func BackendFromConfigTOML(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}
		if section != "engine" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "backend" {
			continue
		}
		v = strings.TrimSpace(v)
		if idx := strings.IndexByte(v, '#'); idx >= 0 {
			v = strings.TrimSpace(v[:idx])
		}
		v = strings.Trim(v, `"'`)
		return NormalizeComputeBackend(v)
	}
	return ""
}

func detectBackendFromLocalDir(enginePath string) string {
	dir := filepath.Dir(enginePath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var hasCPU bool
	for _, entry := range entries {
		lower := strings.ToLower(entry.Name())
		switch {
		case strings.Contains(lower, "ggml-cuda") || strings.HasPrefix(lower, "cudart"):
			return "cuda"
		case strings.Contains(lower, "ggml-metal"):
			return "metal"
		case strings.Contains(lower, "ggml-hip") || strings.Contains(lower, "amdhip"):
			return "hip"
		case strings.Contains(lower, "ggml-vulkan"):
			return "vulkan"
		case strings.Contains(lower, "ggml-sycl"):
			return "sycl"
		case strings.Contains(lower, "ggml-cpu"):
			hasCPU = true
		}
	}
	if hasCPU {
		return "cpu"
	}
	return ""
}

func hasWordToken(s, token string) bool {
	start := 0
	for {
		idx := strings.Index(s[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		leftOK := pos == 0 || !isASCIIAlphaNum(s[pos-1])
		end := pos + len(token)
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
