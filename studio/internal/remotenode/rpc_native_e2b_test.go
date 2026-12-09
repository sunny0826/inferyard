package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"inferyard/studio/internal/remote"
)

const downloadHelperEnv = "INFERYARD_REMOTENODE_DOWNLOAD_HELPER"

func runDownloadWorkerHelperProcess() {
	if len(os.Args) != 5 || os.Args[1] != "-P" || os.Args[2] != "-u" || os.Args[3] != "-c" || os.Args[4] != downloadWorkerCode {
		os.Exit(7)
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(8)
	}
	var req struct {
		Params      map[string]any `json:"params"`
		Destination string         `json:"destination"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		os.Exit(9)
	}
	_ = os.MkdirAll(req.Destination, 0o755)
	_ = os.WriteFile(filepath.Join(req.Destination, "artifact.part"), []byte("partial"), 0o644)

	emit := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(os.Stdout, "%s%s\n", downloadWorkerFramePrefix, string(b))
	}
	title, _ := req.Params["title"].(string)
	emit(map[string]any{
		"event": "transfer.progress", "stage": "downloading",
		"downloaded_bytes": 512, "total_bytes": 1024, "bytes_per_second": 256.0,
	})
	switch title {
	case "slow-cancel":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "bad-checksum":
		emit(map[string]any{"error": map[string]any{"code": "checksum_mismatch", "message": "checksum_mismatch"}})
		os.Exit(0)
	default:
		_ = os.WriteFile(filepath.Join(req.Destination, "model.gguf"), []byte("GGUF"), 0o644)
		emit(map[string]any{"result": map[string]any{"bytes": 1024}})
		os.Exit(0)
	}
}

func TestNativeAssetDeleteAndWorkspaceCleanWithoutBridge(t *testing.T) {
	h, agent, peer := startNativeAgentForTest(t, "")
	ws := filepath.Join(h.stateDir, "workspace")
	modelsDir := filepath.Join(ws, "models")
	enginesDir := filepath.Join(ws, "engines")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(enginesDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Delete managed model unit promoted via source.json.
	packDir := filepath.Join(modelsDir, "pack-a")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ggufPath := filepath.Join(packDir, "demo.gguf")
	if err := os.WriteFile(ggufPath, []byte("GGUF1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packDir, "source.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var delRes map[string]any
	if err := peer.Call(context.Background(), remote.MethodNodeAssetDelete, map[string]any{
		"kind": "model", "target": ggufPath,
	}, &delRes); err != nil {
		t.Fatalf("node.asset.delete managed model: %v", err)
	}
	if deleted, _ := delRes["deleted"].(bool); !deleted {
		t.Fatalf("expected deleted=true, got %+v", delRes)
	}
	if _, err := os.Stat(packDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected promoted model dir %q removed, err=%v", packDir, err)
	}

	// 2. Delete managed binary engine dir containing an intra-dir shared-lib symlink.
	engDir := filepath.Join(enginesDir, "llama-cpp-b1")
	if err := os.MkdirAll(filepath.Join(engDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(engDir, "engine-prepare.json"), []byte(`{"family":"llama-cpp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(engDir, "lib", "libggml.so.1"), []byte("so"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Symlink("libggml.so.1", filepath.Join(engDir, "lib", "libggml.so"))
	}
	if err := peer.Call(context.Background(), remote.MethodNodeAssetDelete, map[string]any{
		"kind": "engine", "target": engDir,
	}, &delRes); err != nil {
		t.Fatalf("node.asset.delete managed engine: %v", err)
	}
	if _, err := os.Stat(engDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected engine dir removed, err=%v", err)
	}

	// 3. Refuse deleting engine in use by an active service.
	echoProc := startStandaloneEchoProc(t)
	activeEngDir := filepath.Join(enginesDir, "llama-cpp-live")
	if err := os.MkdirAll(activeEngDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeEngDir, "engine-prepare.json"), []byte(`{"family":"llama-cpp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(h.stateDir, "services", "svc-live")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rawRec, _ := json.Marshal(map[string]any{
		"service_id": "svc-live", "status": "running", "state": "running",
		"pid": echoProc.pid, "start_ticks": echoProc.startTicks, "port": echoProc.port,
		"engine_path": filepath.Join(activeEngDir, "llama-server"),
	})
	if err := os.WriteFile(filepath.Join(svcDir, "receipt.json"), rawRec, 0o600); err != nil {
		t.Fatal(err)
	}
	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodNodeAssetDelete, map[string]any{
		"kind": "engine", "target": activeEngDir,
	}, &delRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "service_active" {
		t.Fatalf("expected service_active when deleting in-use engine, got %v", err)
	}

	// 4. Refuse deleting asset while an active job exists on disk.
	activeJobDir := filepath.Join(h.stateDir, "jobs", "job-running")
	if err := os.MkdirAll(filepath.Join(activeJobDir, "results"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeJobDir, "job.json"), []byte(`{"job_id":"job-running","state":"running"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(modelsDir, "single.gguf")
	if err := os.WriteFile(targetFile, []byte("GGUF"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = peer.Call(context.Background(), remote.MethodNodeAssetDelete, map[string]any{
		"kind": "model", "target": targetFile,
	}, &delRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "run_active" {
		t.Fatalf("expected run_active during active job, got %v", err)
	}

	// 5. Managed workspace.clean removes finished job results, export-* reports, and workspace scratch, leaving active job intact.
	doneJobDir := filepath.Join(h.stateDir, "jobs", "job-done")
	if err := os.MkdirAll(filepath.Join(doneJobDir, "results"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(doneJobDir, "job.json"), []byte(`{"job_id":"job-done","state":"done"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	exportDir := filepath.Join(h.stateDir, "reports", "export-123")
	candDir := filepath.Join(ws, "candidates", "c1")
	for _, d := range []string{exportDir, candDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var cleanRes struct {
		Removed []string `json:"removed"`
	}
	if err := peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{}, &cleanRes); err != nil {
		t.Fatalf("managed workspace.clean: %v", err)
	}
	if len(cleanRes.Removed) != 3 {
		t.Fatalf("expected 3 cleaned paths, got %v", cleanRes.Removed)
	}
	if !isExistingDir(filepath.Join(activeJobDir, "results")) {
		t.Fatal("managed clean must not delete active job results")
	}

	// Finish active job, then verify targeted workspace.clean returns reclaimed_bytes.
	if err := os.WriteFile(filepath.Join(activeJobDir, "job.json"), []byte(`{"job_id":"job-running","state":"done"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var targetClean struct {
		Deleted        string `json:"deleted"`
		ReclaimedBytes int64  `json:"reclaimed_bytes"`
	}
	if err := peer.Call(context.Background(), remote.MethodWorkspaceClean, map[string]any{
		"target": targetFile,
	}, &targetClean); err != nil {
		t.Fatalf("targeted workspace.clean: %v", err)
	}
	if targetClean.ReclaimedBytes != 4 || targetClean.Deleted == "" {
		t.Fatalf("unexpected targeted clean result: %+v", targetClean)
	}
	if agent.bridge.IsRunning() {
		t.Fatal("asset.delete and workspace.clean must not spawn persistent PythonRPCBridge")
	}
}

func TestNativeDownloadStartListCancelAndWorkspaceGuardWithoutBridge(t *testing.T) {
	t.Setenv(downloadHelperEnv, "1")
	h, agent, peer := startNativeAgentForTest(t, os.Args[0])

	// 1. Initial download.list returns empty slice.
	var listRes struct {
		Downloads []DownloadRecord `json:"downloads"`
	}
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadList, map[string]any{}, &listRes); err != nil {
		t.Fatalf("initial download.list: %v", err)
	}
	if listRes.Downloads == nil || len(listRes.Downloads) != 0 {
		t.Fatalf("expected empty non-nil downloads list, got %#v", listRes.Downloads)
	}

	// 2. Successful model download emits download.updated and transitions to done.
	const modelURL = "https://huggingface.co/Qwen/Qwen3-8B-GGUF/blob/main/Qwen3-8B-Q4_K_M.gguf"
	var started DownloadRecord
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "dl-ok", "kind": "model", "title": "qwen-ok", "source": "huggingface",
		"source_url": modelURL, "out_name": "qwen-ok", "total_bytes": 1024,
	}, &started); err != nil {
		t.Fatalf("download.start ok: %v", err)
	}
	waitDownloadState(t, peer, "dl-ok", "done")
	waitPeerEventName(t, h.events, remote.EventDownloadUpdated)

	// Duplicate destination must fail with conflict.
	var rpcErr *remote.RPCError
	err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "dl-dup", "kind": "model", "title": "qwen-dup", "source": "huggingface",
		"source_url": modelURL, "out_name": "qwen-ok",
	}, &started)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "conflict" {
		t.Fatalf("expected conflict on existing output, got %v", err)
	}

	// 3. Checksum failure cleans up destination even when resume=true.
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "dl-sha", "kind": "model", "title": "bad-checksum", "source": "huggingface",
		"source_url": modelURL, "out_name": "qwen-sha", "resume": true,
	}, &started); err != nil {
		t.Fatalf("download.start checksum: %v", err)
	}
	shaRec := waitDownloadState(t, peer, "dl-sha", "failed")
	if shaRec.Error["code"] != "checksum_mismatch" {
		t.Fatalf("expected checksum_mismatch error, got %+v", shaRec.Error)
	}
	if _, statErr := os.Stat(filepath.Join(h.stateDir, "workspace", "models", "qwen-sha")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected checksum-failed dir removed even with resume=true, err=%v", statErr)
	}

	// 4. Active download blocks node.workspace.set (preventing split-brain with bridge) and supports cancel.
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "dl-slow", "kind": "model", "title": "slow-cancel", "source": "huggingface",
		"source_url": modelURL, "out_name": "qwen-slow", "resume": false,
	}, &started); err != nil {
		t.Fatalf("download.start slow: %v", err)
	}
	var wsRes map[string]any
	err = peer.Call(context.Background(), remote.MethodNodeWorkspaceSet, map[string]any{
		"path": filepath.Join(t.TempDir(), "new-ws"),
	}, &wsRes)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "run_active" {
		t.Fatalf("expected run_active on workspace.set during active Go download, got %v", err)
	}
	var cancelled DownloadRecord
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadCancel, map[string]any{
		"task_id": "dl-slow",
	}, &cancelled); err != nil {
		t.Fatalf("download.cancel: %v", err)
	}
	if cancelled.State != "cancelled" || cancelled.FinishedAt == nil {
		t.Fatalf("expected cancelled finished record, got %+v", cancelled)
	}

	// 5. Engine upgrade with replace_path deletes old managed engine dir upon completion.
	ws := filepath.Join(h.stateDir, "workspace")
	oldEng := filepath.Join(ws, "engines", "llama-cpp-b100")
	if err := os.MkdirAll(oldEng, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldEng, "engine-prepare.json"), []byte(`{"family":"llama-cpp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := peer.Call(context.Background(), remote.MethodNodeDownloadStart, map[string]any{
		"task_id": "dl-upg", "kind": "engine", "title": "llama-b200", "source": "github",
		"source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b200/llama.tar.gz",
		"family": "llama-cpp", "release_id": "b200", "upgrade": true, "replace_path": oldEng,
	}, &started); err != nil {
		t.Fatalf("download.start engine upgrade: %v", err)
	}
	waitDownloadState(t, peer, "dl-upg", "done")
	if _, statErr := os.Stat(oldEng); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected replaced old engine dir %q removed after upgrade, err=%v", oldEng, statErr)
	}

	if agent.bridge.IsRunning() {
		t.Fatal("download RPCs must not spawn persistent PythonRPCBridge")
	}
}

func waitDownloadState(t *testing.T, peer remote.ControlV2Peer, taskID, wantState string) DownloadRecord {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var listRes struct {
			Downloads []DownloadRecord `json:"downloads"`
		}
		if err := peer.Call(context.Background(), remote.MethodNodeDownloadList, map[string]any{}, &listRes); err == nil {
			for _, rec := range listRes.Downloads {
				if rec.TaskID == taskID && rec.FinishedAt != nil {
					if rec.State != wantState {
						t.Fatalf("download %s finished with state=%q (err=%+v), want %q", taskID, rec.State, rec.Error, wantState)
					}
					return rec
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for download %s to reach state %q", taskID, wantState)
	return DownloadRecord{}
}
