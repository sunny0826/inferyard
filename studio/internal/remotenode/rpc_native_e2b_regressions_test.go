package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

func TestNativeE2BServiceArrayCommandReceiptBlocksDelete(t *testing.T) {
	h, _, peer := startNativeAgentForTest(t, "")
	engDir := filepath.Join(h.stateDir, "workspace", "engines", "llama-cpp-arr")
	if err := os.MkdirAll(engDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(engDir, "engine-prepare.json"), []byte(`{"family":"llama-cpp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	echoProc := startStandaloneEchoProc(t)
	svcDir := filepath.Join(h.stateDir, "services", "svc-arr")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rawRec, _ := json.Marshal(map[string]any{
		"service_id":  "svc-arr",
		"status":      "starting",
		"state":       "starting",
		"pid":         echoProc.pid,
		"start_ticks": echoProc.startTicks,
		"port":        echoProc.port,
		"engine_path": filepath.Join(engDir, "llama-server"),
		"command":     []string{filepath.Join(engDir, "llama-server"), "--port", fmt.Sprintf("%d", echoProc.port)},
	})
	if err := os.WriteFile(filepath.Join(svcDir, "receipt.json"), rawRec, 0o600); err != nil {
		t.Fatal(err)
	}

	var listRes struct {
		Services []ServiceRecord `json:"services"`
	}
	if err := peer.Call(context.Background(), remote.MethodServiceList, map[string]any{}, &listRes); err != nil {
		t.Fatalf("service.list: %v", err)
	}
	if len(listRes.Services) != 1 || listRes.Services[0].ServiceID != "svc-arr" {
		t.Fatalf("expected 1 service with array command, got %+v", listRes.Services)
	}

	var delRes map[string]any
	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodNodeAssetDelete, map[string]any{
		"kind": "engine", "target": engDir,
	}, &delRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "service_active" {
		t.Fatalf("expected service_active for array-command receipt, got %v", err)
	}
}

func TestNativeE2BWorkspaceCleanRefusesExternalSymlinkAlias(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory symlink test")
	}
	h, _, peer := startNativeAgentForTest(t, "")
	modelsDir := filepath.Join(h.stateDir, "workspace", "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(modelsDir, "keep.gguf")
	if err := os.WriteFile(realFile, []byte("GGUF"), 0o644); err != nil {
		t.Fatal(err)
	}
	aliasDir := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(modelsDir, aliasDir); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{
		"target": filepath.Join(aliasDir, "keep.gguf"),
	}, &out)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" || !strings.Contains(rpcErr.Message, "asset_delete_symlink_refused") {
		t.Fatalf("expected asset_delete_symlink_refused, got %v", err)
	}
	if _, statErr := os.Stat(realFile); statErr != nil {
		t.Fatalf("target file must remain intact after symlink alias refusal: %v", statErr)
	}
}

func TestNativeE2BUpgradeRetryCleanupOnlyAndSyncValidation(t *testing.T) {
	t.Setenv(downloadHelperEnv, "1")
	h, _, peer := startNativeAgentForTest(t, os.Args[0])
	enginesDir := filepath.Join(h.stateDir, "workspace", "engines")
	oldDir := filepath.Join(enginesDir, "llama-cpp-b100")
	newDir := filepath.Join(enginesDir, "llama-cpp-b200")
	for _, d := range []string{oldDir, newDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const srcURL = "https://github.com/ggml-org/llama.cpp/releases/download/b200/llama-b200.zip"
	const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	newBin := filepath.Join(newDir, "llama-server")
	if err := os.WriteFile(newBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPrep, _ := json.Marshal(map[string]any{"family": "llama-cpp"})
	newPrep, _ := json.Marshal(map[string]any{
		"family":     "llama-cpp",
		"source_url": srcURL,
		"sha256":     sha,
		"engine":     newBin,
	})
	if err := os.WriteFile(filepath.Join(oldDir, "engine-prepare.json"), oldPrep, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newDir, "engine-prepare.json"), newPrep, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Retry binary upgrade when new engine is already prepared -> cleanup_only succeeds.
	var rec DownloadRecord
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "upg-retry", "kind": "engine", "title": "llama-b200", "source": "github",
		"source_url": srcURL, "expected_sha256": sha, "family": "llama-cpp", "release_id": "b200",
		"upgrade": true, "replace_path": oldDir,
	}, &rec); err != nil {
		t.Fatalf("expected cleanup_only upgrade retry to succeed, got %v", err)
	}
	waitDownloadState(t, peer, "upg-retry", "done")
	if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected replaced engine %q deleted, err=%v", oldDir, err)
	}
	if _, err := os.Stat(newBin); err != nil {
		t.Fatalf("expected prepared engine binary preserved, err=%v", err)
	}

	// 2. Sync validation rejects README.md model blob and trailing-colon proxy without queueing.
	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "bad-readme", "kind": "model", "title": "readme", "source": "huggingface",
		"source_url": "https://huggingface.co/Qwen/Qwen3-8B-GGUF/blob/main/README.md",
	}, &rec)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for README.md blob, got %v", err)
	}
	err = peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "bad-proxy", "kind": "model", "title": "bad-proxy", "source": "huggingface",
		"source_url":   "https://huggingface.co/Qwen/Qwen3-8B-GGUF/blob/main/Qwen3-8B.gguf",
		"proxy_origin": "http://localhost:",
	}, &rec)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for trailing-colon proxy, got %v", err)
	}
	var listRes struct {
		Downloads []DownloadRecord `json:"downloads"`
	}
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadList, map[string]any{}, &listRes); err != nil {
		t.Fatalf("download.list: %v", err)
	}
	for _, d := range listRes.Downloads {
		if d.TaskID == "bad-readme" || d.TaskID == "bad-proxy" {
			t.Fatalf("invalid download request must not be queued: %+v", d)
		}
	}

	// 3. Windows trailing-dot/space output name validation + POSIX venv/bin/python3 parity.
	if validateSafeOutputNameForOS("model.", "windows") == nil {
		t.Fatal("expected Windows trailing-dot output name rejected")
	}
	if validateSafeOutputNameForOS("model ", "windows") == nil {
		t.Fatal("expected Windows trailing-space output name rejected")
	}
	if runtime.GOOS != "windows" {
		venvUnit := filepath.Join(t.TempDir(), "vllm-unit")
		if err := os.MkdirAll(filepath.Join(venvUnit, "venv", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(venvUnit, "installation.json"), []byte(`{"family":"vllm"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(venvUnit, "venv", "bin", "python3"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if rpcErr := validateManagedVenvTarget(venvUnit, "vllm"); rpcErr != nil {
			t.Fatalf("expected venv/bin/python3 accepted, got %v", rpcErr)
		}
	}
}

func TestNativeE2BLinuxCUDAResumePartNames(t *testing.T) {
	t.Setenv(downloadHelperEnv, "1")
	h, _, peer := startNativeAgentForTest(t, os.Args[0])
	cudaDir := filepath.Join(h.stateDir, "workspace", "engines", "llama-cpp-b12973")
	if err := os.MkdirAll(cudaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wheelPart := filepath.Join(cudaDir, "nvidia_cuda_runtime_cu12-12.8.90-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl.part")
	if err := os.WriteFile(wheelPart, []byte("partial-wheel"), 0o644); err != nil {
		t.Fatal(err)
	}

	var rec DownloadRecord
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "cuda-resume", "kind": "engine", "title": "llama-cuda", "source": "github",
		"source_url": upstreamLinuxCUDA128URL, "family": "llama-cpp", "release_id": "b12973",
		"resume": true,
	}, &rec); err != nil {
		t.Fatalf("expected Linux CUDA b12973 wheel .part resume allowed, got %v", err)
	}
	waitDownloadState(t, peer, "cuda-resume", "done")

	// Also verify against real repo Python helper when available.
	if repoPy := findRepoPython(t); repoPy != "" {
		names := resolveEnginePartNames(PythonRPCBridgeOptions{PythonExecutable: repoPy}, map[string]any{
			"source_url": upstreamLinuxCUDA128URL,
		})
		if _, ok := names["nvidia_cuda_runtime_cu12-12.8.90-py3-none-manylinux2014_x86_64.manylinux_2_17_x86_64.whl.part"]; !ok {
			t.Fatalf("real Python engine_part_names_from_params missing cudart wheel part: %+v", names)
		}
	}
}

func TestNativeE2BReconcilesStaleJobOnStartup(t *testing.T) {
	h := startPairedHubHarness(t)
	staleDir := filepath.Join(h.stateDir, "jobs", "job-crashed")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jobFile := filepath.Join(staleDir, "job.json")
	if err := os.WriteFile(jobFile, []byte(`{"job_id":"job-crashed","state":"running","status":"running"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	agent, err := NewAgent(AgentOptions{StateDir: h.stateDir, InitialBackoff: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	// NewAgent must NOT clobber active jobs before taking ownership in Run().
	preDoc, preErr := readExistingJSONMap(jobFile)
	if preErr != nil || preDoc["state"] != "running" {
		t.Fatalf("NewAgent must preserve job.json before Run takeover, got %+v err=%v", preDoc, preErr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- agent.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})
	waitHubEvent(t, h.events, remote.HubEventPeerConnected)
	rawPeer, ok := h.hub.Peer(h.nodeID)
	if !ok {
		t.Fatal("expected connected Control v2 peer")
	}
	peer := rawPeer.(remote.ControlV2Peer)

	var out map[string]any
	var rpcErr *remote.RPCError
	callErr := peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{
		"target": filepath.Join(h.stateDir, "workspace", "models", "missing.gguf"),
	}, &out)
	if !errors.As(callErr, &rpcErr) || rpcErr.Message != "asset_delete_not_found" {
		t.Fatalf("expected asset_delete_not_found (not phantom run_active), got %v", callErr)
	}
	if agent.bridge.IsRunning() {
		t.Fatal("reconciling stale jobs must not start PythonRPCBridge")
	}
	doc, readErr := readExistingJSONMap(jobFile)
	if readErr != nil || doc["state"] != "failed" {
		t.Fatalf("expected stale job reconciled to failed on disk, got %+v err=%v", doc, readErr)
	}

	// Direct-handoff pre-takeover: initializing a second NewAgent on the same stateDir
	// must NOT mutate a live running job owned by the active agent.
	activeDir := filepath.Join(h.stateDir, "jobs", "job-live-owner")
	if err := os.MkdirAll(activeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	liveFile := filepath.Join(activeDir, "job.json")
	if err := os.WriteFile(liveFile, []byte(`{"job_id":"job-live-owner","state":"running","status":"running"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAgent(AgentOptions{StateDir: h.stateDir}); err != nil {
		t.Fatalf("second NewAgent: %v", err)
	}
	callErr = peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{
		"target": filepath.Join(h.stateDir, "workspace", "models", "missing.gguf"),
	}, &out)
	if !errors.As(callErr, &rpcErr) || rpcErr.Code != "run_active" {
		t.Fatalf("expected run_active preserved after second NewAgent init, got %v", callErr)
	}
	liveDoc, liveErr := readExistingJSONMap(liveFile)
	if liveErr != nil || liveDoc["state"] != "running" {
		t.Fatalf("expected live job.json untouched by second NewAgent, got %+v err=%v", liveDoc, liveErr)
	}
}

func TestNativeE2BBridgeExitReconcilesStaleJobWithoutRestartingBridge(t *testing.T) {
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	h, agent, peer := startNativeAgentForTest(t, repoPy)

	// Start the real Python bridge via job.list.
	var jobsRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodJobList, map[string]any{}, &jobsRes); err != nil {
		t.Fatalf("job.list: %v", err)
	}
	if !agent.bridge.IsRunning() {
		t.Fatal("expected real Python bridge running after job.list")
	}

	// Simulate an active running job owned by the bridge, then kill ONLY the bridge process while Go agent stays online.
	jobDir := filepath.Join(h.stateDir, "jobs", "job-bridge-crash")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jobFile := filepath.Join(jobDir, "job.json")
	if err := os.WriteFile(jobFile, []byte(`{"job_id":"job-bridge-crash","state":"running","status":"running"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	agent.bridge.mu.Lock()
	proc := agent.bridge.proc
	agent.bridge.mu.Unlock()
	if proc == nil || proc.cmd == nil || proc.cmd.Process == nil {
		t.Fatal("expected live bridge subprocess handle")
	}
	if err := proc.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill bridge process: %v", err)
	}
	select {
	case <-proc.done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for killed bridge cleanup")
	}
	if agent.bridge.IsRunning() {
		t.Fatal("expected bridge stopped after subprocess exit")
	}

	// Native workspace.clean must immediately see the reconciled job without respawning bridge.
	var out map[string]any
	var rpcErr *remote.RPCError
	callErr := peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{
		"target": filepath.Join(h.stateDir, "workspace", "models", "missing.gguf"),
	}, &out)
	if !errors.As(callErr, &rpcErr) || rpcErr.Message != "asset_delete_not_found" {
		t.Fatalf("expected asset_delete_not_found after bridge exit, got %v", callErr)
	}
	if agent.bridge.IsRunning() {
		t.Fatal("workspace.clean after bridge exit must not respawn PythonRPCBridge")
	}
	doc, readErr := readExistingJSONMap(jobFile)
	if readErr != nil || doc["state"] != "failed" {
		t.Fatalf("expected crashed-bridge job reconciled to failed, got %+v err=%v", doc, readErr)
	}
}

func TestNativeE2BWorkspaceSetAndDownloadStartSerialized(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script test")
	}
	repoPy := findRepoPython(t)
	if repoPy == "" {
		t.Skip("repo python not found")
	}
	t.Setenv(downloadHelperEnv, "1")
	wrapper := filepath.Join(t.TempDir(), "py-wrap.sh")
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"-m\" ]; then\n  exec %q \"$@\"\nfi\nexec %q \"$@\"\n", repoPy, os.Args[0])
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	for iter := range 3 {
		h, _, peer := startNativeAgentForTest(t, wrapper)
		oldWS := filepath.Join(h.stateDir, "workspace")
		newWS := filepath.Join(t.TempDir(), fmt.Sprintf("ws-new-%d", iter))
		start := make(chan struct{})
		var (
			wsErr error
			dlErr error
			wg    sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			var res map[string]any
			wsErr = peer.Call(context.Background(), remote.MethodNodeWorkspaceSet, map[string]any{"path": newWS}, &res)
		}()
		go func() {
			defer wg.Done()
			<-start
			var rec DownloadRecord
			dlErr = peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
				"task_id": fmt.Sprintf("dl-race-%d", iter), "kind": "model", "title": "slow-cancel",
				"source":     "huggingface",
				"source_url": "https://huggingface.co/Qwen/Qwen3-8B-GGUF/blob/main/Qwen3-8B.gguf",
				"out_name":   "race-model",
			}, &rec)
		}()
		close(start)
		wg.Wait()

		if wsErr == nil && dlErr == nil {
			// If both succeeded, workspace.set must have committed BEFORE download.start planned its destination!
			waitArtifact := filepath.Join(newWS, "models", "race-model")
			oldArtifact := filepath.Join(oldWS, "models", "race-model")
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if isExistingDir(waitArtifact) || isExistingDir(oldArtifact) {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if isExistingDir(oldArtifact) {
				t.Fatalf("iter %d: workspace switched to new (%q) while download wrote to old (%q)", iter, newWS, oldArtifact)
			}
		}
		if dlErr == nil {
			var cancelled DownloadRecord
			_ = peer.Call(context.Background(), remote.MethodNodeDownloadCancel, map[string]any{
				"task_id": fmt.Sprintf("dl-race-%d", iter),
			}, &cancelled)
		}
	}
}
