package remotenode

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"inferyard/internal/provisioning"
	"inferyard/studio/internal/remote"
)

func resolveEnginePartNames(params map[string]any) map[string]struct{} {
	names, err := provisioning.ExpectedEnginePartNames(params)
	if err != nil {
		return nil
	}
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		out[name] = struct{}{}
	}
	return out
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

func canReusePreparedUpgradeDest(destination, expectedFamily string, params map[string]any) bool {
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
			return preparedEngineMatches(doc, destReal, params)
		}
	}
	if doc, readErr := readExistingJSONMap(filepath.Join(destination, "runtime-receipt.json")); readErr == nil && doc != nil {
		return runtimeReceiptMatches(doc, destination, destReal, params)
	}
	return false
}

func preparedEngineMatches(doc map[string]any, destReal string, params map[string]any) bool {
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
	if !preparedRuntimesMatch(doc, effURL, params) {
		return false
	}
	exeRaw := strings.TrimSpace(stringField(doc, "engine"))
	return exeRaw != "" && isUsableBinary(exeRaw, destReal)
}

func preparedRuntimesMatch(doc map[string]any, sourceURL string, params map[string]any) bool {
	specs, ok := resolveRuntimeSpecs(sourceURL, params)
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

func runtimeSpecRecorded(recorded []any, spec provisioning.RuntimeSourceSpec) bool {
	for _, raw := range recorded {
		rec, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(stringField(rec, "source_url")) != spec.URL {
			continue
		}
		if spec.ExpectedSHA256 == "" || strings.ToLower(strings.TrimSpace(stringField(rec, "sha256"))) == spec.ExpectedSHA256 {
			return true
		}
	}
	return false
}

func resolveRuntimeSpecs(sourceURL string, params map[string]any) ([]provisioning.RuntimeSourceSpec, bool) {
	req := map[string]any{
		"source_url":              sourceURL,
		"runtime_profile":         params["runtime_profile"],
		"runtime_source_url":      params["runtime_source_url"],
		"runtime_expected_sha256": params["runtime_expected_sha256"],
		"runtime_sources":         params["runtime_sources"],
	}
	specs, err := provisioning.NormalizeRuntimeSpecs(req)
	if err != nil {
		return nil, false
	}
	return specs, true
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

func parseEngineUpgradeParams(params map[string]any) (bool, string, string, *remote.RPCError) {
	upgrade := false
	if rawUpg, exists := params["upgrade"]; exists {
		b, ok := rawUpg.(bool)
		if !ok {
			return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "upgrade must be a boolean"}
		}
		upgrade = b
	}
	replaceRaw := ""
	if rawRep, exists := params["replace_path"]; exists && rawRep != nil {
		s, ok := rawRep.(string)
		if !ok || strings.TrimSpace(s) == "" || strings.ContainsRune(s, 0) {
			return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "replace_path must be a non-empty string"}
		}
		if !upgrade {
			return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "replace_path requires upgrade=true"}
		}
		replaceRaw = s
	}
	famStr, _ := params["family"].(string)
	expectedFamily := strings.TrimSpace(famStr)
	if upgrade && expectedFamily == "" {
		return false, "", "", &remote.RPCError{Code: "invalid_params", Message: "family is required for engine upgrade"}
	}
	return upgrade, replaceRaw, expectedFamily, nil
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
	if _, statErr := os.Stat(defaultDest); statErr == nil && canReusePreparedUpgradeDest(defaultDest, expectedFamily, params) {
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
