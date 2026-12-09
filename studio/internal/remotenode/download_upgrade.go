package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"inferyard/studio/internal/remote"
)

const (
	pythonHelperTimeout = 5 * time.Second

	prismLinuxCUDA128URL    = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-prism-b12232-f702476-bin-linux-cuda-12.8-x64.tar.gz"
	upstreamLinuxCUDA128URL = "https://github.com/ggml-org/llama.cpp/releases/download/b12973/llama-b12973-bin-ubuntu-cuda-12.8-x64.tar.gz"
	linuxCUDA128CudartURL   = "https://files.pythonhosted.org/packages/0d/9b/a997b638fcd068ad6e4d53b8551a7d30fe8b404d6f1804abf1df69838932/nvidia_cuda_runtime_cu12-12.8.90-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl"
	linuxCUDA128CudartSHA   = "adade8dcbd0edf427b7204d480d6066d33902cab2a4707dcfc48a2d0fd44ab90"
	linuxCUDA128CublasURL   = "https://files.pythonhosted.org/packages/8f/b0/343560086301700f0009f8155413771e775e6e2af5bb8d73e2b895c08159/nvidia_cublas_cu12-12.8.5.5-py3-none-manylinux_2_27_x86_64.whl"
	linuxCUDA128CublasSHA   = "9dfc0b26e565683cb15b7e273a0757ea4237948291036710a41e42207eba3e0b"

	pyEnginePartNamesCode = "import json,sys; from inferyard.provisioning.linux_cuda_runtime import engine_part_names_from_params; print(json.dumps(sorted(engine_part_names_from_params(json.load(sys.stdin)))))"
	pyRuntimeSpecsCode    = "import json,sys; from inferyard.provisioning.linux_cuda_runtime import normalize_runtime_specs; p=json.load(sys.stdin); specs=normalize_runtime_specs(p.get('source_url') or '', runtime_profile=p.get('runtime_profile'), runtime_url=p.get('runtime_source_url'), runtime_expected_sha256=p.get('runtime_expected_sha256'), runtime_sources=p.get('runtime_sources')); print(json.dumps([{'url':s.source.url,'sha256':(s.expected_sha256 or '').lower()} for s in specs]))"
)

type resolvedRuntimeSpec struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

func runPythonJSONHelper(opts PythonExecOptions, code string, payload any, out any) bool {
	pythonExe, err := ResolvePythonExecutable(opts)
	if err != nil {
		return false
	}
	rawIn, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), pythonHelperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, pythonExe, "-P", "-c", code)
	cmd.Env = statelessPythonEnv(opts.Env)
	cmd.Stdin = bytes.NewReader(rawIn)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return false
	}
	return json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), out) == nil
}

func resolveEnginePartNames(opts PythonExecOptions, params map[string]any) map[string]struct{} {
	var pyNames []string
	if runPythonJSONHelper(opts, pyEnginePartNamesCode, params, &pyNames) {
		out := make(map[string]struct{}, len(pyNames))
		for _, name := range pyNames {
			out[name] = struct{}{}
		}
		return out
	}
	return expectedEnginePartNamesGo(params)
}

func expectedEnginePartNamesGo(params map[string]any) map[string]struct{} {
	srcURL := strings.TrimSpace(stringField(params, "source_url"))
	engineFile := urlPathBasename(srcURL)
	if engineFile == "" {
		return nil
	}
	enginePart := engineFile + ".part"
	used := map[string]struct{}{enginePart: {}}
	specs, ok := fallbackRuntimeSpecs(srcURL, params)
	if !ok {
		return nil
	}
	for idx, spec := range specs {
		name := urlPathBasename(spec.URL)
		if name == "" {
			continue
		}
		cand := name + ".part"
		if _, exists := used[cand]; exists {
			if len(specs) == 1 {
				cand = name + ".runtime.part"
			} else {
				cand = fmt.Sprintf("runtime_%02d_%s.part", idx, name)
			}
		}
		used[cand] = struct{}{}
	}
	return used
}

func urlPathBasename(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	base := path.Base(parsed.Path)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return base
}

func fallbackRuntimeSpecs(engineURL string, params map[string]any) ([]resolvedRuntimeSpec, bool) {
	specs, ok := parseExplicitRuntimeSpecs(params)
	if !ok {
		return nil, false
	}
	profile := strings.TrimSpace(stringField(params, "runtime_profile"))
	if profile != "" && len(specs) > 1 {
		return nil, false
	}
	if profile == "" && len(specs) == 0 && (engineURL == prismLinuxCUDA128URL || engineURL == upstreamLinuxCUDA128URL) {
		return []resolvedRuntimeSpec{
			{URL: linuxCUDA128CudartURL, SHA256: linuxCUDA128CudartSHA},
			{URL: linuxCUDA128CublasURL, SHA256: linuxCUDA128CublasSHA},
		}, true
	}
	return specs, true
}

func parseExplicitRuntimeSpecs(params map[string]any) ([]resolvedRuntimeSpec, bool) {
	if rawSources, exists := params["runtime_sources"]; exists && rawSources != nil {
		return parseRuntimeSourcesList(rawSources)
	}
	urls, ok := asOptionalStringList(params["runtime_source_url"])
	if !ok {
		return nil, false
	}
	shas, ok := asOptionalStringList(params["runtime_expected_sha256"])
	if !ok || (len(shas) > 0 && len(shas) != len(urls)) {
		return nil, false
	}
	out := make([]resolvedRuntimeSpec, 0, len(urls))
	for i, u := range urls {
		sha := ""
		if i < len(shas) {
			sha = strings.ToLower(strings.TrimSpace(shas[i]))
		}
		out = append(out, resolvedRuntimeSpec{URL: strings.TrimSpace(u), SHA256: sha})
	}
	return out, true
}

func parseRuntimeSourcesList(raw any) ([]resolvedRuntimeSpec, bool) {
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]resolvedRuntimeSpec, 0, len(list))
	for _, item := range list {
		switch v := item.(type) {
		case string:
			out = append(out, resolvedRuntimeSpec{URL: strings.TrimSpace(v)})
		case map[string]any:
			u := strings.TrimSpace(stringField(v, "source_url"))
			if u == "" {
				u = strings.TrimSpace(stringField(v, "url"))
			}
			sha := strings.ToLower(strings.TrimSpace(stringField(v, "expected_sha256")))
			if sha == "" {
				sha = strings.ToLower(strings.TrimSpace(stringField(v, "sha256")))
			}
			out = append(out, resolvedRuntimeSpec{URL: u, SHA256: sha})
		default:
			return nil, false
		}
	}
	return out, true
}

func asOptionalStringList(raw any) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	if s, ok := raw.(string); ok {
		return []string{s}, true
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, okStr := item.(string)
		if !okStr {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func isUsableBinary(exePath, destReal string) bool {
	if !isPlainRegularFile(exePath) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		return false
	}
	if resolved != destReal && !isPathStrictlyWithin(resolved, destReal) {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	info, err := os.Stat(resolved)
	return err == nil && info.Mode()&0o111 != 0
}

func canReusePreparedUpgradeDest(
	opts PythonExecOptions, destination, expectedFamily string, params map[string]any,
) bool {
	if !isExistingDir(destination) || isSymlinkPath(destination) || readManagedEngineFamily(destination) != expectedFamily {
		return false
	}
	destReal, err := filepath.EvalSymlinks(destination)
	if err != nil {
		return false
	}
	wantsProfile := strings.TrimSpace(stringField(params, "runtime_profile")) != ""
	if !wantsProfile {
		if doc, readErr := readExistingJSONMap(filepath.Join(destination, "engine-prepare.json")); readErr == nil && doc != nil {
			return preparedEngineMatches(opts, doc, destReal, params)
		}
	}
	if doc, readErr := readExistingJSONMap(filepath.Join(destination, "runtime-receipt.json")); readErr == nil && doc != nil {
		return runtimeReceiptMatches(doc, destination, destReal, params)
	}
	return false
}

func preparedEngineMatches(opts PythonExecOptions, doc map[string]any, destReal string, params map[string]any) bool {
	reqURL := strings.TrimSpace(stringField(params, "source_url"))
	docURL := strings.TrimSpace(stringField(doc, "source_url"))
	reqSHA := strings.ToLower(strings.TrimSpace(stringField(params, "expected_sha256")))
	docSHA := strings.ToLower(strings.TrimSpace(stringField(doc, "sha256")))
	if (reqURL != "" && docURL != reqURL) || (reqSHA != "" && docSHA != reqSHA) {
		return false
	}
	effURL := reqURL
	if effURL == "" {
		effURL = docURL
	}
	if !preparedRuntimesMatch(opts, doc, effURL, params) {
		return false
	}
	exeRaw := strings.TrimSpace(stringField(doc, "engine"))
	return exeRaw != "" && isUsableBinary(exeRaw, destReal)
}

func preparedRuntimesMatch(opts PythonExecOptions, doc map[string]any, sourceURL string, params map[string]any) bool {
	specs, ok := resolveRuntimeSpecs(opts, sourceURL, params)
	if !ok {
		return false
	}
	if len(specs) == 0 {
		return true
	}
	recorded, ok := doc["runtime_archives"].([]any)
	if !ok || len(recorded) < len(specs) {
		return false
	}
	for _, spec := range specs {
		if !runtimeSpecRecorded(recorded, spec) {
			return false
		}
	}
	return true
}

func runtimeSpecRecorded(recorded []any, spec resolvedRuntimeSpec) bool {
	for _, raw := range recorded {
		rec, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(stringField(rec, "source_url")) != spec.URL {
			continue
		}
		if spec.SHA256 == "" || strings.ToLower(strings.TrimSpace(stringField(rec, "sha256"))) == spec.SHA256 {
			return true
		}
	}
	return false
}

func resolveRuntimeSpecs(opts PythonExecOptions, sourceURL string, params map[string]any) ([]resolvedRuntimeSpec, bool) {
	req := map[string]any{
		"source_url":              sourceURL,
		"runtime_profile":         params["runtime_profile"],
		"runtime_source_url":      params["runtime_source_url"],
		"runtime_expected_sha256": params["runtime_expected_sha256"],
		"runtime_sources":         params["runtime_sources"],
	}
	var pySpecs []resolvedRuntimeSpec
	if runPythonJSONHelper(opts, pyRuntimeSpecsCode, req, &pySpecs) {
		return pySpecs, true
	}
	return fallbackRuntimeSpecs(sourceURL, params)
}

func runtimeReceiptMatches(doc map[string]any, destination, destReal string, params map[string]any) bool {
	reqProfile := strings.TrimSpace(stringField(params, "runtime_profile"))
	if reqProfile != "" && strings.TrimSpace(stringField(doc, "profile")) != reqProfile {
		return false
	}
	byRole := indexReceiptArchives(doc["archives"])
	checks := [][3]string{
		{"engine", "source_url", "expected_sha256"},
		{"runtime", "runtime_source_url", "runtime_expected_sha256"},
	}
	for _, c := range checks {
		if !receiptRoleMatches(byRole[c[0]], params, c[1], c[2]) {
			return false
		}
	}
	relBin := strings.TrimSpace(stringField(doc, "engine_binary"))
	if relBin == "" {
		return false
	}
	exePath := filepath.Join(destination, filepath.FromSlash(strings.ReplaceAll(relBin, "\\", "/")))
	return isUsableBinary(exePath, destReal)
}

func indexReceiptArchives(raw any) map[string]map[string]any {
	byRole := map[string]map[string]any{}
	list, ok := raw.([]any)
	if !ok {
		return byRole
	}
	for _, item := range list {
		if m, okMap := item.(map[string]any); okMap {
			byRole[stringField(m, "role")] = m
		}
	}
	return byRole
}

func receiptRoleMatches(entry, params map[string]any, urlKey, shaKey string) bool {
	reqURL := strings.TrimSpace(stringField(params, urlKey))
	reqSHA := strings.ToLower(strings.TrimSpace(stringField(params, shaKey)))
	if reqURL == "" && reqSHA == "" {
		return true
	}
	if entry == nil {
		return false
	}
	entryURL := strings.TrimSpace(stringField(entry, "source_url"))
	if entryURL == "" {
		entryURL = strings.TrimSpace(stringField(entry, "url"))
	}
	if reqURL != "" && entryURL != reqURL {
		return false
	}
	if reqSHA != "" && strings.ToLower(strings.TrimSpace(stringField(entry, "sha256"))) != reqSHA {
		return false
	}
	return true
}

func (m *DownloadManager) planManagedVenvUpgrade(replaceRaw, targetWS, defaultDest, expectedFamily string) (downloadPlan, *remote.RPCError) {
	dest := defaultDest
	if replaceRaw != "" {
		resolved, rpcErr := resolveManagedEngineUnit(replaceRaw, targetWS)
		if rpcErr != nil {
			return downloadPlan{}, rpcErr
		}
		dest = resolved
	}
	if dest == "" || !isExistingDir(dest) {
		return downloadPlan{}, &remote.RPCError{Code: "not_found", Message: "managed engine venv not found"}
	}
	if rpcErr := validateManagedVenvTarget(dest, expectedFamily); rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	if rpcErr := m.requireEngineIdle(dest); rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	return downloadPlan{destination: dest, preserveDestination: true, managed: true}, nil
}

func (m *DownloadManager) planBinaryEngineDownload(
	replaceRaw, targetWS, defaultDest, expectedFamily string, keepPartial bool, params map[string]any,
) (downloadPlan, *remote.RPCError) {
	if replaceRaw == "" {
		return downloadPlan{destination: defaultDest, keepPartial: keepPartial}, nil
	}
	replaceUnit, rpcErr := resolveManagedEngineUnit(replaceRaw, targetWS)
	if rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	if replaceUnit == "" {
		return downloadPlan{}, &remote.RPCError{Code: "invalid_params", Message: "replace_path must point to a managed engine directory"}
	}
	if replaceUnit == resolvePathLikePython(defaultDest) {
		return downloadPlan{}, &remote.RPCError{Code: "conflict", Message: "upgrade destination matches replace_path"}
	}
	if readManagedEngineFamily(replaceUnit) != expectedFamily {
		return downloadPlan{}, &remote.RPCError{Code: "invalid_params", Message: "replace_path family mismatch"}
	}
	if rpcErr := m.requireEngineIdle(replaceUnit); rpcErr != nil {
		return downloadPlan{}, rpcErr
	}
	cleanupOnly := false
	if _, statErr := os.Stat(defaultDest); statErr == nil && canReusePreparedUpgradeDest(m.pythonOpts(), defaultDest, expectedFamily, params) {
		cleanupOnly = true
	}
	return downloadPlan{
		destination:         defaultDest,
		keepPartial:         keepPartial,
		preserveDestination: cleanupOnly,
		cleanupOnly:         cleanupOnly,
		replaceUnit:         replaceUnit,
	}, nil
}

func (m *DownloadManager) requireEngineIdle(targetDir string) *remote.RPCError {
	if (m.hasActiveJobs != nil && m.hasActiveJobs()) || hasActiveJobsOnDisk(m.stateDir) {
		return &remote.RPCError{Code: "run_active", Message: "benchmark run is active on this node"}
	}
	if isEngineDirInUse(targetDir, m.receipts) {
		return &remote.RPCError{Code: "service_active", Message: "engine is in use by an active service"}
	}
	return nil
}
