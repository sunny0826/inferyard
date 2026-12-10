package core

import (
	"context"
	"inferyard/internal/engines"
	"inferyard/studio/internal/core/version"
	"inferyard/studio/internal/inferyard"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func writeStrataManagedInstall(t *testing.T, root string) (string, string) {
	t.Helper()
	outDir := filepath.Join(root, "engines", "strata-v0.2.26")
	terminal := filepath.Join(outDir, "terminal", "0.1.74")
	python := filepath.Join(terminal, "python", "bin", "python")
	mustWriteFile(t, python, []byte("#!/bin/sh\n"), 0o700)
	mustWriteFile(t, filepath.Join(terminal, "serve", "server.py"), []byte(""), 0o600)
	mustWriteJSON(t, filepath.Join(outDir, ".inferyard-runtime.json"), map[string]any{
		"definition": "strata-runtime.v1", "source": "https://example.invalid/strata-control-0.1.74-macos-arm64.tar.gz",
		"archive_sha256": strings.Repeat("c", 64), "feed": "https://example.invalid", "release_version": "v0.2.26", "terminal_version": "0.1.74",
	}, 0o600)
	instPath := writeTestInstallation(t, outDir, "strata", map[string]any{
		"executable": python, "runtime_roots": []string{terminal}, "environment": map[string]string{},
	})
	return instPath, outDir
}

func TestStrataManagedInstallIsRecognizedAndVersioned(t *testing.T) {
	_, root := isolatedHomeAndBase(t)
	instPath, outDir := writeStrataManagedInstall(t, root)
	if !hasStrataRuntimeReceipt(outDir) {
		t.Fatal("Strata runtime receipt not recognized")
	}
	if dir, ok := managedStrataInstallDir(instPath, instPath, filepath.Join(root, "engines"), nil); !ok || dir != outDir {
		t.Fatalf("managed Strata install dir = %q ok=%v", dir, ok)
	}
	if got := readInstallationVersion(instPath); got != "v0.2.26" {
		t.Fatalf("managed Strata version = %q, want release version from receipt", got)
	}
	external := filepath.Join(t.TempDir(), "strata-v0.2.25")
	mustMkdir(t, external)
	if got := strataInstalledVersion([]string{external}); got != "v0.2.25" {
		t.Fatalf("versioned Strata directory version = %q", got)
	}
}

func TestStrataPrepareArgsMirrorManagedInstall(t *testing.T) {
	req := &StrataSetupRequest{
		DisplayVersion: "v0.2.26", TerminalURL: "https://example.invalid/terminal.tar.gz",
		TerminalSHA256: strings.Repeat("a", 64), FeedURL: "https://example.invalid/feed",
	}
	args := strataPrepareArgs("/out", "/data", req, true, "http://127.0.0.1:7890")
	joined := strings.Join(args, " ")
	for _, want := range []string{"engine prepare-strata", "--out /out", "--data-dir /data", "--terminal https://example.invalid/terminal.tar.gz", "--expected-sha256", "--feed https://example.invalid/feed", "--release-version v0.2.26", "--resume", "--proxy-origin http://127.0.0.1:7890"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %v", want, args)
		}
	}
	if strings.Contains(joined, "--engine-only") || strings.Contains(joined, "prepare-polystrata") {
		t.Fatalf("Strata install must not reuse PolyStrata arguments: %v", args)
	}
}

func TestStrataManagedEngineDeleteInspectAndRun(t *testing.T) {
	svc := testService(t, assetTestExec)
	_, ws := isolatedHomeAndBase(t)
	instPath, outDir := writeStrataManagedInstall(t, ws)
	canonInst, err := canonical(instPath)
	must(t, err)
	configureTestService(svc, ws, "", instPath)
	svc.checkMu.Lock()
	svc.checks[canonInst] = engineCheckEntry{key: installationKey(canonInst), verified: true, result: EngineEligibility{State: EngineCheckEligible, Family: "strata"}}
	svc.checkNames = []engineCheckTarget{{name: "Strata", path: canonInst, key: installationKey(canonInst)}}
	svc.checkMu.Unlock()

	var eng EngineAsset
	for _, c := range svc.Registry().Engines {
		if c.Family == "strata" && strings.HasPrefix(c.Path, outDir) {
			eng = c
		}
	}
	if eng.Name == "" || !eng.Managed || eng.InstallMode != ManagedStrataInstallMode || eng.Version != "v0.2.26" || !eng.Deletable {
		t.Fatalf("managed Strata engine not exposed correctly: %+v", eng)
	}
	info, apiErr := svc.InspectDeleteAsset("engine", eng.Name)
	mustAPI(t, apiErr)
	if info.Scope != managedStrataScope || !sameFileOrPath(info.TargetPath, outDir) {
		t.Fatalf("unexpected delete inspection: %+v", info)
	}
	mustAPI(t, svc.DeleteManagedAssetVerified("engine", eng.Name, info.TargetPath, info.Fingerprint))
	wait(t, func() bool { return !svc.Registry().Refreshing })
	mustNotExist(t, outDir)
	if insts := svc.Settings().Settings.EngineInstallations; len(insts) != 0 {
		t.Fatalf("installation still registered after delete: %+v", insts)
	}
}

func TestManagedEngineDeleteTreatsDataDirInsideInstallAsDependency(t *testing.T) {
	installDir, other := t.TempDir(), t.TempDir()
	instPath := filepath.Join(other, "installation.json")
	mustWriteJSON(t, instPath, map[string]any{
		"executable": filepath.Join(other, "python", "bin", "python"), "working_directory": other,
		"runtime_roots": []string{other}, "data_dir": filepath.Join(installDir, "Strata-data"),
	}, 0o600)
	engines := []registryEntry{
		{path: instPath, installation: instPath, family: "polystrata"},
		{path: filepath.Join(installDir, "installation.json"), installation: filepath.Join(installDir, "installation.json")},
	}
	if !managedVenvHasExternalDependents(installDir, engines[1].path, engines) {
		t.Fatal("another installation whose data_dir lives inside the install dir must block deletion")
	}
}

func TestStrataCatalogIsManagedLikePolystrata(t *testing.T) {
	family, ok := DefaultEngineCatalog().FamilyByID("strata")
	if !ok || family.HomepageURL != "https://github.com/Niko1221/Strata" || family.ReleasesURL != "https://github.com/Niko1221/Strata/releases" ||
		family.Name != "Strata" || family.ModelFormat != "strata" || family.ExternalApp || !family.SupportsWizard {
		t.Fatalf("unexpected Strata family: ok=%v %+v", ok, family)
	}
	for _, platform := range []string{"darwin/arm64", "linux/amd64", "windows/amd64"} {
		builds := family.Releases[0].BuildsForPlatform(platform)
		if len(builds) != 1 || builds[0].AcquireMode != EngineAcquireManagedSetup {
			t.Fatalf("missing managed build for %s: %+v", platform, builds)
		}
		artifacts := builds[0].Artifacts
		if len(artifacts) != 2 || artifacts[0].Role != "engine" || artifacts[1].Role != "update_feed" ||
			artifacts[0].Bytes <= 0 || len(artifacts[0].SHA256) != 64 || !strings.HasPrefix(artifacts[0].URL, strataCatalogDownload) ||
			!strings.HasSuffix(artifacts[1].URL, "strata-feed.json") {
			t.Fatalf("invalid artifacts for %s: %+v", platform, artifacts)
		}
		if strings.Contains(strings.ToLower(builds[0].InstallCommand), "simplexai") || !strings.Contains(builds[0].InstallCommand, "prepare-strata") {
			t.Fatalf("install command must use managed Strata installer: %s", builds[0].InstallCommand)
		}
		if pinned, ok := strataTerminalArtifact(platform); !ok || pinned.SHA256 != artifacts[0].SHA256 {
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
	must(t, err)
	if path != "/repos/Niko1221/Strata/releases/latest" || rel.Family != "strata" || rel.Distribution != "Niko1221" || rel.Version != "v0.2.26" {
		t.Fatalf("unexpected release: path=%s release=%+v", path, rel)
	}
	terminal := "https://github.com/Niko1221/Strata/releases/download/v0.2.27/strata-control-0.1.75-macos-arm64.tar.gz"
	if action, _ := resolveEngineUpdateAction(EngineUpdateInfo{Family: "strata", HasUpdate: true, DownloadURL: terminal, ArchiveSHA256: strings.Repeat("a", 64)}, registryEntry{}, false, "darwin/arm64", false); action != EngineUpdateActionManaged {
		t.Fatalf("Strata update action = %s", action)
	}
	if action, _ := resolveEngineUpdateAction(EngineUpdateInfo{Family: "strata", HasUpdate: true, DownloadURL: terminal}, registryEntry{}, false, "darwin/arm64", false); action != EngineUpdateActionDrawer {
		t.Fatalf("Strata update without digest must fall back to drawer, got %s", action)
	}
	if strataFeedURL(terminal) != "https://github.com/Niko1221/Strata/releases/download/v0.2.27" {
		t.Fatalf("unexpected feed folder: %s", strataFeedURL(terminal))
	}
	asset, ok := matchStrataTerminalAsset([]remoteReleaseAsset{
		{Name: "Strata-0.2.27-macos-arm64.dmg", URL: "x"},
		{Name: "strata-control-0.1.75-macos-arm64.tar.gz", URL: terminal, SHA256: strings.Repeat("a", 64)},
		{Name: "strata-control-0.1.75.1-linux-x86_64.tar.gz", URL: "y"},
		{Name: "strata-control-0.1.75.1-macos-arm64.tar.gz", URL: terminal, SHA256: strings.Repeat("b", 64)},
	}, "darwin/arm64")
	if !ok || asset.URL != terminal || asset.SHA256 != strings.Repeat("b", 64) {
		t.Fatalf("the newest Terminal build for the platform must win: %+v", asset)
	}
}

func TestStrataDisplayAndEvidenceStaySeparateFromPolystrata(t *testing.T) {
	for _, tc := range []struct {
		name     string
		profile  ReportEngine
		wantKey  string
		wantDisp string
	}{
		{"strata-family", ReportEngine{Family: ptr("strata")}, "strata", "Strata"},
		{"strata-bin", ReportEngine{BinaryPath: ptr("/Users/test/.local/share/strata-v0.2.26/components/shapes/q4_lite/strata")}, "strata", "Strata"},
		{"poly-bin", ReportEngine{BinaryPath: ptr("/opt/PolyStrata/terminal/engine-poly/strata-poly")}, "polystrata", "PolyStrata"},
	} {
		if k, d := engineFromReportProfile(tc.profile); k != tc.wantKey || d != tc.wantDisp {
			t.Fatalf("%s: got %q/%q, want %q/%q", tc.name, k, d, tc.wantKey, tc.wantDisp)
		}
	}
	if installationFamilyDisplayName("strata") != "Strata" || installationFamilyDisplayName("polystrata") != "PolyStrata" {
		t.Fatal("unexpected installationFamilyDisplayName")
	}
}

func TestStrataUpdateTargetsAndEvaluation(t *testing.T) {
	if got := version.NormalizeCatalogFamilyID("strata"); got != "strata" {
		t.Fatalf("NormalizeCatalogFamilyID(strata) = %q", got)
	}
	entry := registryEntry{path: "/opt/strata/installation.json", engine: EngineAsset{Name: "Strata", Family: "strata", Version: "v0.2.25"}}
	if targets := collectNodeUpstreamTargets([]registryEntry{entry}, map[string]string{"Strata": "v0.2.25"}, "darwin/arm64"); len(targets) != 1 || targets[0].family != "strata" || targets[0].distribution != "Niko1221" {
		t.Fatalf("remote Strata update target missing: %+v", targets)
	}
	info := evaluateEngineUpdates(engineUpdateEvalInput{
		engines: []registryEntry{entry}, versionByName: map[string]string{"Strata": "v0.2.25"},
		remote: map[string]remoteEngineRelease{
			"strata": {Version: "v0.2.26", Distribution: "Niko1221", Assets: []remoteReleaseAsset{{Name: "strata-control-0.1.74-macos-arm64.tar.gz", URL: strataCatalogDownload + "strata-control-0.1.74-macos-arm64.tar.gz", SHA256: strings.Repeat("b", 64)}}},
		},
		platform: "darwin/arm64", defaultVLLMPyMinor: "12",
	})["Strata"]
	if !info.HasUpdate || info.Family != "strata" || info.LatestVersion != "v0.2.26" || info.Action != EngineUpdateActionManaged || !strings.HasSuffix(info.DownloadURL, "strata-control-0.1.74-macos-arm64.tar.gz") || !isHex64(info.ArchiveSHA256) {
		t.Fatalf("Strata update must resolve to managed Terminal upgrade: %+v", info)
	}
	bare := evaluateEngineUpdates(engineUpdateEvalInput{
		engines: []registryEntry{entry}, versionByName: map[string]string{"Strata": "v0.2.25"},
		remote:   map[string]remoteEngineRelease{"strata": {Version: "v0.2.27", Distribution: "Niko1221"}},
		platform: "darwin/arm64", defaultVLLMPyMinor: "12",
	})["Strata"]
	if bare.HasUpdate && (bare.Action != EngineUpdateActionDrawer || isHex64(bare.ArchiveSHA256)) {
		t.Fatalf("tag without Terminal assets must fall back to manual update: %+v", bare)
	}
}

func TestInitAndRegisterLocalEngineAcceptsStrata(t *testing.T) {
	svc, root := testService(t, assetTestExec), t.TempDir()
	exePath := filepath.Join(root, "terminal", "0.1.74", "python", "bin", "python")
	dataDir := filepath.Join(root, "Strata-data")
	var captured engines.InitInstallationOptions
	t.Cleanup(SetTestInitEngineInstallation(func(_ context.Context, opts engines.InitInstallationOptions) (*engines.InitInstallationExecution, error) {
		captured = opts
		return &engines.InitInstallationExecution{
			ExitCode: 0, Status: "prepared", Completeness: "complete", Limitations: []string{}, Details: map[string]any{},
		}, nil
	}))
	_, apiErr := svc.InitAndRegisterLocalEngine(context.Background(), InitLocalEngineRequest{
		Family: "strata", Executable: exePath, DataDir: dataDir,
	})
	if apiErr == nil || apiErr.Code != "engine_init_invalid_response" || captured.Family != "strata" || captured.Executable != exePath || captured.DataDir != dataDir {
		t.Fatalf("Strata registration did not reach init boundary cleanly: err=%+v captured=%+v", apiErr, captured)
	}
}

func TestScanStrataInstallationFindsPreparedConfig(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "Strata-data")
	model := filepath.Join(dataDir, "Compact.gguf")
	mustWriteFile(t, model, []byte("gguf"), 0o600)
	config := writeStrataConfigFixture(t, filepath.Join(root, "install", "strata-qwen4-35b-a3b-compact.json"), "qwen4-35b-a3b-compact", []string{"--model", model})
	instPath := filepath.Join(root, "installation.json")
	mustWriteJSON(t, instPath, map[string]any{"family": "strata", "working_directory": root, "data_dir": dataDir}, 0o600)
	entries, _ := scanPolystrataModelConfigs([]string{instPath}, nil)
	canonCfg, err := canonical(config)
	must(t, err)
	if len(entries) != 1 || entries[0].path != canonCfg || entries[0].model.Format != "strata_pack" || !entries[0].model.Available {
		t.Fatalf("prepared Strata config not scanned properly: %+v", entries)
	}
}

func TestCompatibleStandaloneEngineAcceptsStrataPack(t *testing.T) {
	model := ModelAsset{Name: "qwen4-compact", Format: "strata_pack", Available: true}
	if !CompatibleStandaloneEngine(model, EngineAsset{Family: "strata"}) || CompatibleStandaloneEngine(model, EngineAsset{Family: "llama-cpp"}) {
		t.Fatal("unexpected strata_pack standalone engine compatibility")
	}
}

func TestStartupFromDescriptionPreservesStrataModelKind(t *testing.T) {
	workspace := "/workspace"
	startup := startupFromDescription(inferyard.CandidateDescription{
		Definition: "local-engine-description.v2", Family: inferyard.PolystrataFamily,
		Launch: inferyard.CandidateLaunch{Kind: "direct_process", Argv: []string{"/strata/python", "/strata/server.py"}, WorkingDirectory: &workspace, Environment: map[string]string{}},
		Assets: inferyard.CandidateAssets{Model: inferyard.CandidateModelAsset{Path: "/models/Qwen4.strata", Kind: "strata"}},
	})
	if startup.ModelKind != "strata" || startup.ModelPath != "/models/Qwen4.strata" {
		t.Fatalf("strata model was not preserved: %+v", startup)
	}
}
