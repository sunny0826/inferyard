package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrataUpdateTargetsAndEvaluation(t *testing.T) {
	if got := normalizeCatalogFamilyID("strata"); got != "strata" {
		t.Fatalf("normalizeCatalogFamilyID(strata) = %q", got)
	}
	entry := registryEntry{
		path:   "/opt/strata/installation.json",
		engine: EngineAsset{Name: "Strata", Family: "strata", Version: "v0.2.25"},
	}
	targets := collectNodeUpstreamTargets(
		[]registryEntry{entry},
		map[string]string{"Strata": "v0.2.25"},
		"darwin/arm64",
	)
	if len(targets) != 1 || targets[0].family != "strata" || targets[0].distribution != "Niko1221" {
		t.Fatalf("remote Strata update target missing: %+v", targets)
	}

	updates := evaluateEngineUpdates(
		[]registryEntry{entry},
		map[string]string{"Strata": "v0.2.25"},
		EngineCheckOverview{},
		map[string]remoteEngineRelease{
			"strata": {
				Version: "v0.2.26", Distribution: "Niko1221",
				Assets: []remoteReleaseAsset{{Name: "strata-control-0.1.74-macos-arm64.tar.gz", URL: strataCatalogDownload + "strata-control-0.1.74-macos-arm64.tar.gz", SHA256: strings.Repeat("b", 64)}},
			},
		},
		"darwin/arm64",
		false,
		"12",
	)
	info := updates["Strata"]
	if !info.HasUpdate || info.Family != "strata" || info.LatestVersion != "v0.2.26" {
		t.Fatalf("Strata update was not evaluated: %+v", info)
	}
	if info.Action != EngineUpdateActionManaged || !strings.HasSuffix(info.DownloadURL, "strata-control-0.1.74-macos-arm64.tar.gz") || !isHex64(info.ArchiveSHA256) {
		t.Fatalf("Strata update must resolve to a managed Terminal upgrade: %+v", info)
	}
	// A newer tag whose release assets are unavailable must not reuse the installed archive for a one-click upgrade.
	bare := evaluateEngineUpdates(
		[]registryEntry{entry},
		map[string]string{"Strata": "v0.2.25"},
		EngineCheckOverview{},
		map[string]remoteEngineRelease{"strata": {Version: "v0.2.27", Distribution: "Niko1221"}},
		"darwin/arm64",
		false,
		"12",
	)["Strata"]
	if bare.HasUpdate && (bare.Action != EngineUpdateActionDrawer || isHex64(bare.ArchiveSHA256)) {
		t.Fatalf("tag without Terminal assets must fall back to a manual update: %+v", bare)
	}
}

func TestInitAndRegisterLocalEngineAcceptsStrata(t *testing.T) {
	svc := testService(t, assetTestExec)
	root := t.TempDir()
	_, apiErr := svc.InitAndRegisterLocalEngine(context.Background(), InitLocalEngineRequest{
		Family:     "strata",
		Executable: filepath.Join(root, "terminal", "0.1.74", "python", "bin", "python"),
		DataDir:    filepath.Join(root, "Strata-data"),
	})
	if apiErr == nil || apiErr.Code != "engine_init_invalid_response" {
		t.Fatalf("Strata registration did not reach the CLI boundary: %+v", apiErr)
	}
}

func TestScanStrataInstallationFindsPreparedConfig(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "Strata-data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(dataDir, "Compact.gguf")
	if err := os.WriteFile(model, []byte("gguf"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := writeStrataConfigFixture(
		t,
		filepath.Join(root, "install", "strata-qwen4-35b-a3b-compact.json"),
		"qwen4-35b-a3b-compact",
		[]string{"--model", model},
	)
	installation, err := json.Marshal(map[string]any{
		"family":            "strata",
		"working_directory": root,
		"data_dir":          dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	installationPath := filepath.Join(root, "installation.json")
	if err := os.WriteFile(installationPath, installation, 0o600); err != nil {
		t.Fatal(err)
	}

	entries, _ := scanPolystrataModelConfigs([]string{installationPath}, nil)
	canonicalConfig, err := canonical(config)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].path != canonicalConfig {
		t.Fatalf("prepared Strata config was not scanned: %+v", entries)
	}
	if entries[0].model.Format != "strata_pack" || !entries[0].model.Available {
		t.Fatalf("unexpected prepared Strata model: %+v", entries[0].model)
	}
}

func TestCompatibleStandaloneEngineAcceptsStrataPack(t *testing.T) {
	model := ModelAsset{
		Name: "qwen4-compact", Format: "strata_pack", Available: true,
	}
	if !CompatibleStandaloneEngine(model, EngineAsset{Family: "strata"}) {
		t.Fatal("Strata engine rejected its prepared strata_pack model")
	}
	if CompatibleStandaloneEngine(model, EngineAsset{Family: "llama-cpp"}) {
		t.Fatal("llama.cpp unexpectedly accepted a prepared Strata config")
	}
}
