package community

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubmitAutoRefreshesOn401AndCachesAggregates(t *testing.T) {
	tmp := t.TempDir()
	credsPath := filepath.Join(tmp, "auth.json")
	cacheDir := filepath.Join(tmp, "cache")
	t.Setenv("INFERYARD_AUTH_PATH", credsPath)
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)

	var seenAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/v1/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"fresh-token","refresh_token":"refresh-2"}`))
		case "/auth/v1/user":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"11111111-1111-1111-1111-111111111111","identities":[{"provider":"github","identity_data":{"user_name":"alice"}}]}`))
		case "/functions/v1/inferyard-submit":
			seenAuth = append(seenAuth, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("Authorization") == "Bearer expired-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"invalid_or_expired_token"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"outcome":"created","submission_id":7,"status":"pending","visibility":"public"}`))
		case "/rest/v1/public_community_aggregates":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"artifact_id":"model-a","hardware_class":"apple-m4-max","engine":"llama-cpp","backend":"metal","suite":"zh-core","bundle_version":"3.1.0","scorer_version":"phase2.v3","reasoning_mode":"off","speed_metric":"decode_tps","median_tps":70.5,"sample_count":4,"contributor_count":3}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("INFERYARD_SUPABASE_URL", srv.URL)
	t.Setenv("INFERYARD_SUPABASE_PUBLISHABLE_KEY", "pk-test")

	initial := Credentials{
		SchemaVersion: 1,
		SupabaseURL:   srv.URL,
		AccessToken:   "expired-token",
		RefreshToken:  "refresh-1",
		UserID:        "11111111-1111-1111-1111-111111111111",
		GitHubLogin:   "alice",
	}
	if err := writeCredsAtomic(credsPath, initial); err != nil {
		t.Fatal(err)
	}

	status := CurrentStatus()
	if !status.Authenticated || status.GitHubLogin != "alice" {
		t.Fatalf("expected authenticated alice, got %+v", status)
	}

	speed := 70.5
	payload := SubmissionPayload{
		SchemaVersion:        SubmissionSchemaVersion,
		SourceManifestSHA256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ArtifactID:           "model-a",
		BindingConfidence:    "catalog_matched",
		Engine:               "llama-cpp",
		Backend:              "metal",
		Suite:                "zh-core",
		BundleVersion:        "3.1.0",
		ScorerVersion:        "phase2.v3",
		ReasoningMode:        "off",
		SpeedMetric:          "decode_tps",
		SpeedTPS:             &speed,
		HardwareLabel:        "Apple M4 Max",
		HardwareClass:        "apple-m4-max",
		Visibility:           "public",
	}
	// Mismatched expected user must be rejected before posting.
	if _, err := SubmitPayloadForUser(context.Background(), "22222222-2222-2222-2222-222222222222", payload, srv.Client()); err == nil || !strings.Contains(err.Error(), "account_changed_reconfirm") {
		t.Fatalf("expected account_changed_reconfirm, got err=%v", err)
	}

	res, err := SubmitPayloadForUser(context.Background(), initial.UserID, payload, srv.Client())
	if err != nil || res.Outcome != "created" || res.SubmissionID != 7 {
		t.Fatalf("SubmitPayload failed: res=%+v err=%v", res, err)
	}
	if len(seenAuth) != 2 || seenAuth[0] != "Bearer expired-token" || seenAuth[1] != "Bearer fresh-token" {
		t.Fatalf("expected 401 refresh retry, got %v", seenAuth)
	}

	aggs, err := FetchAggregates(context.Background(), srv.Client())
	if err != nil || len(aggs) != 1 || aggs[0].ContributorCount != 3 {
		t.Fatalf("FetchAggregates failed: aggs=%+v err=%v", aggs, err)
	}
	cached := LoadCachedAggregates()
	if len(cached) != 1 || cached[0].ArtifactID != "model-a" {
		t.Fatalf("expected cached aggregates offline, got %+v", cached)
	}

	// Verify ManifestSHA256 rejects unsealed run and accepts sealed manifest.
	runDir := filepath.Join(tmp, "run-1")
	_ = os.MkdirAll(runDir, 0o755)
	if _, err := ManifestSHA256(runDir); err == nil {
		t.Fatalf("expected missing manifest error")
	}
	mBytes, _ := json.Marshal(map[string]any{"schema_version": 3, "sealed": true, "files": map[string]any{}})
	_ = os.WriteFile(filepath.Join(runDir, "manifest.json"), mBytes, 0o644)
	if sha, err := ManifestSHA256(runDir); err != nil || len(sha) != 64 {
		t.Fatalf("expected valid manifest sha, got %q err=%v", sha, err)
	}

	// Switching Supabase project URL invalidates credentials for the new project.
	t.Setenv("INFERYARD_SUPABASE_URL", "https://other-project.supabase.co")
	if CurrentStatus().Authenticated {
		t.Fatalf("expected unauthenticated after switching supabase project")
	}
	if _, err := RefreshToken(context.Background(), srv.Client()); err == nil {
		t.Fatalf("expected refresh to fail on mismatched supabase project")
	}

	t.Setenv("INFERYARD_SUPABASE_URL", srv.URL)
	if err := Logout(); err != nil {
		t.Fatal(err)
	}
	if CurrentStatus().Authenticated {
		t.Fatalf("expected logged out status")
	}
}

func TestCallbackLocaleRespectsAcceptLanguagePriority(t *testing.T) {
	cases := []struct {
		header string
		want   string
	}{
		{"en-US,en;q=0.9,zh-CN;q=0.8", "en"},
		{"zh-CN,zh;q=0.9,en;q=0.8", "zh-Hans"},
		{"fr-FR,zh;q=0.5,en;q=0.9", "en"},
		{"en;q=0,zh;q=0.5", "zh-Hans"},
		{"", "en"},
	}
	for _, tc := range cases {
		if got := callbackLocale(tc.header); got != tc.want {
			t.Fatalf("callbackLocale(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
	enPage := renderOAuthCallbackPage("en-US,en;q=0.9,zh-CN;q=0.8", true, "https://example.com/me", "")
	if !strings.Contains(enPage, `<html lang="en">`) || !strings.Contains(enPage, "Authorization Received") {
		t.Fatalf("expected English authorization-received page, got: %s", enPage[:min(len(enPage), 240)])
	}
}
