package platforms

import (
	"path/filepath"
	"regexp"
	"strings"

	"inferyard/internal/evidence"
)

const EngineScanDepth = 4

// EngineBinaryNames matches engine_scan_meta.py:ENGINE_BINARY_NAMES.
var EngineBinaryNames = map[string]bool{
	"llama-server":            true,
	"llama-server.exe":        true,
	"ninfer-kvmem-server":     true,
	"ninfer-kvmem-server.exe": true,
	"ninfer-serve":            true,
	"ninfer-serve.exe":        true,
}

type variantPattern struct {
	name string
	re   *regexp.Regexp
}

var (
	releaseTagRE = regexp.MustCompile(`(?i)/releases/download/([^/?#]+)/`)
	prismVerRE   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(prism-b\d{3,6}(?:-[0-9a-f]{6,40})?)(?:$|[^a-z0-9])`)
	buildVerRE   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(b\d{3,6})(?:$|[^a-z0-9])`)
	semverRE     = regexp.MustCompile(`(?:^|[^a-z0-9])v?(\d+\.\d+\.\d+(?:[.-][0-9A-Za-z]+)*)(?:$|[^a-z0-9])`)

	variantPatterns = []variantPattern{
		{"cuda", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(cuda|cu1\d{2}|cudart)(?:$|[^a-z0-9])`)},
		{"metal", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(metal|macos-arm64|darwin-arm64)(?:$|[^a-z0-9])`)},
		{"vulkan", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(vulkan)(?:$|[^a-z0-9])`)},
		{"rocm", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(rocm|hip)(?:$|[^a-z0-9])`)},
		{"sycl", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(sycl)(?:$|[^a-z0-9])`)},
		{"cpu", regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(cpu)(?:$|[^a-z0-9])`)},
	}
)

func extractVersion(text string) string {
	if text == "" {
		return ""
	}
	if m := releaseTagRE.FindStringSubmatch(text); len(m) > 1 {
		tag := strings.TrimSpace(m[1])
		if prismVerRE.MatchString(tag) || buildVerRE.MatchString(tag) || semverRE.MatchString(tag) {
			return tag
		}
	}
	if m := prismVerRE.FindStringSubmatch(text); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	if m := buildVerRE.FindStringSubmatch(text); len(m) > 1 {
		return strings.ToLower(m[1])
	}
	if m := semverRE.FindStringSubmatch(text); len(m) > 1 {
		return m[1]
	}
	return ""
}

// ExtractVariantFromText extracts a normalized backend/build variant token from text.
func ExtractVariantFromText(text string) string {
	if text == "" {
		return ""
	}
	for _, vp := range variantPatterns {
		if vp.re.MatchString(text) {
			return vp.name
		}
	}
	return ""
}

// ComposeDistribution combines version and variant into a single distribution label.
func ComposeDistribution(version, variant string) string {
	if version != "" && variant != "" {
		return version + "-" + variant
	}
	if variant != "" {
		return variant
	}
	return version
}

func firstTruthyStr(values ...any) string {
	for _, v := range values {
		if s := truthyStringField(v); s != "" {
			return s
		}
	}
	return ""
}

func archiveURLs(doc map[string]any) []string {
	if doc == nil {
		return nil
	}
	raw, ok := doc["archives"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		m := asMap(item)
		if m == nil {
			continue
		}
		url := firstTruthyStr(m["source_url"], m["url"])
		if trimmed := strings.TrimSpace(url); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func findBinaryReceipt(entryPath, targetPath, rootReal string) any {
	candidates := []string{filepath.Dir(entryPath), filepath.Dir(filepath.Dir(entryPath))}
	if targetPath != entryPath {
		candidates = append(candidates, filepath.Dir(targetPath), filepath.Dir(filepath.Dir(targetPath)))
	}
	uniqueParents := dedupeStrings(candidates)
	allowed := []string{rootReal}
	for _, filename := range []string{"runtime-receipt.json", "engine-prepare.json"} {
		for _, parent := range uniqueParents {
			if resolved, ok := resolveControlledFile(evidence.JoinRaw(parent, filename), allowed); ok {
				return safeResolveText(resolved)
			}
		}
	}
	return nil
}

func buildEngineMeta(installMode string, managed, deletable bool, family, version, variant, pythonVer string) map[string]any {
	meta := map[string]any{
		"install_mode": installMode,
		"managed":      managed,
		"deletable":    deletable,
	}
	for _, kv := range [][2]string{
		{"family", family},
		{"version", version},
		{"distribution", ComposeDistribution(version, variant)},
		{"python", pythonVer},
	} {
		if kv[1] != "" {
			meta[kv[0]] = kv[1]
		}
	}
	return meta
}

func extractBinaryEngineMeta(binaryPath, entryPath, receiptPath string, deletableRoots []string) map[string]any {
	receiptDoc := readJSONDictFile(receiptPath, true)
	var prepareDoc, managedDoc map[string]any
	for _, parent := range []string{filepath.Dir(entryPath), filepath.Dir(filepath.Dir(entryPath))} {
		cand := evidence.JoinRaw(parent, "engine-prepare.json")
		if len(prepareDoc) == 0 && isFileNoSymlink(cand) {
			prepareDoc = readJSONDictFile(cand, true)
		}
		if len(managedDoc) == 0 {
			managedDoc = readManagedEngineReceipt(parent)
		}
	}

	binLower := strings.ToLower(pathBaseName(binaryPath))
	inferred := ""
	switch {
	case strings.HasPrefix(binLower, "llama-server"):
		inferred = "llama-cpp"
	case strings.HasPrefix(binLower, "ninfer-"):
		inferred = "ninfer"
	}
	family := strings.TrimSpace(firstTruthyStr(
		receiptDoc["family"], managedDoc["family"], prepareDoc["family"], inferred,
	))
	explicitRelease := strings.TrimSpace(firstTruthyStr(
		receiptDoc["engine_release"], prepareDoc["engine_release"], managedDoc["version"],
	))
	common := make([]string, 0, 8)
	common = append(common, archiveURLs(receiptDoc)...)
	common = append(common,
		firstTruthyStr(receiptDoc["source_url"], receiptDoc["engine_source_url"]),
		firstTruthyStr(prepareDoc["source_url"], prepareDoc["engine_source_url"]),
		firstTruthyStr(managedDoc["source_url"]),
		pathBaseName(filepath.Dir(entryPath)),
		pathBaseName(filepath.Dir(filepath.Dir(entryPath))),
	)

	version := explicitRelease
	if version == "" {
		versionSources := append([]string{
			firstTruthyStr(receiptDoc["version"]),
			firstTruthyStr(prepareDoc["version"]),
			firstTruthyStr(managedDoc["version"]),
		}, common...)
		for _, src := range versionSources {
			if v := extractVersion(src); v != "" {
				version = v
				break
			}
		}
	}

	variant := ""
	variantSources := make([]string, 0, 6+len(common))
	for _, key := range []string{"mode", "profile", "runtime_profile"} {
		for _, doc := range []map[string]any{receiptDoc, prepareDoc} {
			variantSources = append(variantSources, firstTruthyStr(doc[key]))
		}
	}
	variantSources = append(variantSources, common...)
	for _, src := range variantSources {
		if v := ExtractVariantFromText(src); v != "" {
			variant = v
			break
		}
	}

	managed := receiptPath != "" || len(prepareDoc) > 0 || len(managedDoc) > 0
	deletable := managed && isPathWithinRoots(binaryPath, deletableRoots)
	return buildEngineMeta("binary", managed, deletable, family, version, variant, "")
}

func resolveInstallationVersion(
	instDir string,
	installationDoc, managedDoc map[string]any,
	venvDir, family string,
	hasVenv bool,
) string {
	if hasVenv {
		if ver := readVenvPackageVersion(venvDir, family); ver != "" {
			return ver
		}
	}
	rawVer := installationDoc["version"]
	if rawVer == nil || rawVer == "" {
		rawVer = managedDoc["version"]
	}
	if s, ok := rawVer.(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	if v := extractVersion(firstTruthyStr(managedDoc["source_url"])); v != "" {
		return v
	}
	return extractVersion(pathBaseName(instDir))
}

func extractInstallationEngineMeta(instPath string, installationDoc map[string]any, deletableRoots []string) map[string]any {
	instDir := filepath.Dir(instPath)
	managedDoc := readManagedEngineReceipt(instDir)
	family := strings.TrimSpace(firstTruthyStr(installationDoc["family"], managedDoc["family"]))
	venvDir := evidence.JoinRaw(instDir, "venv")
	hasVenv := isDirNoSymlink(venvDir)
	installMode := "binary"
	if hasVenv {
		installMode = "managed_venv"
	} else if m := strings.TrimSpace(firstTruthyStr(managedDoc["install_mode"])); m != "" {
		installMode = m
	}
	version := resolveInstallationVersion(instDir, installationDoc, managedDoc, venvDir, family, hasVenv)
	pythonVer := ""
	if hasVenv {
		pythonVer = readVenvPythonMinor(venvDir)
	}
	meta := buildEngineMeta(
		installMode,
		true,
		isPathWithinRoots(instPath, deletableRoots),
		family,
		version,
		ExtractVariantFromText(pathBaseName(instDir)),
		pythonVer,
	)
	if backend := vllmInstallationBackend(instDir, installationDoc, family); backend != "" {
		meta["backend"] = backend
	}
	return meta
}
