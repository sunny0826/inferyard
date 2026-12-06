package e2e

import (
	"context"
	"os"
	"testing"

	"inferyard/studio/internal/core"
)

func TestRemoteNodeUnifiedUXLifecycle(t *testing.T) {
	allowParallel(t)
	ctx := context.Background()
	re := startPairedLoopbackNode(t, "Unified-UX-Node")
	svc, nodeID, agentOut := re.svc, re.nodeID, re.agentOut

	stageRemoteFakeModel(t, re.stateDir, "Fake-Qwen3.gguf", DisplayName, 131072)
	oldDir, oldExe := stageRemoteFakeEngine(t, re.stateDir, "llama-cpp-b8500", "b8500",
		"https://github.com/ggml-org/llama.cpp/releases/download/b8500/llama.tar.gz")
	newURL := "https://github.com/ggml-org/llama.cpp/releases/download/b9000/llama.tar.gz"
	_, newExe := stageRemoteFakeEngine(t, re.stateDir, "llama-cpp-b9000", "b9000", newURL)

	if _, apiErr := svc.RefreshNodeAssets(ctx, nodeID); apiErr != nil {
		t.Fatalf("RefreshNodeAssets initial: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	snap, _ := svc.Node(nodeID)
	reg := core.ProjectNodeRegistry(snap)
	if len(reg.Models) != 1 || reg.Models[0].Name != DisplayName {
		t.Fatalf("unexpected projected models: %+v", reg.Models)
	}

	dlTask, apiErr := svc.StartNodeDownload(ctx, nodeID, core.NodeDownloadStartRequest{
		Kind: "engine", Title: "llama-cpp b9000", Source: "github", SourceURL: newURL,
		Family: "llama-cpp", ReleaseID: "b9000", OutName: "llama-cpp-b9000", Upgrade: true, ReplacePath: oldExe,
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

	startedSvc, apiErr := svc.StartTargetService(ctx, nodeID, core.StandaloneStartRequest{
		Model: DisplayName, Engine: "llama-cpp · b9000", ContextSize: 8192,
	})
	if apiErr != nil {
		t.Fatalf("StartTargetService: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	runningSvc := waitRemoteServiceRunning(t, svc, nodeID, startedSvc.ServiceID, agentOut)
	if runningSvc.Port <= 0 || runningSvc.ServedModel == "" {
		t.Fatalf("expected running service port and served_model, got %+v", runningSvc)
	}
	if _, guardErr := svc.StartNodeDownload(ctx, nodeID, core.NodeDownloadStartRequest{
		Kind: "engine", Title: "llama-cpp b9100", Source: "github",
		SourceURL: "https://github.com/ggml-org/llama.cpp/releases/download/b9100/llama.tar.gz",
		Family: "llama-cpp", ReleaseID: "b9100", OutName: "llama-cpp-b9100", Upgrade: true, ReplacePath: newExe,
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

	candTask, apiErr := svc.StartNodeCandidateBenchmark(ctx, nodeID, core.RemoteCandidateBenchmarkRequest{
		ModelName: DisplayName, EngineName: "llama-cpp · b9000", Bundles: []string{"zh-svg-pelican"},
	})
	if apiErr != nil {
		t.Fatalf("StartNodeCandidateBenchmark: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	waitRemoteJobDone(t, svc, nodeID, candTask.TaskId, agentOut)
	if detail, dErr := svc.NodeRunDetail(nodeID, candTask.TaskId); dErr != nil || detail.Task.State != "done" {
		t.Fatalf("NodeRunDetail: detail=%+v err=%+v", detail, dErr)
	}
	syncedReport := waitAutoSyncedRemoteReport(t, svc, nodeID, agentOut)
	if !syncedReport.IsRemote || !syncedReport.VerifiedFromRaw {
		t.Fatalf("expected VerifiedFromRaw auto-synced remote report, got %+v", syncedReport)
	}
	if reportDoc, rErr := svc.RemoteReportIndex(nodeID, syncedReport.ReportId); rErr != nil || reportDoc == nil || len(reportDoc.Runs) != 1 {
		t.Fatalf("RemoteReportIndex(%q): doc=%+v err=%+v", syncedReport.ReportId, reportDoc, rErr)
	}

	speedTask, apiErr := svc.StartNodeContextSpeed(ctx, nodeID, core.StartContextSpeedRequest{
		Model: DisplayName, Engine: "llama-cpp · b9000", Context: 65536,
	})
	if apiErr != nil {
		t.Fatalf("StartNodeContextSpeed: %+v\nagent:\n%s", apiErr, agentOut.String())
	}
	waitRemoteJobDone(t, svc, nodeID, speedTask.TaskId, agentOut)
	if speedRes, sErr := svc.ReadNodeContextSpeed(ctx, nodeID, speedTask.TaskId); sErr != nil || len(speedRes.Samples) != 5 || speedRes.Summary == nil {
		t.Fatalf("ReadNodeContextSpeed online: res=%+v err=%+v\nagent:\n%s", speedRes, sErr, agentOut.String())
	}

	re.stopAgent()
	waitNodeOffline(t, svc, nodeID)

	if offlineSpeed, sErr := svc.ReadNodeContextSpeed(ctx, nodeID, speedTask.TaskId); sErr != nil || len(offlineSpeed.Samples) != 5 || offlineSpeed.Summary == nil {
		t.Fatalf("ReadNodeContextSpeed offline cache failed: res=%+v err=%+v", offlineSpeed, sErr)
	}
	if offlineDoc, rErr := svc.RemoteReportIndex(nodeID, syncedReport.ReportId); rErr != nil || offlineDoc == nil {
		t.Fatalf("RemoteReportIndex offline cache failed: doc=%+v err=%+v", offlineDoc, rErr)
	}
}
