package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultBundleURL = "https://updates.guoxudong.io/catalog/v1/catalog.bundle.json"
	cacheMetaName    = "catalog.meta.json"
	maxBundleBytes   = 16 << 20 // 16 MiB safety cap
)

type bundleEnvelope struct {
	Catalog  RawCatalog                 `json:"catalog"`
	Evidence map[string][]json.RawMessage `json:"evidence"`
}

var (
	supportedSuiteMajors = map[string]string{
		"zh-core":          "3",
		"zh-svg-pelican":   "1",
		"zh-context-speed": "2026",
		"zh-smoke":         "3",
	}
	supportedScorerVersions = map[string]bool{
		"phase2.v3": true,
		"phase2.v2": true,
		"phase2.v1": true,
	}
)

type cacheMeta struct {
	ETag   string `json:"etag"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

// RefreshResult reports the outcome of a remote catalog refresh check.
type RefreshResult struct {
	Status      string `json:"status"` // updated, not_modified, offline_fallback, rejected
	ETag        string `json:"etag,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	URL         string `json:"url,omitempty"`
	CachePath   string `json:"cache_path,omitempty"`
	FamilyCount int    `json:"family_count,omitempty"`
	Error       string `json:"error,omitempty"`
}

// BundleURL returns the configured catalog bundle URL (env override or default R2 URL).
func BundleURL() string {
	if envURL := strings.TrimSpace(os.Getenv("INFERYARD_CATALOG_URL")); envURL != "" {
		return envURL
	}
	return DefaultBundleURL
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func validateEvidenceEntryRaw(raw json.RawMessage) (RawEvidence, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return RawEvidence{}, fmt.Errorf("invalid evidence entry: %w", err)
	}
	if _, hasLegacy := fields["inferyard_version"]; hasLegacy {
		return RawEvidence{}, fmt.Errorf("legacy inferyard_version field not allowed")
	}
	var ev RawEvidence
	if err := json.Unmarshal(raw, &ev); err != nil {
		return RawEvidence{}, fmt.Errorf("parse evidence entry: %w", err)
	}
	wantMajor, ok := supportedSuiteMajors[ev.Suite]
	if !ok {
		return RawEvidence{}, fmt.Errorf("unsupported suite %q", ev.Suite)
	}
	major, _, _ := strings.Cut(ev.BundleVersion, ".")
	if major != wantMajor {
		return RawEvidence{}, fmt.Errorf("incompatible bundle_version %q for suite %q", ev.BundleVersion, ev.Suite)
	}
	if !supportedScorerVersions[ev.ScorerVersion] {
		return RawEvidence{}, fmt.Errorf("unsupported scorer_version %q", ev.ScorerVersion)
	}
	return ev, nil
}

// ParseBundle validates and decodes a catalog.bundle.json payload.
func ParseBundle(raw []byte) (*RawCatalog, map[string][]RawEvidence, error) {
	var env bundleEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, nil, fmt.Errorf("parse catalog bundle: %w", err)
	}
	if env.Catalog.SchemaVersion != 1 || env.Catalog.Definition != "model-catalog.v1" || len(env.Catalog.Models) == 0 {
		return nil, nil, fmt.Errorf("invalid catalog bundle: unsupported catalog schema or empty models")
	}
	knownArtifacts := map[string]bool{}
	for _, fam := range env.Catalog.Models {
		for _, art := range fam.Artifacts {
			knownArtifacts[art.ID] = true
		}
	}
	evMap := map[string][]RawEvidence{}
	for artID, rawEntries := range env.Evidence {
		if !knownArtifacts[artID] {
			return nil, nil, fmt.Errorf("evidence references unknown artifact_id %q", artID)
		}
		parsed := make([]RawEvidence, 0, len(rawEntries))
		for _, item := range rawEntries {
			ev, err := validateEvidenceEntryRaw(item)
			if err != nil {
				return nil, nil, fmt.Errorf("evidence[%s]: %w", artID, err)
			}
			parsed = append(parsed, ev)
		}
		evMap[artID] = parsed
	}
	return &env.Catalog, evMap, nil
}

// LoadBundleFile reads and validates a catalog.bundle.json file from disk.
func LoadBundleFile(path string) (*RawCatalog, map[string][]RawEvidence, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return ParseBundle(raw)
}

func isRegularFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func findBundledBundleFrom(exePath string) string {
	if exePath == "" {
		return ""
	}
	exeDirs := []string{filepath.Dir(exePath)}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
		if rDir := filepath.Dir(resolved); rDir != exeDirs[0] {
			exeDirs = append([]string{rDir}, exeDirs...)
		}
	}
	for _, exeDir := range exeDirs {
		for _, cand := range []string{
			filepath.Join(exeDir, "..", "Resources", cacheBundleName),
			filepath.Join(exeDir, cacheBundleName),
		} {
			if clean := filepath.Clean(cand); isRegularFile(clean) {
				return clean
			}
		}
	}
	return ""
}

// FindBundledBundleFile locates a packaged catalog.bundle.json shipped beside the Studio binary.
func FindBundledBundleFile() string {
	if envPath := strings.TrimSpace(os.Getenv("INFERYARD_BUNDLED_CATALOG_PATH")); envPath != "" {
		if isRegularFile(envPath) {
			return envPath
		}
	}
	exe, _ := os.Executable()
	return findBundledBundleFrom(exe)
}

// LoadBestCatalog loads the highest-priority valid catalog source:
// 1. Valid refreshed cache bundle in CacheDir
// 2. Packaged catalog.bundle.json shipped with Studio
// 3. Development repo models/ directory
func LoadBestCatalog() (*RawCatalog, map[string][]RawEvidence, string, error) {
	if dir := CacheDir(); dir != "" {
		cachePath := filepath.Join(dir, cacheBundleName)
		if isRegularFile(cachePath) {
			if doc, evMap, err := LoadBundleFile(cachePath); err == nil {
				doc.SourceKind = "cache"
				return doc, evMap, "cache", nil
			}
		}
	}
	if bundledPath := FindBundledBundleFile(); bundledPath != "" {
		if doc, evMap, err := LoadBundleFile(bundledPath); err == nil {
			doc.SourceKind = "bundled"
			return doc, evMap, "bundled", nil
		}
	}
	if repoDir := FindRepoModelsDir(); repoDir != "" {
		if doc, evMap, err := LoadFromDir(repoDir); err == nil {
			doc.SourceKind = "bundled"
			return doc, evMap, "bundled", nil
		}
	}
	return nil, nil, "", fmt.Errorf("no valid model catalog found")
}

func readValidCachedETag(cacheDir, targetURL string) (string, bool) {
	metaBytes, err := os.ReadFile(filepath.Join(cacheDir, cacheMetaName))
	if err != nil {
		return "", false
	}
	var meta cacheMeta
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return "", false
	}
	if meta.URL != targetURL || meta.ETag == "" || meta.SHA256 == "" {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(cacheDir, cacheBundleName))
	if err != nil || sha256Hex(raw) != meta.SHA256 {
		return "", false
	}
	if _, _, err := ParseBundle(raw); err != nil {
		return "", false
	}
	return meta.ETag, true
}

func writeFileAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(dest)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func saveRemoteBundle(resp *http.Response, urlStr, bundlePath, metaPath string) RefreshResult {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBundleBytes+1))
	if err != nil {
		return RefreshResult{Status: "offline_fallback", URL: urlStr, CachePath: bundlePath, Error: err.Error()}
	}
	if len(raw) > maxBundleBytes {
		return RefreshResult{Status: "rejected", URL: urlStr, CachePath: bundlePath, Error: "bundle_too_large"}
	}
	doc, _, err := ParseBundle(raw)
	if err != nil {
		return RefreshResult{Status: "rejected", URL: urlStr, CachePath: bundlePath, Error: err.Error()}
	}
	actualSHA := sha256Hex(raw)
	if err := writeFileAtomic(bundlePath, raw); err != nil {
		return RefreshResult{Status: "offline_fallback", URL: urlStr, CachePath: bundlePath, Error: err.Error()}
	}
	newETag := strings.TrimSpace(resp.Header.Get("ETag"))
	metaBytes, _ := json.MarshalIndent(cacheMeta{ETag: newETag, SHA256: actualSHA, URL: urlStr}, "", "  ")
	_ = writeFileAtomic(metaPath, metaBytes)
	return RefreshResult{
		Status: "updated", ETag: newETag, SHA256: actualSHA,
		URL: urlStr, CachePath: bundlePath, FamilyCount: len(doc.Models),
	}
}

// RefreshRemote fetches catalog.bundle.json with ETag validation and atomically updates CacheDir.
func RefreshRemote(ctx context.Context, targetURL string, client *http.Client) RefreshResult {
	urlStr := strings.TrimSpace(targetURL)
	if urlStr == "" {
		urlStr = BundleURL()
	}
	dir := CacheDir()
	if dir == "" {
		return RefreshResult{Status: "offline_fallback", URL: urlStr, Error: "cache_dir_unavailable"}
	}
	bundlePath, metaPath := filepath.Join(dir, cacheBundleName), filepath.Join(dir, cacheMetaName)
	etag, validCache := readValidCachedETag(dir, urlStr)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return RefreshResult{Status: "offline_fallback", URL: urlStr, CachePath: bundlePath, Error: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "InferYard-Studio-Catalog/1")
	if validCache && etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return RefreshResult{Status: "offline_fallback", URL: urlStr, CachePath: bundlePath, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		if validCache {
			return RefreshResult{Status: "not_modified", ETag: etag, URL: urlStr, CachePath: bundlePath}
		}
		return RefreshResult{Status: "rejected", URL: urlStr, CachePath: bundlePath, Error: "unexpected_304_without_valid_cache"}
	}
	if resp.StatusCode != http.StatusOK {
		return RefreshResult{Status: "offline_fallback", URL: urlStr, CachePath: bundlePath, Error: fmt.Sprintf("http_%d", resp.StatusCode)}
	}
	return saveRemoteBundle(resp, urlStr, bundlePath, metaPath)
}
