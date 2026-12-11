package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"
)

const dirMirrorToleranceBytes = int64(1 << 20)

// CurationPreparationError mirrors provisioning.PreparationError for catalog resolution failures.
type CurationPreparationError struct {
	Reason  string
	Code    int
	Details map[string]any
	Err     error
}

// Error implements the error interface.
func (e *CurationPreparationError) Error() string {
	if e == nil {
		return ""
	}
	if e.Reason != "" {
		return e.Reason
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("preparation_error (code %d)", e.Code)
}

// Unwrap returns the underlying error, if any.
func (e *CurationPreparationError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// PreparationReason returns the machine-readable preparation error reason.
func (e *CurationPreparationError) PreparationReason() string { return e.Reason }

// PreparationCode returns the CLI exit code (default 2).
func (e *CurationPreparationError) PreparationCode() int {
	if e.Code == 0 {
		return 2
	}
	return e.Code
}

// PreparationDetails returns credential-safe diagnostic details.
func (e *CurationPreparationError) PreparationDetails() map[string]any { return e.Details }

// PreparationErrorDetailer is implemented by errors carrying structured preparation metadata.
type PreparationErrorDetailer interface {
	error
	PreparationReason() string
	PreparationCode() int
	PreparationDetails() map[string]any
}

func newCurationPrepError(reason string, details map[string]any) *CurationPreparationError {
	return &CurationPreparationError{Reason: reason, Code: 2, Details: details}
}

func curationFailureDetails(stage, cause string) map[string]any {
	return map[string]any{
		"failure_stage": stage,
		"failure_cause": cause,
	}
}

// ModelResolveRequest configures URL resolution for catalog add and mirror probing.
type ModelResolveRequest struct {
	URL                string
	Kind               string // "", "auto", "gguf", "ninfer", "directory"
	TokenEnv           string
	Timeout            time.Duration
	ProxyOrigin        string
	HFEndpoint         string
	ModelScopeEndpoint string
	HTTPClient         *http.Client
}

// ModelURLResolver resolves a HuggingFace or ModelScope URL into a model-resolve.v1 map.
type ModelURLResolver func(ctx context.Context, req ModelResolveRequest) (map[string]any, error)

// MirrorProbeOptions configures ProbeModelScopeMirror.
type MirrorProbeOptions struct {
	Timeout            time.Duration
	ProxyOrigin        string
	ModelScopeEndpoint string
	HTTPClient         *http.Client
	Resolver           ModelURLResolver
}

// ResolvedKind infers normalized artifact kind ('directory', 'gguf', or 'ninfer')
// from a resolve payload, matching provisioning/model_mirror.py:resolved_kind.
func ResolvedKind(resolved map[string]any) string {
	raw := strings.ToLower(strings.TrimSpace(asString(resolved["kind"])))
	if raw == "directory" || raw == "gguf" || raw == "ninfer" {
		return raw
	}
	p := strings.ToLower(asString(resolved["path"]))
	if strings.HasSuffix(p, ".ninfer") {
		return "ninfer"
	}
	if strings.HasSuffix(p, ".gguf") {
		return "gguf"
	}
	return "directory"
}

func strictPositiveInt64(v any) *int64 {
	if _, isBool := v.(bool); isBool {
		return nil
	}
	n, ok := validBytes(v)
	if !ok || n <= 0 {
		return nil
	}
	return &n
}

func strictNonnegInt64(v any) *int64 {
	if _, isBool := v.(bool); isBool {
		return nil
	}
	n, ok := validBytes(v)
	if !ok || n < 0 {
		return nil
	}
	return &n
}

// MirrorSizesCompatible verifies primary and mirror byte sizes are known and match,
// matching provisioning/model_mirror.py:mirror_sizes_compatible.
func MirrorSizesCompatible(kind string, primaryBytes, mirrorBytes *int64) bool {
	if primaryBytes == nil || mirrorBytes == nil || *primaryBytes <= 0 || *mirrorBytes <= 0 {
		return false
	}
	if kind == "directory" {
		tol := max(dirMirrorToleranceBytes, int64(float64(*primaryBytes)*0.001))
		diff := *mirrorBytes - *primaryBytes
		if diff < 0 {
			diff = -diff
		}
		return diff <= tol
	}
	return *mirrorBytes == *primaryBytes
}

// BuildModelScopeMirrorURL builds the canonical same-repo ModelScope mirror URL for a resolved HF source,
// matching provisioning/model_mirror.py:build_modelscope_mirror_url.
func BuildModelScopeMirrorURL(resolved map[string]any) string {
	if asString(resolved["platform"]) != "huggingface" {
		return ""
	}
	repo := strings.Trim(asString(resolved["repository"]), "/")
	if repo == "" || !strings.Contains(repo, "/") {
		return ""
	}
	kind := ResolvedKind(resolved)
	relPath := strings.Trim(asString(resolved["path"]), "/")
	if kind == "directory" {
		suffix := ""
		if relPath != "" {
			suffix = "/tree/master/" + quoteCurationURLPath(relPath)
		}
		return "https://modelscope.cn/models/" + repo + suffix
	}
	if relPath == "" {
		return ""
	}
	return "https://modelscope.cn/models/" + repo + "/resolve/master/" + quoteCurationURLPath(relPath)
}

func parseDirectoryAssetSizeMap(raw any) map[string]int64 {
	switch m := raw.(type) {
	case map[string]int64:
		if len(m) == 0 {
			return nil
		}
		out := make(map[string]int64, len(m))
		for k, v := range m {
			if v < 0 {
				return nil
			}
			out[k] = v
		}
		return out
	case map[string]int:
		if len(m) == 0 {
			return nil
		}
		out := make(map[string]int64, len(m))
		for k, v := range m {
			if v < 0 {
				return nil
			}
			out[k] = int64(v)
		}
		return out
	case map[string]any:
		if len(m) == 0 {
			return nil
		}
		out := make(map[string]int64, len(m))
		for k, v := range m {
			sz := strictNonnegInt64(v)
			if sz == nil {
				return nil
			}
			out[k] = *sz
		}
		return out
	default:
		return nil
	}
}

func hasRequiredDirectoryAssets(assets map[string]int64) bool {
	hasConfig, hasTok, hasWeights := false, false, false
	for rel := range assets {
		n := strings.ToLower(rel)
		if n == "config.json" {
			hasConfig = true
		}
		if n == "tokenizer.json" || n == "tokenizer.model" || n == "tokenizer_config.json" || strings.HasSuffix(n, "/tokenizer.json") {
			hasTok = true
		}
		if strings.HasSuffix(n, ".safetensors") || (strings.HasPrefix(path.Base(n), "pytorch_model") && strings.HasSuffix(n, ".bin")) {
			hasWeights = true
		}
	}
	return hasConfig && hasTok && hasWeights
}

func verifyDirectoryAssets(resolved, mirror map[string]any, checkedURL string) map[string]any {
	primaryAssets := parseDirectoryAssetSizeMap(resolved["directory_assets"])
	mirrorAssets := parseDirectoryAssetSizeMap(mirror["directory_assets"])
	if primaryAssets == nil || mirrorAssets == nil {
		return map[string]any{"status": "assets_unverified", "checked_url": checkedURL}
	}
	if !hasRequiredDirectoryAssets(mirrorAssets) {
		return map[string]any{
			"status":      "assets_mismatch",
			"checked_url": checkedURL,
			"reason":      "incomplete_model_directory",
		}
	}
	var mismatched []string
	for rel, sz := range primaryAssets {
		mSz, exists := mirrorAssets[rel]
		if !exists || mSz != sz {
			mismatched = append(mismatched, rel)
		}
	}
	sort.Strings(mismatched)
	if len(mismatched) > 0 {
		if len(mismatched) > 10 {
			mismatched = mismatched[:10]
		}
		return map[string]any{
			"status":            "assets_mismatch",
			"checked_url":       checkedURL,
			"mismatched_assets": mismatched,
		}
	}
	return nil
}

// VerifyMirrorEquivalence verifies that mirror matches resolved in kind and runtime file sizes,
// matching provisioning/model_mirror.py:verify_mirror_equivalence. Returns nil when equivalent.
func VerifyMirrorEquivalence(resolved, mirror map[string]any, checkedURL string) map[string]any {
	kind := ResolvedKind(resolved)
	if ResolvedKind(mirror) != kind {
		return map[string]any{"status": "kind_mismatch", "checked_url": checkedURL}
	}
	_, hasPrimaryAssets := resolved["directory_assets"]
	_, hasMirrorAssets := mirror["directory_assets"]
	if kind == "directory" && (hasPrimaryAssets || hasMirrorAssets) {
		return verifyDirectoryAssets(resolved, mirror, checkedURL)
	}
	primaryBytes := strictPositiveInt64(resolved["bytes"])
	mirrorBytes := strictPositiveInt64(mirror["bytes"])
	if primaryBytes == nil || mirrorBytes == nil {
		return map[string]any{
			"status":        "size_unverified",
			"checked_url":   checkedURL,
			"primary_bytes": resolved["bytes"],
			"mirror_bytes":  mirror["bytes"],
		}
	}
	if !MirrorSizesCompatible(kind, primaryBytes, mirrorBytes) {
		return map[string]any{
			"status":        "size_mismatch",
			"checked_url":   checkedURL,
			"primary_bytes": *primaryBytes,
			"mirror_bytes":  *mirrorBytes,
		}
	}
	return nil
}

// ProbeModelScopeMirror probes the canonical same-repo ModelScope mirror for a resolved HuggingFace source,
// matching provisioning/model_mirror.py:probe_modelscope_mirror.
func ProbeModelScopeMirror(
	ctx context.Context,
	resolved map[string]any,
	opts MirrorProbeOptions,
) (map[string]any, map[string]any, error) {
	if asString(resolved["platform"]) != "huggingface" {
		return nil, map[string]any{"status": "skipped", "reason": "primary_not_huggingface"}, nil
	}
	candidateURL := BuildModelScopeMirrorURL(resolved)
	if candidateURL == "" {
		return nil, map[string]any{"status": "skipped", "reason": "unmappable_source"}, nil
	}
	resolver := opts.Resolver
	if resolver == nil {
		resolver = ResolveModelURL
	}
	mirror, err := resolver(ctx, ModelResolveRequest{
		URL:                candidateURL,
		Kind:               ResolvedKind(resolved),
		TokenEnv:           "",
		Timeout:            opts.Timeout,
		ProxyOrigin:        opts.ProxyOrigin,
		ModelScopeEndpoint: opts.ModelScopeEndpoint,
		HTTPClient:         opts.HTTPClient,
	})
	if err != nil {
		if ctx != nil && ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return nil, nil, err
		}
		var det PreparationErrorDetailer
		if errors.As(err, &det) {
			details := det.PreparationDetails()
			cause := asString(details["failure_cause"])
			status := "probe_failed"
			if cause == "not_found" {
				status = "not_found"
			}
			return nil, map[string]any{
				"status":      status,
				"checked_url": candidateURL,
				"reason":      det.PreparationReason(),
				"details":     details,
			}, nil
		}
		return nil, map[string]any{
			"status":      "probe_failed",
			"checked_url": candidateURL,
			"reason":      err.Error(),
		}, nil
	}
	if mismatch := VerifyMirrorEquivalence(resolved, mirror, candidateURL); mismatch != nil {
		return nil, mismatch, nil
	}
	return mirror, map[string]any{
		"status":      "matched",
		"checked_url": candidateURL,
		"pinned_url":  mirror["pinned_url"],
	}, nil
}
