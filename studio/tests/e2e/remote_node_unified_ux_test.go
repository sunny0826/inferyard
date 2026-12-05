package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

func TestRemoteNodeUnifiedUXLifecycle(t *testing.T) {
	allowParallel(t)
	cliPath := ResolveCLI(t)
	env := NewEnv(t, cliPath)
	ctx := context.Background()

	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	hubDir := filepath.Join(root, "hub")
	stateDir := filepath.Join(root, "agent-state")
	agentHostDir := filepath.Join(root, "agent-host")
	if err := os.MkdirAll(agentHostDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentHostDir, "sitecustomize.py"), cliBootstrap, 0o600); err != nil {
		t.Fatal(err)
	}

	hub, err := remote.NewHub(remote.HubConfig{
		DataDir:        hubDir,
		ListenAddr:     "127.0.0.1:0",
		HTTPJoinAddr:   "",
		UDPJoinAddr:    "127.0.0.1:0",
		CandidateHosts: []string{"127.0.0.1"},
		CLIVersion:     core.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(ctx); err != nil {
		t.Fatal(err)
	}
	env.Options.RemoteHub = hub
	svc, err := core.New(ctx, env.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = svc.Shutdown(shutCtx)
	}()

	mustJSON := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	if _, apiErr := svc.UpdateSettings(map[string]json.RawMessage{
		"inferyard_path": mustJSON(cliPath),
		"workspace_root": mustJSON(env.Workspace),
	}); apiErr != nil {
		t.Fatalf("UpdateSettings: %+v", apiErr)
	}

	// 1. Pair & connect real Python NodeAgent to Go Hub + core.Service.
	nodeID := pairLoopbackNode(t, env, svc, hub, cliPath, stateDir)
	agentCmd, cancelAgent, agentOut := startLoopbackNodeAgent(t, cliPath, stateDir, hub.Addr(), agentHostDir)
	defer func() {
		cancelAgent()
		_ = agentCmd.Wait()
	}()
	waitNodeOnline(t, svc, nodeID, agentOut)

	// 2. Stage synthetic 128K GGUF model + managed llama-cpp v1 (b8500) & prepared v2 (b9000), then upgrade via StartNodeDownload.
	exeName := "llama-server"
	if runtime.GOOS == "windows" {
		exeName = "llama-server.exe"
	}
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wsDir := filepath.Join(stateDir, "workspace")
	modelPath := filepath.Join(wsDir, "models", "Fake-Qwen3.gguf")
	if err := os.MkdirAll(filepath.Dir(modelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modelPath, fakeGGUFWithCtx(131072), 0o600); err != nil {
		t.Fatal(err)
	}

	oldDir := filepath.Join(wsDir, "engines", "llama-cpp-b8500")
	oldExe := filepath.Join(oldDir, exeName)
	copyExecutableFile(t, testBin, oldExe)
	writeJSONFile(t, filepath.Join(oldDir, "engine-prepare.json"), map[string]any{
		"family":         "llama-cpp",
		"engine_release": "b8500",
		"engine":         oldExe,
		"source_url":     "https://github.com/ggml-org/llama.cpp/releases/download/b8500/llama.tar.gz",
	})

	newURL := "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.tar.gz"
	newDir := filepath.Join(wsDir, "engines", "llama-cpp-b9000")
	newExe := filepath.Join(newDir, exeName)
	copyExecutableFile(t, testBin, newExe)
	writeJSONFile(t, filepath.Join(newDir, "engine-prepare.json"), map[string]any{
		"family":         "llama-cpp",
		"engine_release": "b9000",
		"engine":         newExe,
		"source_url":     newURL,
	})

	if _, apiErr := svc.RefreshNodeAssets(ctx, nodeID); apiErr != nil {
		t.Fatalf("RefreshNodeAssets initial: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	snap, _ := svc.Node(nodeID)
	reg := core.ProjectNodeRegistry(snap)
	if len(reg.Models) != 1 || reg.Models[0].Name != DisplayName {
		t.Fatalf("unexpected projected models: %+v", reg.Models)
	}

	dlTask, apiErr := svc.StartNodeDownload(ctx, nodeID, core.NodeDownloadStartRequest{
		Kind:        "engine",
		Title:       "llama-cpp b9000",
		Source:      "github",
		SourceURL:   newURL,
		Family:      "llama-cpp",
		ReleaseID:   "b9000",
		OutName:     "llama-cpp-b9000",
		Upgrade:     true,
		ReplacePath: oldExe,
	})
	if apiErr != nil {
		t.Fatalf("StartNodeDownload upgrade: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	waitRemoteDownloadDone(t, svc, nodeID, dlTask.TaskID, agentOut)
	if _, statErr := os.Stat(oldDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected replaced engine dir %s to be cleaned up, statErr=%v", oldDir, statErr)
	}
	snap, _ = svc.Node(nodeID)
	reg = core.ProjectNodeRegistry(snap)
	if len(reg.Engines) != 1 || reg.Engines[0].Name != "llama-cpp · b9000" {
		t.Fatalf("expected upgraded engine llama-cpp · b9000, got %+v", reg.Engines)
	}

	// 3. Unified Standalone Service lifecycle: StartTargetService -> HTTP readiness -> service_active guard -> Logs -> Stop.
	startedSvc, apiErr := svc.StartTargetService(ctx, nodeID, core.StandaloneStartRequest{
		Model:       DisplayName,
		Engine:      "llama-cpp · b9000",
		ContextSize: 8192,
	})
	if apiErr != nil {
		t.Fatalf("StartTargetService: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	runningSvc := waitRemoteServiceRunning(t, svc, nodeID, startedSvc.ServiceID, agentOut)
	if runningSvc.Port <= 0 || runningSvc.ServedModel == "" {
		t.Fatalf("expected running service port and served_model, got %+v", runningSvc)
	}
	if _, guardErr := svc.StartNodeDownload(ctx, nodeID, core.NodeDownloadStartRequest{
		Kind:        "engine",
		Title:       "llama-cpp b9100",
		Source:      "github",
		SourceURL:   "https://github.com/ggml-org/llama.cpp/releases/download/b9100/llama.tar.gz",
		Family:      "llama-cpp",
		ReleaseID:   "b9100",
		OutName:     "llama-cpp-b9100",
		Upgrade:     true,
		ReplacePath: newExe,
	}); guardErr == nil {
		t.Fatal("expected engine upgrade while service is running to be rejected with service_active")
	}
	if _, logErr := svc.TargetServiceLogs(ctx, nodeID, runningSvc.ServiceID, 100); logErr != nil {
		t.Fatalf("TargetServiceLogs: %+v", logErr)
	}
	if stopErr := svc.StopTargetServiceAndWait(ctx, nodeID, runningSvc.ServiceID); stopErr != nil {
		t.Fatalf("StopTargetServiceAndWait: %+v", stopErr)
	}
	snapAfter, _ := svc.Node(nodeID)
	for _, st := range snapAfter.Services {
		if st.State == "starting" || st.State == "running" || st.State == "stopping" {
			t.Fatalf("expected no active remote services after stop, got %+v", snapAfter.Services)
		}
	}

	// 4. Unified Standard Benchmark (candidate_run) -> live progress -> studio.json v3 auto-synced to Studio reports.
	candTask, apiErr := svc.StartNodeCandidateBenchmark(ctx, nodeID, core.RemoteCandidateBenchmarkRequest{
		ModelName:  DisplayName,
		EngineName: "llama-cpp · b9000",
		Bundles:    []string{"zh-svg-pelican"},
	})
	if apiErr != nil {
		t.Fatalf("StartNodeCandidateBenchmark: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	waitRemoteJobDone(t, svc, nodeID, candTask.TaskId, agentOut)
	detail, apiErr := svc.NodeRunDetail(nodeID, candTask.TaskId)
	if apiErr != nil || detail.Task.State != "done" {
		t.Fatalf("NodeRunDetail: detail=%+v err=%+v", detail, apiErr)
	}
	syncedReport := waitAutoSyncedRemoteReport(t, svc, nodeID, agentOut)
	if !syncedReport.IsRemote || !syncedReport.VerifiedFromRaw {
		t.Fatalf("expected VerifiedFromRaw auto-synced remote report, got %+v", syncedReport)
	}
	reportDoc, apiErr := svc.RemoteReportIndex(nodeID, syncedReport.ReportId)
	if apiErr != nil || reportDoc == nil || len(reportDoc.Runs) != 1 {
		t.Fatalf("RemoteReportIndex(%q): doc=%+v err=%+v", syncedReport.ReportId, reportDoc, apiErr)
	}

	// 5. Unified Remote Context Speed -> 5 samples -> offline cache survives agent disconnect.
	speedTask, apiErr := svc.StartNodeContextSpeed(ctx, nodeID, core.StartContextSpeedRequest{
		Model:   DisplayName,
		Engine:  "llama-cpp · b9000",
		Context: 65536,
	})
	if apiErr != nil {
		t.Fatalf("StartNodeContextSpeed: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	waitRemoteJobDone(t, svc, nodeID, speedTask.TaskId, agentOut)
	speedRes, apiErr := svc.ReadNodeContextSpeed(ctx, nodeID, speedTask.TaskId)
	if apiErr != nil || len(speedRes.Samples) != 5 || speedRes.Summary == nil {
		t.Fatalf("ReadNodeContextSpeed online: res=%+v err=%+v\nagent:\n%s", speedRes, apiErr, agentOut.String())
	}

	// Disconnect agent and verify offline cache serves both Context Speed result and synced studio.json report.
	cancelAgent()
	_ = agentCmd.Wait()
	waitNodeOffline(t, svc, nodeID)

	offlineSpeed, apiErr := svc.ReadNodeContextSpeed(ctx, nodeID, speedTask.TaskId)
	if apiErr != nil || len(offlineSpeed.Samples) != 5 || offlineSpeed.Summary == nil {
		t.Fatalf("ReadNodeContextSpeed offline cache failed: res=%+v err=%+v", offlineSpeed, apiErr)
	}
	offlineDoc, apiErr := svc.RemoteReportIndex(nodeID, syncedReport.ReportId)
	if apiErr != nil || offlineDoc == nil {
		t.Fatalf("RemoteReportIndex offline cache failed: doc=%+v err=%+v", offlineDoc, apiErr)
	}
}
