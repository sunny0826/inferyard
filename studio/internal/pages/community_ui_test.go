package pages

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

func TestSettingsCommunityAuthCardStates(t *testing.T) {
	authPath := filepath.Join(t.TempDir(), "auth.json")
	t.Setenv("INFERYARD_AUTH_PATH", authPath)

	sOut := readyState("settings")
	ttOut := testUI(func(c *ui.Context) { sOut.settingsCommunitySection(c) }, 900, 400)
	ttOut.Frame()
	requireFind(t, ttOut, l10n.TR("settings.community.sign_in"))

	creds := map[string]any{
		"access_token":  "tok",
		"refresh_token": "ref",
		"expires_at":    9999999999,
		"user_id":       "11111111-1111-1111-1111-111111111111",
		"github_login":  "alice_bench",
	}
	raw, _ := json.Marshal(creds)
	if err := os.WriteFile(authPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	sIn := readyState("settings")
	ttIn := testUI(func(c *ui.Context) { sIn.settingsCommunitySection(c) }, 900, 400)
	ttIn.Frame()
	requireFind(t, ttIn, l10n.TRf("settings.community.signed_in_desc", "login", "alice_bench"))
	requireFind(t, ttIn, l10n.TR("settings.community.sign_out"))
}

func TestModelCatalogDrawerShowsCachedCommunityBenchmarks(t *testing.T) {
	cacheDir := t.TempDir()
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)
	aggRaw := `[{
		"artifact_id": "model-qwen3-0.6b-q8",
		"hardware_class": "apple-m4-max-64gb",
		"engine": "llama-cpp",
		"backend": "metal",
		"suite": "zh-core",
		"bundle_version": "3.1.0",
		"scorer_version": "phase2.v3",
		"reasoning_mode": "off",
		"speed_metric": "decode_tps",
		"median_tps": 91.5,
		"median_pass_rate": 0.9,
		"sample_count": 4,
		"contributor_count": 3
	}]`
	if err := os.WriteFile(filepath.Join(cacheDir, "community-aggregates.json"), []byte(aggRaw), 0o644); err != nil {
		t.Fatal(err)
	}

	s := readyState("models")
	tt := testUI(func(c *ui.Context) { s.renderDrawerCommunityBenchmarks(c, "model-qwen3-0.6b-q8", "local") }, 600, 500)
	tt.Frame()
	requireFind(t, tt, l10n.TR("models.catalog.community.heading"))
	requireFind(t, tt, "91.5 tok/s · 90.0%")
}

func writeSealedRunDirForTest(t *testing.T) string {
	t.Helper()
	runDir := t.TempDir()
	inputsRaw := []byte(`{"documents":{"config":{"payload":{"generation":{"reasoning_mode":"on"}}}}}`)
	eventsRaw := []byte(`{"event_type":"request_scored","data":{"scorer_version":"phase2.v2"}}` + "\n")
	if err := os.WriteFile(filepath.Join(runDir, "inputs.json"), inputsRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "events.jsonl"), eventsRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	hashHex := func(b []byte) string {
		sum := sha256.Sum256(b)
		return hex.EncodeToString(sum[:])
	}
	manifest := map[string]any{
		"sealed": true,
		"files": map[string]any{
			"inputs.json":  map[string]any{"sha256": hashHex(inputsRaw), "bytes": len(inputsRaw), "derived": false},
			"events.jsonl": map[string]any{"sha256": hashHex(eventsRaw), "bytes": len(eventsRaw), "derived": false},
		},
	}
	mRaw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(runDir, "manifest.json"), mRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	return runDir
}

func TestReportCommunityShareGatingAndPayloadProjection(t *testing.T) {
	runDir := writeSealedRunDirForTest(t)
	tps := 78.4
	num, den := int64(9), int64(10)
	cpu := "Apple M4 Max"
	mem := int64(64) << 30
	fam := "llama-cpp"
	run := core.ReportRun{
		Source: inferyard.StudioSource{RunID: "run-1", Path: runDir},
		Model:  "model-qwen3-0.6b-q8",
		Facets: inferyard.StudioFacets{BundleLabel: "zh-core · 3.1.0"},
		Profile: inferyard.StudioProfile{
			Engine:  inferyard.StudioEngine{Adapter: "llama_cpp", Backend: "metal", Family: &fam},
			Machine: inferyard.StudioMachine{CPU: &cpu, MemoryTotalBytes: &mem},
		},
		Dashboard: inferyard.StudioDashboard{
			Quality:    inferyard.StudioQuality{StudioCounts: inferyard.StudioCounts{Numerator: &num, Denominator: &den}},
			Throughput: &inferyard.StudioThroughput{DecodeTokensPerSecond: &tps},
		},
	}

	// Sealed local run shows Share button and projects real inputs.json + events.jsonl metadata.
	localRep := &reportViewState{reference: runDir, run: 0}
	s := readyState("reports")
	tt := testUI(func(c *ui.Context) { s.renderReportCommunityShare(c, localRep, run) }, 700, 300)
	tt.Frame()
	requireFind(t, tt, l10n.TR("reports.community.share_button"))

	longChineseNote := strings.Repeat("测试备注", 100)
	payload, err := buildSubmissionFromReportRun(localRep, run, "anonymous", longChineseNote)
	if err != nil {
		t.Fatalf("buildSubmissionFromReportRun: %v", err)
	}
	if payload.ReasoningMode != "on" || payload.ScorerVersion != "phase2.v2" {
		t.Fatalf("unexpected workload metadata: mode=%q scorer=%q", payload.ReasoningMode, payload.ScorerVersion)
	}
	if payload.Visibility != "anonymous" || !utf8.ValidString(payload.Note) || len([]rune(payload.Note)) != 280 {
		t.Fatalf("unexpected visibility/note: vis=%q runes=%d valid=%v", payload.Visibility, len([]rune(payload.Note)), utf8.ValidString(payload.Note))
	}

	// Remote report hides Share button.
	remoteRep := &reportViewState{reference: "remote://node-1/rep-1", run: 0}
	sRem := readyState("reports")
	ttRem := testUI(func(c *ui.Context) { sRem.renderReportCommunityShare(c, remoteRep, run) }, 700, 300)
	ttRem.Frame()
	if _, ok := ttRem.Find(l10n.TR("reports.community.share_button")); ok {
		t.Fatalf("remote report should not show Share to Community button")
	}

	// Diagnostic run hides Share button.
	diagRun := run
	diagRun.Diagnostic = true
	sDiag := readyState("reports")
	ttDiag := testUI(func(c *ui.Context) { sDiag.renderReportCommunityShare(c, localRep, diagRun) }, 700, 300)
	ttDiag.Frame()
	if _, ok := ttDiag.Find(l10n.TR("reports.community.share_button")); ok {
		t.Fatalf("diagnostic run should not show Share to Community button")
	}

	// Tampering original evidence causes VerifyManifestAndHash rejection.
	if err := os.WriteFile(filepath.Join(runDir, "events.jsonl"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := buildSubmissionFromReportRun(localRep, run, "public", ""); err == nil {
		t.Fatalf("expected tampered evidence file to be rejected")
	}
}
