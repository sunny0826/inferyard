package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrataCatalogUsesOfficialDownloadsNotPolystrata(t *testing.T) {
	catalog := DefaultEngineCatalog()
	family, ok := catalog.FamilyByID("strata")
	if !ok {
		t.Fatal("Strata family missing")
	}
	if family.HomepageURL != "https://github.com/Niko1221/Strata" || family.ReleasesURL != "https://github.com/Niko1221/Strata/releases" {
		t.Fatalf("unexpected Strata source: %+v", family)
	}
	if family.Name != "Strata" || family.ModelFormat != "strata" || family.ExternalApp != true {
		t.Fatalf("unexpected Strata identity: %+v", family)
	}
	if !family.SupportsWizard {
		t.Fatal("Strata catalog entry cannot open the local engine wizard")
	}
	for _, platform := range []string{"darwin/arm64", "linux/amd64", "windows/amd64"} {
		builds := family.Releases[0].BuildsForPlatform(platform)
		if len(builds) != 1 || builds[0].AcquireMode != EngineAcquireExternalPage {
			t.Fatalf("missing official build for %s: %+v", platform, builds)
		}
		artifacts := builds[0].Artifacts
		if len(artifacts) != 2 || artifacts[0].Bytes <= 0 || len(artifacts[0].SHA256) != 64 {
			t.Fatalf("invalid official artifact for %s: %+v", platform, artifacts)
		}
		if !strings.HasPrefix(artifacts[0].URL, strataCatalogDownload) || !strings.HasSuffix(artifacts[1].URL, "strata-feed.json") {
			t.Fatalf("unexpected official URLs for %s: %+v", platform, artifacts)
		}
		if strings.Contains(strings.ToLower(builds[0].InstallCommand), "simplexai") {
			t.Fatalf("PolyStrata source leaked into Strata build: %s", builds[0].InstallCommand)
		}
		if !strings.Contains(builds[0].InstallCommand, "STRATA_FEED=https://github.com/Niko1221/Strata/releases/download/v0.2.26") {
			t.Fatalf("install command does not pin the v0.2.26 feed: %s", builds[0].InstallCommand)
		}
		if artifacts[1].Bytes != 56863 {
			t.Fatalf("strata-feed.json bytes = %d, want 56863", artifacts[1].Bytes)
		}
	}
}

func TestStrataUpdateFetchUsesNikoRepositoryAndExternalAction(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v0.2.26","html_url":"https://github.com/Niko1221/Strata/releases/tag/v0.2.26","draft":false,"assets":[]}`))
	}))
	defer server.Close()
	manager := newEngineUpdateManager(nil, EngineUpdateOptions{GitHubAPIBase: server.URL, HTTPClient: server.Client()})
	rel, err := manager.fetchUpstreamRelease(context.Background(), server.Client(), engineCheckUpstreamTarget{key: "strata", family: "strata"})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/repos/Niko1221/Strata/releases/latest" || rel.Family != "strata" || rel.Distribution != "Niko1221" || rel.Version != "v0.2.26" {
		t.Fatalf("unexpected release: path=%s release=%+v", path, rel)
	}
	action, _ := resolveEngineUpdateAction(EngineUpdateInfo{Family: "strata", HasUpdate: true}, registryEntry{}, false, "", false)
	if action != EngineUpdateActionExternal {
		t.Fatalf("Strata update action = %s", action)
	}
}

func TestStrataDisplayAndEvidenceStaySeparateFromPolystrata(t *testing.T) {
	if got := installationFamilyDisplayName("strata"); got != "Strata" {
		t.Fatalf("installationFamilyDisplayName = %q", got)
	}
	if got := installationFamilyDisplayName("polystrata"); got != "PolyStrata" {
		t.Fatalf("PolyStrata display = %q", got)
	}
	family := "strata"
	key, display := engineFromReportProfile(ReportEngine{Family: &family})
	if key != "strata" || display != "Strata" {
		t.Fatalf("Strata evidence = %q/%q", key, display)
	}
	binary := "/Users/test/.local/share/strata-v0.2.26/components/shapes/q4_lite/strata"
	key, display = engineFromReportProfile(ReportEngine{BinaryPath: &binary})
	if key != "strata" || display != "Strata" {
		t.Fatalf("Strata binary evidence = %q/%q", key, display)
	}
	polyBinary := "/opt/PolyStrata/terminal/engine-poly/strata-poly"
	key, display = engineFromReportProfile(ReportEngine{BinaryPath: &polyBinary})
	if key != "polystrata" || display != "PolyStrata" {
		t.Fatalf("PolyStrata evidence = %q/%q", key, display)
	}
}
