package core

import (
	"bytes"
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestPolystrataManagedCoexistingVersionsDeletableAndUpgradeAutoCleansOld(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	dataDir := filepath.Join(ws, "models", "polystrata-data")
	packDir := filepath.Join(dataDir, "packs", "q2_0")
	shard1 := filepath.Join(dataDir, "models", "Q2_0", "Qwen3.8-00001-of-00002.gguf")
	shard2 := filepath.Join(dataDir, "models", "Q2_0", "Qwen3.8-00002-of-00002.gguf")
	extraGGUF := filepath.Join(dataDir, "models", "gemma4-Q4_K_M", "gemma4.gguf")
	mustMkdir(t, ws, packDir)
	mustWriteFile(t, filepath.Join(packDir, "dense.bin"), bytes.Repeat([]byte("d"), 256), 0o600)
	mustWriteFile(t, shard1, bytes.Repeat([]byte("1"), 1024), 0o600)
	mustWriteFile(t, shard2, bytes.Repeat([]byte("2"), 1024), 0o600)
	mustWriteFile(t, extraGGUF, bytes.Repeat([]byte("g"), 512), 0o600)

	const poly6URL = "https://github.com/simplexai-labs/PolyStrata/archive/refs/tags/v0.2.20-poly.6.tar.gz"
	const poly6SHA = "9fd665c72c5be294b71fbddd80c039cda65df74df1665021febaf4bb8951c330"
	poly5Dir := filepath.Join(ws, "engines", "polystrata-v0.2.20-poly.5")
	poly6Dir := filepath.Join(ws, "engines", "polystrata-v0.2.20-poly.6")
	poly5Inst := setupPolystrataV0220InstallFixture(t, poly5Dir, dataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
	poly6Inst := setupPolystrataV0220InstallFixture(t, poly6Dir, dataDir, "0.2.20", poly6URL, poly6SHA)

	writeFullCfg := func(path, exeDir string) {
		mustWriteJSON(t, path, map[string]any{
			"exe": filepath.Join(exeDir, "engine", "build-metal", "strata"), "cwd": filepath.Join(exeDir, "engine"),
			"model_name": "qwen3.8-flash-next-q2_0", "log": filepath.Join(exeDir, "terminal", "strata-q2_0.log"),
			"args": []string{
				"--pack", packDir, "--native", shard1, "--ple-gguf", shard2,
				"--expert-profile", filepath.Join(exeDir, "terminal", "data", "expert-profile.bin"), "--max-context", "32768", "--vision",
			},
			"vision": map[string]any{"exe": filepath.Join(exeDir, "engine", "build-vision", "bin", "strata-vision"), "model": shard1},
		}, 0o600)
	}
	writeFullCfg(filepath.Join(poly5Dir, "terminal", "strata-q2_0.json"), poly5Dir)
	writeFullCfg(filepath.Join(poly6Dir, "terminal", "strata-q2_0.json"), poly6Dir)
	sharedCfg := filepath.Join(dataDir, "strata-q2_0.json")
	writeFullCfg(sharedCfg, poly5Dir)

	s := testService(t, assetTestExec)
	configureTestService(s, ws, "", poly5Inst, poly6Inst)
	var poly5Name string
	for _, eng := range s.Registry().Engines {
		if !eng.Deletable {
			t.Fatalf("expected coexisting managed PolyStrata %q to be Deletable, got %+v", eng.Name, eng)
		}
		if eng.Path == poly5Inst {
			poly5Name = eng.Name
		}
	}
	if poly5Name == "" {
		t.Fatalf("missing poly.5 in registry: %+v", s.Registry().Engines)
	}
	delInfo, apiErr := s.InspectDeleteAsset("engine", poly5Name)
	mustAPI(t, apiErr)
	mustAPI(t, s.DeleteManagedAssetVerified("engine", poly5Name, delInfo.TargetPath, delInfo.Fingerprint))
	mustNotExist(t, poly5Dir)
	mustExist(t, sharedCfg)

	_ = os.RemoveAll(poly6Dir)
	poly5Inst = setupPolystrataV0220InstallFixture(t, poly5Dir, dataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
	writeStrataConfigFixture(t, filepath.Join(dataDir, "strata-gemma4.json"), "gemma4-q4_k_m", []string{"--model", extraGGUF, "--max-context", "16384"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/repos/simplexai-labs/PolyStrata/releases/latest" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v0.2.20-poly.6", "html_url": "https://github.com/simplexai-labs/PolyStrata/releases/tag/v0.2.20-poly.6",
				"assets": []map[string]any{{
					"name": "strata-poly-macos-arm64-abcdef0123456789.tar.gz", "size": 1441687,
					"digest":               "sha256:8d71039a152699770d402d32f94925a0b9e00d50479c92689f3ed8d9ff5505b5",
					"browser_download_url": "https://github.com/simplexai-labs/PolyStrata/releases/download/v0.2.20-poly.6/strata-poly-macos-arm64-abcdef0123456789.tar.gz",
				}},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	var attempts atomic.Int32
	upSvc := newTestService(t, Options{
		SettingsPath: filepath.Join(base, "up-settings.json"), HostStatePath: filepath.Join(base, "up-host.json"),
		Execute: func(ctx context.Context, bin string, args ...string) (inferyard.Execution, error) {
			if len(args) >= 2 && args[0] == "engine" && args[1] == "check" {
				return mockEngineCheckExec("polystrata", nil), nil
			}
			return assetTestExec(ctx, bin, args...)
		},
		ExecStream: func(_ context.Context, _ func(string), _ string, args ...string) (inferyard.Execution, error) {
			if !slices.Contains(args, "--engine-only") || !slices.Contains(args, "--prebuilt-source") || !slices.Contains(args, "--prebuilt-expected-sha256") {
				t.Errorf("expected pure-engine upgrade args, got %v", args)
			}
			if slices.Contains(args, "--family") || slices.Contains(args, "--model") {
				t.Errorf("pure-engine upgrade must not pass model flags, got %v", args)
			}
			if attempts.Add(1) == 1 {
				return inferyard.Execution{ExitCode: 2, Stdout: []byte(`{"command":"engine prepare-polystrata","status":"failed"}`)}, nil
			}
			outDir := argValue(args, "--out")
			newInst := setupPolystrataV0220InstallFixture(t, outDir, dataDir, "0.2.20", poly6URL, poly6SHA)
			return cliJSONExec(0, "engine prepare-polystrata", "complete", "complete", nil, map[string]any{
				"installation_path": newInst, "engine_only": true, "log_path": filepath.Join(outDir, ".inferyard-setup.log"),
			}), nil
		},
		EngineUpdate: EngineUpdateOptions{
			HTTPClient: srv.Client(), GitHubAPIBase: srv.URL,
			CachePath: filepath.Join(base, "up-cache.json"), CacheTTL: 6 * time.Hour,
			Platform: "darwin/arm64", AllowInsecureHTTP: true,
		},
	})
	configureTestService(upSvc, ws, os.Args[0], poly5Inst)

	_, apiErr = upSvc.CheckEngineUpdates(context.Background())
	mustAPI(t, apiErr)
	firstTask, apiErr := upSvc.UpdateEngine("PolyStrata · v0.2.20-poly.5")
	mustAPI(t, apiErr)
	failed := waitDownloadState(t, upSvc, func(d DownloadTask) bool { return d.TaskId == firstTask.TaskId && d.State == "failed" })
	if failed.LogPath != nil {
		t.Fatalf("failed setup without log file on disk must clear LogPath, got %q", *failed.LogPath)
	}
	mustExist(t, poly5Dir)

	retriedTask, apiErr := upSvc.RetryDownload(firstTask.TaskId)
	mustAPI(t, apiErr)
	done := waitDownloadState(t, upSvc, func(d DownloadTask) bool {
		return d.TaskId == retriedTask.TaskId && (d.State == "done" || d.State == "failed")
	})
	if done.State != "done" {
		t.Fatalf("retried upgrade unexpectedly failed: %+v", done.Error)
	}
	mustNotExist(t, poly5Dir)
	if engines := upSvc.Registry().Engines; len(engines) != 1 || engines[0].Name != "PolyStrata · v0.2.20-poly.6" || !engines[0].Deletable {
		t.Fatalf("expected single deletable PolyStrata · v0.2.20-poly.6 after upgrade, got %+v", engines)
	}
	mustExist(t, filepath.Join(dataDir, "strata-q2_0.json"))
	mustExist(t, filepath.Join(dataDir, "strata-gemma4.json"))

	extDataDir := filepath.Join(base, "custom-ps-data")
	mustMkdir(t, extDataDir)
	oldCustomDir := filepath.Join(ws, "engines", "polystrata-custom-old")
	oldCustomInst := setupPolystrataV0220InstallFixture(t, oldCustomDir, extDataDir, "0.2.20", polystrataDefaultSourceURL, polystrataDefaultSourceSHA256)
	upSvc.settingsMu.Lock()
	upSvc.settings.EngineInstallations = append(upSvc.settings.EngineInstallations, oldCustomInst)
	upSvc.settingsMu.Unlock()

	replacedCustom := &replacedEngineTarget{
		name: "PolyStrata · v0.2.20-poly.5", dir: oldCustomDir,
		entry: registryEntry{path: oldCustomInst, rawPath: oldCustomInst, installation: oldCustomInst, family: "polystrata"},
	}
	newPoly6Inst := filepath.Join(ws, "engines", "polystrata-v0.2.20-poly.6", "installation.json")
	upSvc.mu.Lock()
	upSvc.orphan = &orphanEngine{state: EngineState{State: "orphaned"}}
	upSvc.mu.Unlock()
	upSvc.cleanupReplacedManagedPolystrataEngine(replacedCustom, newPoly6Inst)
	mustExist(t, oldCustomDir)
	upSvc.mu.Lock()
	upSvc.orphan = nil
	upSvc.mu.Unlock()
	upSvc.cleanupReplacedManagedPolystrataEngine(replacedCustom, newPoly6Inst)
	mustNotExist(t, oldCustomDir)
}

func TestDownloadOutputLockedAllowsReuseAfterFailedTaskAndUpgradeAvoidsOutputExists(t *testing.T) {
	_, base := isolatedHomeAndBase(t)
	ws := filepath.Join(base, "ws")
	enginesRoot := filepath.Join(ws, "engines")
	mustMkdir(t, enginesRoot)

	s := testService(t, assetTestExec)
	s.mu.Lock()
	s.settings.WorkspaceRoot = &ws
	failedOutDir := filepath.Join(enginesRoot, "polystrata-v0.2.20-poly.9")
	if resolved, err := Resolve(enginesRoot, "polystrata-v0.2.20-poly.9"); err == nil {
		failedOutDir = resolved
	}
	s.downloads = append(s.downloads, &downloadEntry{
		Task: DownloadTask{Kind: "polystrata", State: "failed", OutName: "polystrata-v0.2.20-poly.9", OutDir: failedOutDir},
	})
	name, dir, apiErr := s.downloadOutputLocked(enginesRoot, "polystrata-v0.2.20-poly.9", "polystrata")
	s.mu.Unlock()
	if apiErr != nil || name != "polystrata-v0.2.20-poly.9" || dir != failedOutDir {
		t.Fatalf("failed task without dir on disk must not block reuse: name=%q dir=%q err=%+v", name, dir, apiErr)
	}

	mustMkdir(t, failedOutDir)
	s.mu.Lock()
	_, _, conflictErr := s.downloadOutputLocked(enginesRoot, "polystrata-v0.2.20-poly.9", "polystrata")
	autoName, autoDir, autoErr := s.downloadOutputLocked(enginesRoot, "", "polystrata-v0.2.20-poly.9")
	s.mu.Unlock()
	if conflictErr == nil || conflictErr.Code != "conflict" || conflictErr.Details["reason"] != "output_exists" || conflictErr.Details["out_dir"] != failedOutDir {
		t.Fatalf("expected output_exists conflict for explicit existing dir, got %+v", conflictErr)
	}
	if autoErr != nil || autoName != "polystrata-v0.2.20-poly.9-2" || filepath.Base(autoDir) != "polystrata-v0.2.20-poly.9-2" {
		t.Fatalf("expected auto preferred base to suffix cleanly, got name=%q dir=%q err=%+v", autoName, autoDir, autoErr)
	}

	s.mu.Lock()
	s.downloads = append(s.downloads, &downloadEntry{
		Task: DownloadTask{Kind: "polystrata", State: "downloading", OutName: autoName, OutDir: autoDir},
	})
	_, _, activeConflict := s.downloadOutputLocked(enginesRoot, autoName, "polystrata")
	nextName, _, nextErr := s.downloadOutputLocked(enginesRoot, "", "polystrata-v0.2.20-poly.9")
	s.mu.Unlock()
	if activeConflict == nil || activeConflict.Details["reason"] != "output_exists" {
		t.Fatalf("active download must still block explicit outName, got %+v", activeConflict)
	}
	if nextErr != nil || nextName != "polystrata-v0.2.20-poly.9-3" {
		t.Fatalf("expected auto base to skip active download dir, got name=%q err=%+v", nextName, nextErr)
	}
}
