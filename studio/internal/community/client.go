package community

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"inferyard/studio/internal/catalog"
)

const (
	SubmissionSchemaVersion = "community-submission.v1"
	aggregatesCacheFile     = "community-aggregates.json"
)

// AggregateEntry mirrors public_community_aggregates from Supabase.
type AggregateEntry struct {
	ArtifactID       string   `json:"artifact_id"`
	HardwareClass    string   `json:"hardware_class"`
	Engine           string   `json:"engine"`
	Backend          string   `json:"backend"`
	Suite            string   `json:"suite"`
	BundleVersion    string   `json:"bundle_version"`
	ScorerVersion    string   `json:"scorer_version"`
	ReasoningMode    string   `json:"reasoning_mode"`
	SpeedMetric      string   `json:"speed_metric"`
	MedianTPS        *float64 `json:"median_tps"`
	P25TPS           *float64 `json:"p25_tps"`
	P75TPS           *float64 `json:"p75_tps"`
	MedianPassRate   *float64 `json:"median_pass_rate"`
	SampleCount      int      `json:"sample_count"`
	ContributorCount int      `json:"contributor_count"`
	UpdatedAt        string   `json:"updated_at"`
}

// SubmissionPayload matches community-submission.v1 accepted by inferyard-submit.
type SubmissionPayload struct {
	SchemaVersion        string   `json:"schema_version"`
	SourceManifestSHA256 string   `json:"source_manifest_sha256"`
	ArtifactID           string   `json:"artifact_id"`
	ModelSourceRef       string   `json:"model_source_ref"`
	BindingConfidence    string   `json:"binding_confidence"`
	Engine               string   `json:"engine"`
	Backend              string   `json:"backend"`
	Suite                string   `json:"suite"`
	BundleVersion        string   `json:"bundle_version"`
	ScorerVersion        string   `json:"scorer_version"`
	ReasoningMode        string   `json:"reasoning_mode"`
	SpeedMetric          string   `json:"speed_metric"`
	SpeedTPS             *float64 `json:"speed_tps"`
	Passed               *int     `json:"passed"`
	Total                *int     `json:"total"`
	PassRate             *float64 `json:"pass_rate"`
	PeakMemBytes         *int64   `json:"peak_mem_bytes"`
	HardwareLabel        string   `json:"hardware_label"`
	HardwareClass        string   `json:"hardware_class"`
	Visibility           string   `json:"visibility"`
	Note                 string   `json:"note"`
}

// SubmitResult captures the outcome of POST /functions/v1/inferyard-submit.
type SubmitResult struct {
	Outcome      string `json:"outcome"`
	SubmissionID int64  `json:"submission_id"`
	Status       string `json:"status"`
	Visibility   string `json:"visibility"`
	WorkspaceURL string `json:"workspace_url"`
	Error        string `json:"error,omitempty"`
}

func NormalizeHardwareClass(label string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(label)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "unknown"
	}
	if len(res) > 120 {
		return res[:120]
	}
	return res
}

func aggregatesCachePath() string {
	dir := catalog.CacheDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, aggregatesCacheFile)
}

// LoadCachedAggregates reads the local offline cache of community aggregates.
func LoadCachedAggregates() []AggregateEntry {
	path := aggregatesCachePath()
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var entries []AggregateEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}
	return entries
}

// FetchAggregates fetches public_community_aggregates from Supabase and updates the local cache.
func FetchAggregates(ctx context.Context, client *http.Client) ([]AggregateEntry, error) {
	endpoint := SupabaseURL() + "/rest/v1/public_community_aggregates?select=*&order=sample_count.desc&limit=500"
	status, raw, err := httpJSON(ctx, client, http.MethodGet, endpoint, map[string]string{
		"apikey":        SupabasePublishableKey(),
		"Authorization": "Bearer " + SupabasePublishableKey(),
		"Accept":        "application/json",
	}, nil)
	if err != nil || status != http.StatusOK {
		return nil, fmt.Errorf("fetch_community_aggregates_failed: status=%d err=%v", status, err)
	}
	var entries []AggregateEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	if path := aggregatesCachePath(); path != "" {
		_ = writeBytesAtomic(path, raw)
	}
	return entries, nil
}

func writeBytesAtomic(dest string, data []byte) error {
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

// AggregatesForArtifact filters aggregate buckets for one artifact, prioritizing matching hardware class.
func AggregatesForArtifact(entries []AggregateEntry, artifactID, preferredHWClass string) []AggregateEntry {
	var matched []AggregateEntry
	for _, e := range entries {
		if e.ArtifactID == artifactID {
			matched = append(matched, e)
		}
	}
	hwNorm := NormalizeHardwareClass(preferredHWClass)
	sort.SliceStable(matched, func(i, j int) bool {
		iSame := hwNorm != "unknown" && matched[i].HardwareClass == hwNorm
		jSame := hwNorm != "unknown" && matched[j].HardwareClass == hwNorm
		if iSame != jSame {
			return iSame
		}
		return matched[i].SampleCount > matched[j].SampleCount
	})
	return matched
}

// SubmitPayload posts a community-submission.v1 payload to inferyard-submit, auto-refreshing once on 401.
func SubmitPayload(ctx context.Context, payload SubmissionPayload, client *http.Client) (SubmitResult, error) {
	return SubmitPayloadForUser(ctx, "", payload, client)
}

// SubmitPayloadForUser submits only when shared credentials still match expectedUserID (if non-empty).
func SubmitPayloadForUser(ctx context.Context, expectedUserID string, payload SubmissionPayload, client *http.Client) (SubmitResult, error) {
	token, err := loadAccessTokenForUser(expectedUserID)
	if err != nil {
		return SubmitResult{}, err
	}
	status, raw, err := postSubmission(ctx, client, token, payload)
	if err != nil {
		return SubmitResult{}, err
	}
	if status == http.StatusUnauthorized {
		refreshed, rErr := RefreshToken(ctx, client)
		if rErr != nil {
			return SubmitResult{}, rErr
		}
		if expectedUserID != "" && refreshed.UserID != expectedUserID {
			return SubmitResult{}, fmt.Errorf("account_changed_reconfirm")
		}
		status, raw, err = postSubmission(ctx, client, refreshed.AccessToken, payload)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	var out SubmitResult
	_ = json.Unmarshal(raw, &out)
	out.WorkspaceURL = WebsiteURL() + "/me"
	if status != http.StatusOK && status != http.StatusCreated {
		errMsg := out.Error
		if errMsg == "" {
			errMsg = fmt.Sprintf("http_%d", status)
		}
		return out, fmt.Errorf("submit_failed (%d): %s", status, errMsg)
	}
	return out, nil
}

func postSubmission(ctx context.Context, client *http.Client, token string, payload SubmissionPayload) (int, []byte, error) {
	return httpJSON(ctx, client, http.MethodPost, SupabaseURL()+"/functions/v1/inferyard-submit", map[string]string{
		"Authorization": "Bearer " + token,
		"apikey":        SupabasePublishableKey(),
		"Content-Type":  "application/json",
		"User-Agent":    "InferYard-Studio/1",
	}, payload)
}

type manifestFileEntry struct {
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Derived bool   `json:"derived"`
}

// ManifestSHA256 checks a local run directory has a sealed manifest.json and returns its SHA-256 hex.
func ManifestSHA256(runDir string) (string, error) {
	if strings.TrimSpace(runDir) == "" {
		return "", fmt.Errorf("missing_run_dir")
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "manifest.json"))
	if err != nil {
		return "", fmt.Errorf("run_not_sealed_missing_manifest")
	}
	var m struct {
		Sealed bool `json:"sealed"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || !m.Sealed {
		return "", fmt.Errorf("run_not_sealed")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func verifyManifestEntry(runDir, name string, info manifestFileEntry) error {
	if info.Derived {
		return nil
	}
	if name == "" || name == "manifest.json" || filepath.Base(name) != name {
		return fmt.Errorf("invalid_manifest_entry")
	}
	data, err := os.ReadFile(filepath.Join(runDir, name))
	if err != nil {
		return fmt.Errorf("original_evidence_missing: %s", name)
	}
	if int64(len(data)) != info.Bytes {
		return fmt.Errorf("original_evidence_hash_mismatch: %s", name)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != strings.ToLower(strings.TrimSpace(info.SHA256)) {
		return fmt.Errorf("original_evidence_hash_mismatch: %s", name)
	}
	return nil
}

// VerifyManifestAndHash verifies sealed manifest.json plus every original evidence file hash before submission.
func VerifyManifestAndHash(runDir string) (string, error) {
	if strings.TrimSpace(runDir) == "" {
		return "", fmt.Errorf("missing_run_dir")
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "manifest.json"))
	if err != nil {
		return "", fmt.Errorf("run_not_sealed_missing_manifest")
	}
	var m struct {
		Sealed bool                         `json:"sealed"`
		Files  map[string]manifestFileEntry `json:"files"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || !m.Sealed || len(m.Files) == 0 {
		return "", fmt.Errorf("run_not_sealed")
	}
	for name, info := range m.Files {
		if err := verifyManifestEntry(runDir, name, info); err != nil {
			return "", err
		}
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
