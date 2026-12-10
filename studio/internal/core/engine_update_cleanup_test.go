package core

import (
	"context"
	"inferyard/internal/engines"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/remote"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUpdateEngineCleansReplacedManagedBinaryDirAndPreservesActiveOrExternal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows binary update requires catalog runtime profile")
	}
	const prismURL = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-prism-b12232-bin-macos-arm64.tar.gz"
	const oldPrepJSON = `{"source_url":"https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b10743-adfffbe/llama-prism-b10743-bin-macos-arm64.tar.gz"}`

	srv := newMockReleaseAPIServer(t, map[string]any{
		"/repos/PrismML-Eng/llama.cpp/releases/latest": map[string]any{
			"tag_name": "prism-b12232-f702476", "html_url": "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12232-f702476",
			"assets": []map[string]any{{"name": "llama-prism-b12232-bin-macos-arm64.tar.gz", "browser_download_url": prismURL, "size": 1024}},
		},
	})
	t.Cleanup(SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return &engines.CheckExecution{
			ExitCode: inferyard.ExitComplete, Status: "checked", Completeness: "complete", Limitations: []string{},
			Details: map[string]any{
				"eligible": true, "reason": nil, "reported_version": "12232", "expected_release": "prism-b12232-f702476",
				"modes": map[string]any{"cpu": true, "metal": true}, "mode": nil,
			},
		}, nil
	}))
	mockExec := func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		if len(args) >= 2 && args[0] == "engine" && args[1] == "prepare" {
			newBin := filepath.Join(argValue(args, "--out"), "llama-server")
			mustWriteFile(t, newBin, []byte("#!/bin/sh\n"), 0o755)
			return cliJSONExec(inferyard.ExitComplete, "engine prepare", "complete", "complete", nil, map[string]any{"engine": newBin, "bytes": 1024, "sha256": strings.Repeat("b", 64)}), nil
		}
		return assetTestExec(context.Background(), "", args...)
	}
	newUpdateSvc := func(wsDir string, extraRoots []string) *Service {
		t.Helper()
		cliPath := filepath.Join(t.TempDir(), "inferyard")
		mustWriteFile(t, cliPath, []byte("#!/bin/sh\n"), 0o755)
		svc := newTestService(t, Options{
			Execute: mockExec,
			EngineUpdate: EngineUpdateOptions{
				HTTPClient: srv.Client(), GitHubAPIBase: srv.URL, CachePath: filepath.Join(t.TempDir(), "update-cache.json"),
				Platform: "darwin/arm64", AllowInsecureHTTP: true,
			},
		})
		if len(extraRoots) > 0 {
			svc.setRegistryRoots(func(ws string) []string { return append([]string{filepath.Join(ws, "engines")}, extraRoots...) })
		}
		configureTestService(svc, wsDir, cliPath)
		return svc
	}
	seedOldBin := func(dir string) string {
		bin := filepath.Join(dir, "llama-server")
		mustWriteFile(t, bin, []byte("#!/bin/sh\n"), 0o755)
		mustWriteFile(t, filepath.Join(dir, "engine-prepare.json"), []byte(oldPrepJSON), 0o600)
		return bin
	}

	ws1 := t.TempDir()
	oldDir := filepath.Join(ws1, "engines", "llama-cpp-prism-b10743")
	oldBin := seedOldBin(oldDir)
	svc1 := newUpdateSvc(ws1, nil)
	canonOldBin, _ := canonical(oldBin)
	oldEngName := svc1.Registry().Engines[0].Name
	svc1.checkMu.Lock()
	svc1.checks[canonOldBin] = engineCheckEntry{key: "old", verified: true, result: EngineEligibility{State: EngineCheckEligible, Family: "llama-cpp", Release: "prism-b10743-adfffbe"}}
	svc1.checkMu.Unlock()
	_, apiErr := svc1.CheckEngineUpdates(context.Background())
	mustAPI(t, apiErr)
	task1, apiErr := svc1.UpdateEngine(oldEngName)
	mustAPI(t, apiErr)
	if task1.OutName != "llama-cpp-prism-b12232-f702476" {
		t.Fatalf("OutName = %q, want llama-cpp-prism-b12232-f702476", task1.OutName)
	}
	done1 := waitDownloadState(t, svc1, func(d DownloadTask) bool { return d.State == "done" || d.State == "failed" })
	if done1.State != "done" {
		t.Fatalf("update download failed: %+v", done1)
	}
	mustNotExist(t, oldDir)
	svc1.checkMu.Lock()
	_, oldCheckStillCached := svc1.checks[canonOldBin]
	svc1.checkMu.Unlock()
	if oldCheckStillCached {
		t.Fatal("expected old engine check cache entry removed after cleanup")
	}
	if receipt, ok := readManagedEngineReceipt(task1.OutDir); !ok || receipt.Version != "prism-b12232-f702476" || receipt.Family != "llama-cpp" {
		t.Fatalf("unexpected new binary receipt: ok=%v receipt=%+v", ok, receipt)
	}

	ws2 := t.TempDir()
	activeOldDir := filepath.Join(ws2, "engines", "llama-cpp-prism-b10743")
	activeOldBin := seedOldBin(activeOldDir)
	svc2 := newUpdateSvc(ws2, nil)
	activeName := svc2.Registry().Engines[0].Name
	_, apiErr = svc2.CheckEngineUpdates(context.Background())
	mustAPI(t, apiErr)
	addTestRunningService(t, svc2, "svc-active", &engineEntry{cmd: &exec.Cmd{Path: activeOldBin}, state: EngineState{State: "running", EngineName: activeName, Executable: activeOldBin}})
	_, apiErr = svc2.UpdateEngine(activeName)
	mustAPI(t, apiErr)
	waitDownloadState(t, svc2, func(d DownloadTask) bool { return d.State == "done" })
	mustExist(t, activeOldDir)

	ws3, extRoot := t.TempDir(), t.TempDir()
	extOldDir := filepath.Join(extRoot, "llama-prism-ext")
	seedOldBin(extOldDir)
	svc3 := newUpdateSvc(ws3, []string{extRoot})
	extName := svc3.Registry().Engines[0].Name
	_, apiErr = svc3.CheckEngineUpdates(context.Background())
	mustAPI(t, apiErr)
	_, apiErr = svc3.UpdateEngine(extName)
	mustAPI(t, apiErr)
	waitDownloadState(t, svc3, func(d DownloadTask) bool { return d.State == "done" })
	mustExist(t, extOldDir)
}

func TestUpdateEngineVenvInUseGuardAndExecution(t *testing.T) {
	dir := t.TempDir()
	mlxInst, pyPath, siteDir := setupVenvEngineFixture(t, filepath.Join(dir, "mlx-venv"), "mlx-lm", "mlx-lm", "mlx_lm-0.31.0.dist-info", "0.31.0")
	var gotSpec string
	doneCh := make(chan struct{})
	svc := newTestService(t, Options{
		SettingsPath: filepath.Join(dir, "settings.json"),
		EngineUpdate: EngineUpdateOptions{
			Platform: "darwin/arm64",
			ExecUpgrade: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
				gotSpec = args[len(args)-1]
				mustWriteFile(t, filepath.Join(siteDir, "METADATA"), []byte("Name: mlx-lm\nVersion: 0.32.2\n"), 0o644)
				close(doneCh)
				return inferyard.Execution{ExitCode: 0}, nil
			},
		},
	})
	configureTestService(svc, "", "", mlxInst)
	reg := svc.Registry()
	if len(reg.Engines) != 1 {
		t.Fatalf("expected 1 registered engine, got %d", len(reg.Engines))
	}
	engName := reg.Engines[0].Name

	svc.mu.Lock()
	svc.engine = &engineEntry{cmd: &exec.Cmd{Path: pyPath}, state: EngineState{State: "running", Executable: filepath.Base(pyPath)}}
	svc.mu.Unlock()
	if _, err := svc.UpdateEngine(engName); err == nil || err.Code != "engine_in_use" {
		t.Fatalf("expected engine_in_use for legacy candidate engine, got %+v", err)
	}
	svc.mu.Lock()
	svc.engine = nil
	svc.services["svc-mlx"] = &engineEntry{cmd: &exec.Cmd{Path: pyPath}, state: EngineState{State: "running", EngineName: engName, Executable: filepath.Base(pyPath)}}
	svc.mu.Unlock()
	if _, err := svc.UpdateEngine(engName); err == nil || err.Code != "engine_in_use" {
		t.Fatalf("expected engine_in_use for active service, got %+v", err)
	}
	svc.mu.Lock()
	delete(svc.services, "svc-mlx")
	svc.mu.Unlock()

	task, apiErr := svc.UpdateEngine(engName)
	if apiErr != nil || task.Kind != "engine_update" || task.State != "downloading" {
		t.Fatalf("unexpected task: %+v err=%+v", task, apiErr)
	}
	waitChan(t, doneCh, "timed out waiting for venv upgrade execution")
	if gotSpec != "mlx-lm==0.32.2" {
		t.Fatalf("expected pip spec mlx-lm==0.32.2, got %q", gotSpec)
	}
	waitDownloadState(t, svc, func(d DownloadTask) bool { return d.State == "done" })
	if updates := svc.EngineUpdates(); updates[engName].HasUpdate {
		t.Fatalf("expected mlx-lm up to date after upgrade, got %+v", updates[engName])
	}
}

func TestMatchingCatalogReleaseIDFiltersByPlatform(t *testing.T) {
	fam, ok := DefaultEngineCatalog().FamilyByID("llama-cpp")
	if !ok {
		t.Fatal("expected llama-cpp family")
	}
	for _, tc := range []struct{ ver, platform, want string }{
		{"prism-b12232-f702476", "darwin/arm64", "llama-cpp-prism-b12232"},
		{"prism-b12232-f702476", "windows/amd64", ""},
		{"prism-b10743-adfffbe", "windows/amd64", "llama-cpp-prism-b10743"},
	} {
		if got := matchingCatalogReleaseID(fam, tc.ver, tc.platform); got != tc.want {
			t.Fatalf("matchingCatalogReleaseID(%q, %q) = %q, want %q", tc.ver, tc.platform, got, tc.want)
		}
	}
}

func TestWindowsNodePrismUpstreamReleaseLeavesCatalogReleaseIDEmptyWhenUnbundled(t *testing.T) {
	srv := newMockReleaseAPIServer(t, map[string]any{
		"/repos/PrismML-Eng/llama.cpp/releases/latest": map[string]any{
			"tag_name": "prism-b12232-f702476", "html_url": "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12232-f702476",
			"assets": []map[string]any{{"name": "llama-prism-b12232-f702476-bin-win-cpu-x64.zip", "browser_download_url": "https://example.invalid/dl/llama-prism-b12232-f702476-bin-win-cpu-x64.zip", "size": 19000000}},
		},
	})
	svc, _, _, _ := newTestNodeEnv(t, "node-win", "windows/amd64", func(p *mockNodePeer) {
		p.responses[remote.MethodNodeAssetsScan] = nodeScanPayload(nil, []map[string]any{{
			"path":   `C:\Users\tester\.inferyard\node\workspace\engines\llama-cpp-prism-b10743-cpu\engine\llama-server.exe`,
			"family": "llama-cpp", "version": "prism-b10743-adfffbe", "distribution": "prism-b10743-adfffbe-cpu",
			"install_mode": "binary", "managed": true, "deletable": true, "modified_ns": 100,
		}})
	})
	waitForRemoteNodeState(t, svc, "node-win", func(s NodeSnapshot) bool {
		return s.AssetsSnapshot.Parsed != nil && len(s.AssetsSnapshot.Parsed.Engines) == 1
	})
	svc.engineUpdater.opts.GitHubAPIBase, svc.engineUpdater.opts.AllowInsecureHTTP = srv.URL, true

	status, apiErr := svc.CheckNodeEngineUpdates(context.Background(), "node-win")
	if apiErr != nil || len(status.Updates) == 0 {
		t.Fatalf("CheckNodeEngineUpdates = %+v err=%+v", status, apiErr)
	}
	for _, info := range status.Updates {
		if !info.HasUpdate || info.ReleaseID != "" || info.Action != EngineUpdateActionDrawer || info.ReleaseURL != "https://github.com/PrismML-Eng/llama.cpp/releases/tag/prism-b12232-f702476" {
			t.Fatalf("unexpected Windows unbundled prism update info: %+v", info)
		}
	}
}
