package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/remote"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeRemoteReportRaw(t *testing.T, runID, model string, tps float64) json.RawMessage {
	t.Helper()
	run := makeReportRunFixture(runID, model, `C:\Engines\llama-server.exe`, "llama.cpp", &tps)
	run["source"] = map[string]any{"run_id": runID, "path": `C:\Runs\` + runID}
	raw, err := json.Marshal(map[string]any{"schema_version": 3, "kind": "studio-report.v1", "runs": []any{run}})
	must(t, err)
	return raw
}

func setRemoteReportResponse(peer *mockNodePeer, raw json.RawMessage) {
	peer.responses[remote.MethodReportExport] = map[string]any{"report": raw, "verified_from_raw": true}
}

func setRemoteReportMemory(t *testing.T, raw json.RawMessage, value any) json.RawMessage {
	t.Helper()
	var doc map[string]any
	must(t, json.Unmarshal(raw, &doc))
	dashboard := doc["runs"].([]any)[0].(map[string]any)["dashboard"].(map[string]any)
	dashboard["sampled_peak_rss_bytes"] = value
	if value == nil {
		dashboard["sampled_peak_rss_reason"] = "no_samples"
	}
	updated, err := json.Marshal(doc)
	must(t, err)
	return updated
}

func TestRemoteReportsIsolationComparisonAndOfflineRouting(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peerA, peerB := newMockNodePeer("node-a", "windows/amd64"), newMockNodePeer("node-b", "windows/amd64")
	hub.peers[peerA.info.NodeID], hub.peers[peerB.info.NodeID] = peerA, peerB
	svc, workspace := newNodeTestService(t, hub)
	model := `C:\Models\Qwen3.gguf`
	setRemoteReportResponse(peerA, makeRemoteReportRaw(t, "run-a", model, 40))
	setRemoteReportResponse(peerB, makeRemoteReportRaw(t, "run-b", model, 80))
	_, apiErr := svc.SyncNodeReport(ctx, "node-a", "report-shared")
	mustAPI(t, apiErr)
	_, apiErr = svc.SyncNodeReport(ctx, "node-b", "report-shared")
	mustAPI(t, apiErr)

	rawA := setRemoteReportMemory(t, makeRemoteReportRaw(t, "run-a", model, 60), nil)
	setRemoteReportResponse(peerA, rawA)
	summaryA, apiErr := svc.SyncNodeReport(ctx, "node-a", "report-shared")
	if apiErr != nil || !summaryA.VerifiedFromRaw || !summaryA.SourceOnline || summaryA.CanResume || !summaryA.CanRerun {
		t.Fatalf("single-run imported summary must allow rerun only: %+v err=%v", summaryA, apiErr)
	}
	if _, err := svc.ResumeRemoteReport(ctx, "node-a", "report-shared"); err == nil || err.Details["reason"] != "not_resumable" {
		t.Fatalf("single-run report must reject resume: %+v", err)
	}
	peerA.responses[remote.MethodReportExport] = map[string]any{
		"report": rawA, "verified_from_raw": true,
		"resumable_run_paths": []string{`C:\Runs\batch\runs\run-a`}, "rerunnable_run_paths": []string{`C:\Runs\run-a`},
	}
	summaryA, apiErr = svc.SyncNodeReport(ctx, "node-a", "report-shared")
	if apiErr != nil || !summaryA.CanResume || !summaryA.CanRerun {
		t.Fatalf("batch imported summary should allow resume: %+v err=%v", summaryA, apiErr)
	}
	for _, nodeID := range []string{"node-a", "node-b"} {
		path := filepath.Join(workspace, "remote_reports", nodeID, "report-shared", "studio.json")
		mustExist(t, path)
		if entries, err := os.ReadDir(filepath.Dir(path)); err != nil || len(entries) != 2 {
			t.Fatalf("sync is not idempotent for %s: entries=%v err=%v", nodeID, entries, err)
		}
	}
	if meta, err := svc.RemoteReportMetadata("node-a", "report-shared"); err != nil || len(meta.RemoteRunPaths) != 1 || meta.RemoteRunPaths[0] != `C:\Runs\run-a` {
		t.Fatalf("opaque report path changed: %+v err=%v", meta, err)
	}
	if _, err := svc.SyncNodeReport(ctx, "node-a", "../escape"); err == nil || err.Code != "invalid_request" {
		t.Fatalf("path traversal accepted: %v", err)
	}
	if _, err := svc.RemoteReportIndex("node-a", "../report-shared"); err == nil || err.Code != "invalid_request" {
		t.Fatalf("index path traversal accepted: %v", err)
	}

	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "local-report", time.Now(), []map[string]any{
		makeReportRunFixture("run-local", "Qwen3.gguf", "/opt/llama-server", "llama.cpp", ptr(999.0)),
	})
	if all, err := svc.AllReports(); err != nil || len(all) != 3 {
		t.Fatalf("unified reports mismatch: reports=%+v err=%v", all, err)
	}
	if best, ok := svc.BestSpeedForNode("node-a", model, "llama.cpp"); !ok || best.TokensPerSecond != 60 || best.TTFTMs != nil {
		t.Fatalf("node A evidence polluted or TTFT fabricated: best=%+v ok=%v", best, ok)
	}
	if best, ok := svc.BestSpeedForNode("node-b", model, "llama.cpp"); !ok || best.TokensPerSecond != 80 {
		t.Fatalf("node B evidence polluted: best=%+v ok=%v", best, ok)
	}
	if best, ok := svc.BestSpeedForNode(LocalNodeID, "Qwen3.gguf", "llama.cpp"); !ok || best.TokensPerSecond != 999 {
		t.Fatalf("local evidence polluted: best=%+v ok=%v", best, ok)
	}
	if best, ok := svc.BestSpeedFor("Qwen3.gguf", "llama.cpp"); !ok || best.TokensPerSecond != 999 {
		t.Fatalf("legacy local evidence changed: best=%+v ok=%v", best, ok)
	}

	cmp, apiErr := svc.CompareReports(summaryA.ReportRef, RemoteReportReference("node-b", "report-shared"))
	if apiErr != nil || len(cmp.Runs) != 1 || len(cmp.Cases) != 1 {
		t.Fatalf("comparison failed: %+v err=%v", cmp, apiErr)
	}
	pair := cmp.Runs[0]
	if pair.SpeedupRatio == nil || *pair.SpeedupRatio < 1.333 || *pair.SpeedupRatio > 1.334 || pair.Left.PeakMemoryBytes != nil ||
		pair.Right.PeakMemoryBytes == nil || cmp.Cases[0].Left == nil || cmp.Cases[0].Right == nil || cmp.Cases[0].CaseID != "c1" {
		t.Fatalf("comparison mismatch: pair=%+v case0=%+v", pair, cmp.Cases[0])
	}

	peerA.responses[remote.MethodJobStart] = map[string]any{"job": map[string]any{"task_id": "job-a", "state": "starting"}}
	_, apiErr = svc.ResumeRemoteReport(ctx, "node-a", "report-shared")
	mustAPI(t, apiErr)
	if p := nodeRPCParams[map[string]any](t, peerA, remote.MethodJobStart); p["action"] != "resume" || p["from_run"] != `C:\Runs\batch\runs\run-a` {
		t.Fatalf("unexpected resume RPC params: %+v", p)
	}
	_, apiErr = svc.RerunRemoteReport(ctx, "node-a", "report-shared")
	mustAPI(t, apiErr)
	if p := nodeRPCParams[map[string]any](t, peerA, remote.MethodJobStart); p["action"] != "rerun" || p["remote_run_paths"].([]any)[0] != `C:\Runs\run-a` {
		t.Fatalf("unexpected rerun RPC params: %+v", p)
	}

	peerA.setConnected(false)
	svc.nodes.peerDisconnected("node-a")
	all, apiErr := svc.AllReports()
	mustAPI(t, apiErr)
	for _, sum := range all {
		if sum.NodeID == "node-a" && (sum.SourceOnline || sum.CanResume || sum.CanRerun) {
			t.Fatalf("offline report remains runnable: %+v", sum)
		}
	}
	if _, err := svc.ResumeRemoteReport(ctx, "node-a", "report-shared"); err == nil || err.Code != "node_offline" {
		t.Fatalf("offline resume accepted: %v", err)
	}
	if _, err := svc.RerunRemoteReport(ctx, "node-a", "report-shared"); err == nil || err.Code != "node_offline" {
		t.Fatalf("offline rerun accepted: %v", err)
	}
}

func TestRemoteAndLocalCleanupAreIndependent(t *testing.T) {
	ctx := context.Background()
	hub := newMockRemoteHub()
	peerA, peerB := newMockNodePeer("node-a", "linux/amd64"), newMockNodePeer("node-b", "linux/amd64")
	hub.peers[peerA.info.NodeID], hub.peers[peerB.info.NodeID] = peerA, peerB
	svc, workspace := newNodeTestService(t, hub)
	initTestWorkspaceMarker(t, workspace)
	for _, peer := range []*mockNodePeer{peerA, peerB} {
		setRemoteReportResponse(peer, makeRemoteReportRaw(t, "run-"+peer.info.NodeID, "Qwen3.gguf", 50))
		_, apiErr := svc.SyncNodeReport(ctx, peer.info.NodeID, "shared")
		mustAPI(t, apiErr)
	}
	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "local", time.Now(), []map[string]any{
		makeReportRunFixture("run-local", "Qwen3.gguf", "/opt/llama-server", "llama.cpp", ptr(25.0)),
	})
	_, apiErr := svc.CleanWorkspaceArtifacts()
	mustAPI(t, apiErr)
	mustNotExist(t, filepath.Join(workspace, "reports", "local"))
	for _, nodeID := range []string{"node-a", "node-b"} {
		mustExist(t, filepath.Join(workspace, "remote_reports", nodeID, "shared", "studio.json"))
	}
	_, apiErr = svc.CleanRemoteReportCache("node-a")
	mustAPI(t, apiErr)
	mustNotExist(t, filepath.Join(workspace, "remote_reports", "node-a"))
	mustExist(t, filepath.Join(workspace, "remote_reports", "node-b", "shared", "studio.json"))
	_, apiErr = svc.CleanRemoteReportCache()
	mustAPI(t, apiErr)
	mustNotExist(t, filepath.Join(workspace, "remote_reports"))
}

func TestReportCompareMetricsPreserveLatencyAndThroughput(t *testing.T) {
	run := ReportRun{}
	run.Dashboard.Latency.P50, run.Dashboard.Latency.P95 = ptr(500.0), ptr(900.0)
	run.Dashboard.Throughput = &ReportThroughput{OutputTokensPerSecond: ptr(42.0), DecodeTokensPerSecond: ptr(31.9)}
	m := metricsForReportRun(run)
	if m.PeakMemoryBytes != nil || m.LatencyP50Ms == nil || *m.LatencyP50Ms != 500 || m.LatencyP95Ms == nil || *m.LatencyP95Ms != 900 ||
		m.OutputTokensPerSecond == nil || *m.OutputTokensPerSecond != 42 || m.DecodeTokensPerSecond == nil || *m.DecodeTokensPerSecond != 31.9 {
		t.Fatalf("unexpected compare metrics: %+v", m)
	}
	run.Dashboard.Throughput.DecodeTokensPerSecond = nil
	if metricsForReportRun(run).DecodeTokensPerSecond != nil {
		t.Fatal("decode speed must stay empty instead of copying output throughput")
	}
}

func TestSpeedupRatioNeverMixesMetrics(t *testing.T) {
	both := func(d, o *float64) *ReportCompareMetrics {
		return &ReportCompareMetrics{DecodeTokensPerSecond: d, OutputTokensPerSecond: o}
	}
	if m, r := speedupRatio(both(ptr(10.0), ptr(30.0)), both(ptr(20.0), ptr(90.0))); m != CompareSpeedDecode || r == nil || *r != 2 {
		t.Fatalf("decode on both sides must win: %v", r)
	}
	if m, r := speedupRatio(both(nil, ptr(30.0)), both(ptr(20.0), ptr(90.0))); m != CompareSpeedOutput || r == nil || *r != 3 {
		t.Fatalf("missing decode on one side falls back to output: %v", r)
	}
	if m, r := speedupRatio(both(nil, nil), both(ptr(20.0), ptr(90.0))); m != "" || r != nil {
		t.Fatalf("no common metric: %v", r)
	}
}

func TestCompareReportsMatchesRunsByModelAndBundle(t *testing.T) {
	svc, workspace := newNodeTestService(t, newMockRemoteHub())
	leftA := makeReportRunFixture("run-a", "/models/A.gguf", "/opt/a", "llama.cpp", ptr(10.0))
	leftB := makeReportRunFixture("run-b", "/models/B.gguf", "/opt/b", "llama.cpp", ptr(20.0))
	rightB := makeReportRunFixture("run-b-right", `C:\models\b.gguf`, `C:\b.exe`, "llama.cpp", ptr(80.0))
	rightA := makeReportRunFixture("run-a-right", "a.GGUF", "/opt/a2", "llama.cpp", ptr(40.0))
	leftA["facets"] = map[string]any{"bundle_label": "ZH-Core"}
	rightA["facets"] = map[string]any{"bundle_label": "zh-core"}
	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "left", time.Now(), []map[string]any{leftA, leftB})
	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "right", time.Now(), []map[string]any{rightB, rightA})

	cmp, apiErr := svc.CompareReports("left", "right")
	if apiErr != nil || len(cmp.Runs) != 2 {
		t.Fatalf("comparison failed: %+v err=%v", cmp, apiErr)
	}
	if f := cmp.Runs[0]; f.LeftRunID != "run-a" || f.RightRunID != "run-a-right" || f.LeftModel != "/models/A.gguf" || f.RightModel != "a.GGUF" {
		t.Fatalf("model A runs misaligned: %+v", f)
	}
	if sec := cmp.Runs[1]; sec.LeftRunID != "run-b" || sec.RightRunID != "run-b-right" || sec.LeftModel != "/models/B.gguf" || sec.RightModel != `C:\models\b.gguf` {
		t.Fatalf("model B runs misaligned: %+v", sec)
	}

	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "single-left", time.Now(), []map[string]any{leftA})
	writeStudioReportFixture(t, filepath.Join(workspace, "reports"), "single-right", time.Now(), []map[string]any{rightB})
	single, apiErr := svc.CompareReports("single-left", "single-right")
	if apiErr != nil || len(single.Runs) != 1 || single.Runs[0].Left == nil || single.Runs[0].Right == nil ||
		single.Runs[0].LeftModel != "/models/A.gguf" || single.Runs[0].RightModel != `C:\models\b.gguf` {
		t.Fatalf("single-run cross-model comparison failed: %+v err=%v", single, apiErr)
	}
}

func TestCompareReportCasesAlignsDuplicateOccurrences(t *testing.T) {
	req := func(caseID string, lat float64) ReportRequest {
		return ReportRequest{CaseID: caseID, LatencyMS: ptr(lat)}
	}
	left := &ReportRun{Requests: []ReportRequest{req("c1", 1), req("c1", 2), req("c2", 3)}}
	left.Source.RunID = "left"
	right := &ReportRun{Requests: []ReportRequest{req("c1", 10), req("c1", 20), req("c1", 30), req("c2", 4)}}
	right.Source.RunID = "right"
	cases := compareReportCases(left, right)
	if len(cases) != 4 {
		t.Fatalf("duplicate requests dropped: %+v", cases)
	}
	for i, want := range [][2]float64{{1, 10}, {2, 20}, {3, 4}} {
		if cases[i].Left == nil || cases[i].Right == nil || *cases[i].Left.LatencyMS != want[0] || *cases[i].Right.LatencyMS != want[1] {
			t.Fatalf("occurrence %d misaligned: %+v", i, cases[i])
		}
	}
	if cases[3].Left != nil || cases[3].Right == nil || *cases[3].Right.LatencyMS != 30 {
		t.Fatalf("unmatched right occurrence lost: %+v", cases[3])
	}
}
