package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrataCatalogIsManagedLikePolystrata(t *testing.T) {
	catalog := DefaultEngineCatalog()
	family, ok := catalog.FamilyByID("strata")
	if !ok {
		t.Fatal("Strata family missing")
	}
	if family.HomepageURL != "https://github.com/Niko1221/Strata" || family.ReleasesURL != "https://github.com/Niko1221/Strata/releases" {
		t.Fatalf("unexpected Strata source: %+v", family)
	}
	if family.Name != "Strata" || family.ModelFormat != "strata" || family.ExternalApp {
		t.Fatalf("Strata must be a managed engine family, not an external app: %+v", family)
	}
	if !family.SupportsWizard {
		t.Fatal("Strata catalog entry cannot open the local engine wizard")
	}
	for _, platform := range []string{"darwin/arm64", "linux/amd64", "windows/amd64"} {
		builds := family.Releases[0].BuildsForPlatform(platform)
		if len(builds) != 1 || builds[0].AcquireMode != EngineAcquireManagedSetup {
			t.Fatalf("missing managed build for %s: %+v", platform, builds)
		}
		artifacts := builds[0].Artifacts
		if len(artifacts) != 2 || artifacts[0].Role != "engine" || artifacts[1].Role != "update_feed" {
			t.Fatalf("expected terminal + feed artifacts for %s: %+v", platform, artifacts)
		}
		terminal := artifacts[0]
		if terminal.Bytes <= 0 || len(terminal.SHA256) != 64 || !strings.HasPrefix(terminal.URL, strataCatalogDownload) {
			t.Fatalf("invalid official Terminal artifact for %s: %+v", platform, terminal)
		}
		if !strings.HasSuffix(artifacts[1].URL, "strata-feed.json") {
			t.Fatalf("unexpected feed artifact for %s: %+v", platform, artifacts[1])
		}
		if strings.Contains(strings.ToLower(builds[0].InstallCommand), "simplexai") || !strings.Contains(builds[0].InstallCommand, "prepare-strata") {
			t.Fatalf("install command must use the managed Strata installer: %s", builds[0].InstallCommand)
		}
		if pinned, ok := strataTerminalArtifact(platform); !ok || pinned.SHA256 != terminal.SHA256 {
			t.Fatalf("pinned Terminal artifact mismatch for %s", platform)
		}
	}
}

func TestStrataUpdateFetchUsesNikoRepositoryAndManagedAction(t *testing.T) {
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
	terminal := "https://github.com/Niko1221/Strata/releases/download/v0.2.27/strata-control-0.1.75-macos-arm64.tar.gz"
	action, _ := resolveEngineUpdateAction(EngineUpdateInfo{Family: "strata", HasUpdate: true, DownloadURL: terminal, ArchiveSHA256: strings.Repeat("a", 64)}, registryEntry{}, false, "darwin/arm64", false)
	if action != EngineUpdateActionManaged {
		t.Fatalf("Strata update action = %s", action)
	}
	if action, _ := resolveEngineUpdateAction(EngineUpdateInfo{Family: "strata", HasUpdate: true, DownloadURL: terminal}, registryEntry{}, false, "darwin/arm64", false); action != EngineUpdateActionDrawer {
		t.Fatalf("Strata update without a verified archive digest must fall back to drawer, got %s", action)
	}
	if strataFeedURL(terminal) != "https://github.com/Niko1221/Strata/releases/download/v0.2.27" {
		t.Fatalf("unexpected feed folder: %s", strataFeedURL(terminal))
	}
	older := "https://github.com/Niko1221/Strata/releases/download/v0.2.27/strata-control-0.1.75-macos-arm64.tar.gz"
	asset, ok := matchStrataTerminalAsset([]remoteReleaseAsset{
		{Name: "Strata-0.2.27-macos-arm64.dmg", URL: "x"},
		{Name: "strata-control-0.1.75-macos-arm64.tar.gz", URL: older, SHA256: strings.Repeat("a", 64)},
		{Name: "strata-control-0.1.75.1-linux-x86_64.tar.gz", URL: "y"},
		{Name: "strata-control-0.1.75.1-macos-arm64.tar.gz", URL: terminal, SHA256: strings.Repeat("b", 64)},
	}, "darwin/arm64")
	if !ok || asset.URL != terminal || asset.SHA256 != strings.Repeat("b", 64) {
		t.Fatalf("the newest Terminal build for the platform must win: %+v", asset)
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
