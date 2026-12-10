package provisioning

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/evidence"
)

const (
	// PrismLinuxCUDA128URL is the pinned Prism llama.cpp Linux CUDA 12.8 archive URL.
	PrismLinuxCUDA128URL         = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-prism-b12232-f702476-bin-linux-cuda-12.8-x64.tar.gz"
	PrismLinuxCUDA128Bytes int64 = 227998718

	// UpstreamB12973LinuxCUDA128URL is the pinned upstream b12973 Linux CUDA 12.8 archive URL.
	UpstreamB12973LinuxCUDA128URL         = "https://github.com/ggml-org/llama.cpp/releases/download/b12973/llama-b12973-bin-ubuntu-cuda-12.8-x64.tar.gz"
	UpstreamB12973LinuxCUDA128Bytes int64 = 229761544

	// LinuxCUDA128CudartURL is the pinned nvidia_cuda_runtime_cu12 12.8.90 wheel URL.
	LinuxCUDA128CudartURL          = "https://files.pythonhosted.org/packages/0d/9b/a997b638fcd068ad6e4d53b8551a7d30fe8b404d6f1804abf1df69838932/nvidia_cuda_runtime_cu12-12.8.90-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl"
	LinuxCUDA128CudartSHA256       = "adade8dcbd0edf427b7204d480d6066d33902cab2a4707dcfc48a2d0fd44ab90"
	LinuxCUDA128CudartBytes  int64 = 954765

	// LinuxCUDA128CublasURL is the pinned nvidia_cublas_cu12 12.8.5.5 wheel URL.
	LinuxCUDA128CublasURL          = "https://files.pythonhosted.org/packages/8f/b0/343560086301700f0009f8155413771e775e6e2af5bb8d73e2b895c08159/nvidia_cublas_cu12-12.8.5.5-py3-none-manylinux_2_27_x86_64.whl"
	LinuxCUDA128CublasSHA256       = "9dfc0b26e565683cb15b7e273a0757ea4237948291036710a41e42207eba3e0b"
	LinuxCUDA128CublasBytes  int64 = 594346061
)

var (
	knownArchiveBytesByURL = map[string]int64{
		PrismLinuxCUDA128URL:          PrismLinuxCUDA128Bytes,
		UpstreamB12973LinuxCUDA128URL: UpstreamB12973LinuxCUDA128Bytes,
		LinuxCUDA128CudartURL:         LinuxCUDA128CudartBytes,
		LinuxCUDA128CublasURL:         LinuxCUDA128CublasBytes,
	}
	linuxCUDA128EngineURLs = map[string]bool{
		PrismLinuxCUDA128URL:          true,
		UpstreamB12973LinuxCUDA128URL: true,
	}
)

// RuntimeSourceSpec describes one companion runtime archive URL and optional lowercase SHA-256.
type RuntimeSourceSpec struct {
	URL            string `json:"url"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type runtimeArchiveSpec struct {
	source         EngineSource
	expectedSHA256 string
	knownBytes     *int64
}

func knownArchiveBytes(rawURL string) *int64 {
	if v, ok := knownArchiveBytesByURL[rawURL]; ok {
		return &v
	}
	return nil
}

func defaultLinuxCUDARuntimeSpecs(engineURL string) []runtimeArchiveSpec {
	if !linuxCUDA128EngineURLs[engineURL] {
		return nil
	}
	cudartSrc, _ := ParseEngineSource(LinuxCUDA128CudartURL)
	cublasSrc, _ := ParseEngineSource(LinuxCUDA128CublasURL)
	cudartBytes, cublasBytes := LinuxCUDA128CudartBytes, LinuxCUDA128CublasBytes
	return []runtimeArchiveSpec{
		{source: cudartSrc, expectedSHA256: LinuxCUDA128CudartSHA256, knownBytes: &cudartBytes},
		{source: cublasSrc, expectedSHA256: LinuxCUDA128CublasSHA256, knownBytes: &cublasBytes},
	}
}

func parsePositiveInt64(raw any) *int64 {
	switch v := raw.(type) {
	case int:
		if v > 0 {
			n := int64(v)
			return &n
		}
	case int64:
		if v > 0 {
			n := v
			return &n
		}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && math.Trunc(v) == v {
			n := int64(v)
			return &n
		}
	case json.Number:
		if s := string(v); !strings.ContainsAny(s, ".eE") {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
				return &n
			}
		}
	}
	return nil
}

func makeRuntimeSpec(rawURL, rawSHA string, rawBytes any) (runtimeArchiveSpec, error) {
	parsed, err := ParseEngineSource(rawURL)
	if err != nil {
		return runtimeArchiveSpec{}, err
	}
	sha, err := ValidateSHA256(rawSHA)
	if err != nil {
		return runtimeArchiveSpec{}, err
	}
	known := parsePositiveInt64(rawBytes)
	if known == nil {
		known = knownArchiveBytes(parsed.URL)
	}
	return runtimeArchiveSpec{source: parsed, expectedSHA256: sha, knownBytes: known}, nil
}

func optionalStringList(raw any) ([]string, error) {
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case string:
		return []string{v}, nil
	case []string:
		return append([]string(nil), v...), nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, NewPrepError("invalid_input", 2, nil)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, NewPrepError("invalid_input", 2, nil)
	}
}

func parseRuntimeSourceElem(item any) (runtimeArchiveSpec, error) {
	switch elem := item.(type) {
	case string:
		return makeRuntimeSpec(elem, "", nil)
	case RuntimeSourceSpec:
		return makeRuntimeSpec(elem.URL, elem.ExpectedSHA256, nil)
	case map[string]any:
		rawURL := firstNonEmpty(strField(elem, "source_url"), strField(elem, "url"))
		rawSHA, err := pickOptionalSHAField(elem, "expected_sha256", "sha256")
		if err != nil {
			return runtimeArchiveSpec{}, err
		}
		return makeRuntimeSpec(rawURL, rawSHA, elem["bytes"])
	default:
		return runtimeArchiveSpec{}, NewPrepError("invalid_input", 2, nil)
	}
}

func parseRuntimeSourcesAny(raw any) ([]runtimeArchiveSpec, error) {
	var items []any
	switch v := raw.(type) {
	case []RuntimeSourceSpec:
		items = make([]any, len(v))
		for i, x := range v {
			items[i] = x
		}
	case []string:
		items = make([]any, len(v))
		for i, x := range v {
			items[i] = x
		}
	case []map[string]any:
		items = make([]any, len(v))
		for i, x := range v {
			items[i] = x
		}
	case []any:
		items = v
	default:
		return nil, NewPrepError("invalid_input", 2, nil)
	}
	out := make([]runtimeArchiveSpec, 0, len(items))
	for _, item := range items {
		spec, err := parseRuntimeSourceElem(item)
		if err != nil {
			return nil, err
		}
		out = append(out, spec)
	}
	return out, nil
}

func strField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func pickOptionalSHAField(m map[string]any, keys ...string) (string, error) {
	for _, k := range keys {
		v, exists := m[k]
		if !exists || v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return "", NewPrepError("invalid_input", 2, nil)
		}
		if s != "" {
			return s, nil
		}
	}
	return "", nil
}

func hasProfileParam(params map[string]any) bool {
	raw, exists := params["runtime_profile"]
	if !exists || raw == nil {
		return false
	}
	if s, ok := raw.(string); ok {
		return s != ""
	}
	return true
}

func normalizeRuntimeSpecsInternal(
	engineURL string, hasProfile bool, runtimeURLs, runtimeSHAs, runtimeSources any,
) ([]runtimeArchiveSpec, error) {
	var specs []runtimeArchiveSpec
	var err error
	if runtimeSources != nil {
		if specs, err = parseRuntimeSourcesAny(runtimeSources); err != nil {
			return nil, err
		}
	} else {
		urls, uErr := optionalStringList(runtimeURLs)
		if uErr != nil {
			return nil, uErr
		}
		shas, sErr := optionalStringList(runtimeSHAs)
		if sErr != nil {
			return nil, sErr
		}
		if len(shas) > 0 && len(shas) != len(urls) {
			return nil, NewPrepError("invalid_input", 2, nil)
		}
		specs = make([]runtimeArchiveSpec, 0, len(urls))
		for i, u := range urls {
			sha := ""
			if i < len(shas) {
				sha = shas[i]
			}
			spec, mErr := makeRuntimeSpec(u, sha, nil)
			if mErr != nil {
				return nil, mErr
			}
			specs = append(specs, spec)
		}
	}
	if hasProfile && len(specs) > 1 {
		return nil, NewPrepError("invalid_input", 2, nil)
	}
	if !hasProfile && len(specs) == 0 {
		return defaultLinuxCUDARuntimeSpecs(engineURL), nil
	}
	return specs, nil
}

// NormalizeRuntimeSpecs normalizes runtime archive parameters matching Python normalize_runtime_specs.
func NormalizeRuntimeSpecs(params map[string]any) ([]RuntimeSourceSpec, error) {
	specs, err := normalizeRuntimeSpecsInternal(
		strField(params, "source_url"), hasProfileParam(params),
		params["runtime_source_url"], params["runtime_expected_sha256"], params["runtime_sources"],
	)
	if err != nil {
		return nil, err
	}
	out := make([]RuntimeSourceSpec, len(specs))
	for i, s := range specs {
		out[i] = RuntimeSourceSpec{URL: s.source.URL, ExpectedSHA256: s.expectedSHA256}
	}
	return out, nil
}

func runtimePartNames(enginePartName string, specs []runtimeArchiveSpec) []string {
	used := map[string]bool{enginePartName: true}
	names := make([]string, 0, len(specs))
	for idx, spec := range specs {
		cand := spec.source.Filename + ".part"
		if used[cand] {
			if len(specs) == 1 {
				cand = spec.source.Filename + ".runtime.part"
			} else {
				cand = fmt.Sprintf("runtime_%02d_%s.part", idx, spec.source.Filename)
			}
		}
		used[cand] = true
		names = append(names, cand)
	}
	return names
}

// ExpectedEnginePartNames returns sorted allowed .part filenames matching Python engine_part_names_from_params.
func ExpectedEnginePartNames(params map[string]any) ([]string, error) {
	source, err := ParseEngineSource(strField(params, "source_url"))
	if err != nil {
		return nil, err
	}
	specs, err := normalizeRuntimeSpecsInternal(
		source.URL, hasProfileParam(params),
		params["runtime_source_url"], params["runtime_expected_sha256"], params["runtime_sources"],
	)
	if err != nil {
		return nil, err
	}
	enginePart := source.Filename + ".part"
	parts := append([]string{enginePart}, runtimePartNames(enginePart, specs)...)
	sort.Strings(parts)
	return parts, nil
}

func engineArchiveKind(filename string) (string, error) {
	lower := strings.ToLower(filename)
	if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
		return "tar_gz", nil
	}
	if strings.HasSuffix(lower, ".zip") {
		return "zip", nil
	}
	if isEngineBinaryExact(filename) {
		return "binary", nil
	}
	return "", NewPrepError("engine_binary_missing", 2, nil)
}

func resolvePrepareOutputPath(outDir string, resume bool) (string, error) {
	if outDir == "" {
		return "", NewPrepError("invalid_input", 2, nil)
	}
	if resume {
		abs, err := evidence.AbsolutePreserveLinks(outDir)
		if err != nil {
			return "", NewPrepError("io_error", 4, FailureDetails("prepare", ClassifyOSError(err)))
		}
		_, parent, name, err := splitParentPreserveLinks(abs)
		if err != nil {
			return "", NewPrepError("io_error", 4, FailureDetails("prepare", ClassifyOSError(err)))
		}
		resolved, err := resolveOutputUnderParent(parent, name)
		if err != nil {
			return "", NewPrepError("io_error", 4, FailureDetails("prepare", ClassifyOSError(err)))
		}
		return resolved, nil
	}
	resolved, err := validateNewPath(outDir, nil)
	if err != nil {
		if _, ok := err.(*PreparationError); ok {
			return "", err
		}
		return "", NewPrepError("io_error", 4, FailureDetails("prepare", ClassifyOSError(err)))
	}
	return resolved, nil
}

func resolveCombinedTotal(engineKnown *int64, specs []runtimeArchiveSpec) *int64 {
	if len(specs) == 0 || engineKnown == nil || *engineKnown <= 0 {
		return nil
	}
	total := *engineKnown
	for _, spec := range specs {
		if spec.knownBytes == nil || *spec.knownBytes <= 0 {
			return nil
		}
		total += *spec.knownBytes
	}
	return &total
}
