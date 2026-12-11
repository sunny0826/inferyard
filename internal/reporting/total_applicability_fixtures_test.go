package reporting

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

type extOverheadFixtures struct {
	ExtClosed        string
	ExtConditional   string
	ExtNativeTools   string
	ExtV1            string
	ExtLiveTotalV2   string
	OverheadV1       string
	OverheadV2       string
	OverheadV3       string
	OverheadV3NoBind string
	OverheadTotal    string
	OverheadFail     string
	TargetRun        string
	MismatchTarget   string
}

func buildTotalControlPacket(
	t *testing.T,
	base, dirName, tag string,
	cfg, bundle, plan map[string]any,
	rawTOML []byte,
	startNS int64,
	richCollector bool,
) (string, int64) {
	t.Helper()
	cfgSHA, _ := canonicalDigest(cfg)
	bndSHA, _ := canonicalDigest(bundle)
	cases := bundle["cases"].([]any)
	caseIDs := make([]any, len(cases))
	for i, rc := range cases {
		caseIDs[i] = asMap(rc)["case_id"]
	}
	guardPolicy := map[string]any{"interval_seconds": 0.5, "max_cpu_temp_c": int64(95)}
	guardPolSHA, _ := canonicalDigest(guardPolicy)
	tid := asString(asMapSlice(plan["trials"])[0]["trial_id"])
	tcSpec := map[string]any{
		"schema_version": int64(3), "definition": "total_observer_control.v2", "case_ids": caseIDs,
		"tolerance_ratio": 0.2, "max_wall_seconds": 60.0, "max_guard_gap_ns": int64(5_000_000_000),
		"tool_source_sha256": extToolSHA, "config_sha256": cfgSHA, "bundle_sha256": bndSHA,
		"guardian_policy_sha256": guardPolSHA,
		"trial_plan_path":        filepath.Join(base, fmt.Sprintf("mplan-%s.json", tag)),
		"trial_plan_sha256":      plan["plan_sha256"],
		"trial_id":               tid,
	}
	tcProtoHash, _ := canonicalDigest(tcSpec)
	tcRoot := filepath.Join(base, dirName)
	if err := os.MkdirAll(tcRoot, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", tcRoot, err)
	}
	writeCanonicalFile(t, filepath.Join(tcRoot, "plan.json"), map[string]any{"spec": tcSpec})
	writeCanonicalFile(t, filepath.Join(tcRoot, "measurement-plan.json"), plan)
	writeCanonicalFile(t, filepath.Join(tcRoot, "identity.json"), map[string]any{"verification": "verified"})

	armsRows := make([]any, 0, len(OverheadOrder))
	children := []any{}
	cur := startNS
	tcStart := cur
	cov := expectedTotalCoverage(true)
	covAny := make([]any, len(cov))
	for i, c := range cov {
		covAny[i] = c
	}

	for idx, mode := range OverheadOrder {
		armBegin := cur
		if mode == "on" {
			armDir, nextCur := buildOverheadTrial(
				t, filepath.Join(tcRoot, "observer-arms"), fmt.Sprintf("tc-%s-%d-on", tag, idx+1),
				cfg, bundle, plan, rawTOML, overheadTrialOpts{
					t0: cur + 1_000_000, durNS: 52_000_000, collectorID: "linux-resource.v2",
					withSamples: true, withBoundary: true, withPeriodic: true, richCollector: richCollector,
				},
			)
			td, err := analysis.ReadTrial(armDir, analysis.ReadTrialOptions{})
			if err != nil {
				t.Fatalf("ReadTrial(tc on-arm): %v", err)
			}
			armEnd := nextCur + 1_000_000
			cur = armEnd + 1_000_000
			rel, _ := filepath.Rel(tcRoot, armDir)
			rel = filepath.ToSlash(rel)
			mSHA, _, err := evidence.SHA256File(filepath.Join(armDir, "manifest.json"))
			if err != nil {
				t.Fatalf("sha256 manifest(tc on-arm): %v", err)
			}
			children = append(children, map[string]any{"path": rel, "manifest_sha256": mSHA})
			armsRows = append(armsRows, map[string]any{
				"mode": "on", "client_pid": int64(1001), "clock_id": extClockID,
				"begin_ns": armBegin, "after_close_ns": armEnd, "finalized": true,
				"protocol_sha256": tcProtoHash,
				"tool_source_sha256": extToolSHA, "config_sha256": cfgSHA, "bundle_sha256": bndSHA,
				"coverage": covAny, "measurement_path": "run_trial.v1",
				"trial_plan_sha256": plan["plan_sha256"], "trial_path": rel, "trial_manifest_sha256": mSHA,
				"requests": projectedArmRequests(td.Requests),
			})
			continue
		}
		evList := make([]map[string]any, 0, len(cases)*2)
		rCur := cur + 1_000_000
		for ci, rc := range cases {
			cm := asMap(rc)
			reqID := fmt.Sprintf("base-%s-%d:formal:%d", tag, idx+1, ci+1)
			sNS, eNS := rCur, rCur+50_000_000
			evList = append(evList,
				map[string]any{"event_type": "request_started", "phase": "formal", "request_id": reqID, "data": map[string]any{"case_id": cm["case_id"]}, "monotonic_ns": sNS},
				map[string]any{"event_type": "request_finished", "phase": "formal", "request_id": reqID, "data": map[string]any{
					"execution_state": "completed", "t_send_ns": sNS, "t_terminal_ns": eNS,
					"content": cm["reference_answer"], "reasoning": "",
					"completion_tokens": int64(20), "token_source": "endpoint.usage", "token_scope": "completion_tokens",
				}, "monotonic_ns": eNS},
			)
			rCur = eNS + 10_400_000
		}
		baseRows, err := formalRequestsFromEvents(evList)
		if err != nil {
			t.Fatalf("formalRequestsFromEvents: %v", err)
		}
		armEnd := rCur + 11_000_000
		cur = armEnd + 1_000_000
		bName := fmt.Sprintf("baseline-%d.json", idx+1)
		writeCanonicalFile(t, filepath.Join(tcRoot, bName), map[string]any{
			"definition": "trial_control_baseline.v1", "run_id": fmt.Sprintf("baseline-%s-%d", tag, idx+1),
			"clock_id":  extClockID,
			"snapshots": map[string]any{"plan.json": plan, "config.frozen.json": cfg, "bundle.json": bundle},
			"events":    evList, "observations": []any{}, "requests": baseRows,
			"preservation": "memory_during_arm_file_after_measured_close",
		})
		armsRows = append(armsRows, map[string]any{
			"mode": "off", "client_pid": int64(1001), "clock_id": extClockID,
			"begin_ns": armBegin, "after_close_ns": armEnd, "finalized": true,
			"protocol_sha256": tcProtoHash,
			"tool_source_sha256": extToolSHA, "config_sha256": cfgSHA, "bundle_sha256": bndSHA,
			"coverage": []any{}, "measurement_path": "run_trial.v1",
			"trial_plan_sha256": plan["plan_sha256"], "baseline_path": bName,
			"requests": projectedArmRequests(baseRows),
		})
	}

	var guardSamples []any
	var guardBuf bytes.Buffer
	for gTS := tcStart - 1_000_000; gTS <= cur+1_000_000; gTS += 500_000_000 {
		s := map[string]any{"monotonic_ns": gTS, "safe": true, "environment_identity": extEnvSnap()}
		guardSamples = append(guardSamples, s)
		line, _ := canonicaljson.MarshalCompact(s)
		guardBuf.Write(line)
	}
	lastTS, _ := strictInt(asMap(guardSamples[len(guardSamples)-1])["monotonic_ns"])
	if lastTS < cur+1_000_000 {
		s := map[string]any{"monotonic_ns": cur + 1_000_000, "safe": true, "environment_identity": extEnvSnap()}
		guardSamples = append(guardSamples, s)
		line, _ := canonicaljson.MarshalCompact(s)
		guardBuf.Write(line)
	}
	if err := os.WriteFile(filepath.Join(tcRoot, "guardian.jsonl"), guardBuf.Bytes(), 0o600); err != nil {
		t.Fatalf("write guardian.jsonl: %v", err)
	}
	guardDoc := map[string]any{
		"policy_sha256": guardPolSHA, "policy": guardPolicy, "clock_id": extClockID,
		"pid": int64(2002), "process_start_ticks": int64(555), "samples": guardSamples,
	}
	tcPkt := map[string]any{"spec": tcSpec, "rows": armsRows, "guard": guardDoc, "evidence_kind": "live"}
	writeSealedExtPacket(t, tcRoot, "tc-"+tag, "extension_packet.v2", "live_driver", tcPkt, map[string]any{
		"child-evidence.json": children,
	})
	return tcRoot, cur
}

func writeTotalBinding(t *testing.T, ovDir, tcRoot string) {
	t.Helper()
	resolved, err := evidence.ResolvePath(tcRoot)
	if err != nil {
		t.Fatalf("ResolvePath(%s): %v", tcRoot, err)
	}
	mSHA, _, err := evidence.SHA256File(filepath.Join(resolved, "manifest.json"))
	if err != nil {
		t.Fatalf("sha256 manifest(%s): %v", resolved, err)
	}
	writeCanonicalFile(t, filepath.Join(ovDir, "total-control-binding.json"), map[string]any{
		"definition":      "total_observer_binding.v1",
		"path":            resolved,
		"manifest_sha256": mSHA,
	})
}

func buildExtOverheadFixtures(t *testing.T) extOverheadFixtures {
	t.Helper()
	base, err := evidence.ResolvePath(t.TempDir())
	if err != nil {
		t.Fatalf("ResolvePath(TempDir): %v", err)
	}
	extClosed, extCond, extNT, extV1 := buildCoreExtPackets(t, base)
	cfg, bundle, plan, rawTOML := loadBaseOverheadInputs(t, filepath.Join(base, "work"), "parity-model-q4")

	ov1, cur := makeOverheadDir(t, filepath.Join(base, "ov_v1"), cfg, bundle, plan, rawTOML, 1, 0.2, false, 52_000_000, 10_000_000_000)
	ov2, cur := makeOverheadDir(t, filepath.Join(base, "ov_v2"), cfg, bundle, plan, rawTOML, 2, 0.2, false, 52_000_000, cur)
	ov3, cur := makeOverheadDir(t, filepath.Join(base, "ov_v3"), cfg, bundle, plan, rawTOML, 3, 0.2, true, 52_000_000, cur)
	ov3NB, cur := makeOverheadDir(t, filepath.Join(base, "ov_v3_nobind"), cfg, bundle, plan, rawTOML, 3, 0.2, true, 52_000_000, cur)
	ovFail, cur := makeOverheadDir(t, filepath.Join(base, "ov_fail"), cfg, bundle, plan, rawTOML, 3, 0.01, true, 65_000_000, cur)

	tcRoot, cur := buildTotalControlPacket(t, base, "ext_live_tc", "ext", cfg, bundle, plan, rawTOML, cur, false)
	writeTotalBinding(t, ov3, tcRoot)
	ovTotal := filepath.Join(base, "ov_total_only")
	if err := os.MkdirAll(ovTotal, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTotalBinding(t, ovTotal, tcRoot)

	targetRun, cur := buildOverheadTrial(t, filepath.Join(base, "target_root"), "target-run-01", cfg, bundle, plan, rawTOML, overheadTrialOpts{
		t0: cur + 100_000_000, durNS: 51_000_000, collectorID: "linux-resource.v2",
		withSamples: true, withObserver: true, withBoundary: true, withPeriodic: true,
	})
	mismatchTarget, _ := buildOverheadTrial(t, filepath.Join(base, "mismatch_root"), "mismatch-run-01", cfg, bundle, plan, rawTOML, overheadTrialOpts{
		t0: cur + 100_000_000, durNS: 51_000_000, collectorID: "linux-resource.v2",
		withSamples: true, withObserver: true, withBoundary: true, withPeriodic: true,
		answerSuffix: " [altered]",
	})

	return extOverheadFixtures{
		ExtClosed: extClosed, ExtConditional: extCond, ExtNativeTools: extNT, ExtV1: extV1,
		ExtLiveTotalV2: tcRoot, OverheadV1: ov1, OverheadV2: ov2, OverheadV3: ov3,
		OverheadV3NoBind: ov3NB, OverheadTotal: ovTotal, OverheadFail: ovFail,
		TargetRun: targetRun, MismatchTarget: mismatchTarget,
	}
}
