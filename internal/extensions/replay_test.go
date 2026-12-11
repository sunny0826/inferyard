package extensions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/reporting"
)

func TestReplayExtensionAllProtocolsVerifyAndParity(t *testing.T) {
	ctx := context.Background()
	polDig, _ := canonicalDigest(DefaultGuardPolicy())
	sha := resolveSourceIdentity("", DefaultToolVersion)
	env := mockLinuxEnv()
	envID := buildGuardEnvIdentity(env)

	closedSpec := map[string]any{
		"schema_version": int64(3), "definition": "closed_concurrency.v1",
		"case_ids": []string{"a", "b"}, "concurrency": int64(2), "server_slots": int64(2),
		"timeout_seconds": 1.0, "drain_timeout_seconds": 0.1, "max_wall_seconds": 3.0,
		"latency_limit_ms": 100.0, "require_quality": true,
		"max_dispatch_delay_ns": int64(1_000_000_000), "max_client_cpu_fraction": 0.5,
	}
	closedPkt := map[string]any{
		"spec": closedSpec, "evidence_kind": "fixture",
		"rows": []map[string]any{
			{"case_id": "a", "request_id": "r1", "slot_id": int64(0), "send_ns": int64(10), "end_ns": int64(50), "drain_end_ns": int64(55), "state": "completed", "protocol_complete": true, "quality_pass": true, "idle_confirmed": true, "dispatch_delay_ns": int64(1)},
			{"case_id": "b", "request_id": "r2", "slot_id": int64(1), "send_ns": int64(10), "end_ns": int64(60), "drain_end_ns": int64(65), "state": "completed", "protocol_complete": true, "quality_pass": false, "idle_confirmed": true, "dispatch_delay_ns": int64(1)},
		},
	}

	ntCases := []map[string]any{{
		"case_id": "t-add", "prompt": "2+3", "expected_tool": "add",
		"expected_arguments": map[string]any{"a": int64(2), "b": int64(3)}, "expected_final": "5",
	}}
	ntSpec := map[string]any{
		"schema_version": int64(3), "definition": "native_tools.v1", "cases": ntCases,
		"timeout_seconds": 10.0, "max_calls": int64(4), "max_rounds": int64(4), "track": "capability_diagnostic",
	}
	argsJSON, _ := json.Marshal(map[string]int{"a": 2, "b": 3})
	ntPkt := map[string]any{
		"spec": ntSpec, "evidence_kind": "fixture",
		"rows": []map[string]any{{
			"case_id": "t-add", "state": "completed", "error": nil,
			"replies": []any{
				map[string]any{"choices": []any{map[string]any{"index": int64(0), "finish_reason": "tool_calls", "message": map[string]any{
					"role": "assistant", "content": nil,
					"tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "add", "arguments": string(argsJSON)}}},
				}}}},
				map[string]any{"choices": []any{map[string]any{"index": int64(0), "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": "5"}}}},
			},
			"executions": []map[string]any{{"tool_call_id": "c1", "name": "add", "arguments": map[string]any{"a": int64(2), "b": int64(3)}, "result": int64(5)}},
			"checks":     map[string]any{"selection": true, "arguments": true, "execution": true, "final_answer": true, "all_pass": true},
		}},
	}

	makeTotalPkt := func(defn string) map[string]any {
		isV2 := defn == "total_observer_control.v2"
		sp := map[string]any{
			"schema_version": int64(3), "definition": defn, "case_ids": []string{"c1"},
			"tolerance_ratio": 0.1, "max_wall_seconds": 60.0, "max_guard_gap_ns": int64(10_000_000_000),
			"tool_source_sha256": sha, "config_sha256": sha, "bundle_sha256": sha, "guardian_policy_sha256": polDig,
		}
		if isV2 {
			sp["trial_plan_path"] = "/tmp/plan.json"
			sp["trial_plan_sha256"] = sha
			sp["trial_id"] = "t1"
		}
		pHash, _ := canonicalDigest(sp)
		arms := make([]map[string]any, 4)
		for i, mode := range TotalControlOrder {
			cov := []string{}
			if mode == "on" {
				cov = TotalControlCoverage(isV2)
			}
			arm := map[string]any{
				"mode": mode, "client_pid": int64(100), "clock_id": "boot:CLOCK_MONOTONIC",
				"begin_ns": int64(1000 + i*1000), "after_close_ns": int64(1500 + i*1000),
				"finalized": true, "protocol_sha256": pHash, "coverage": cov,
				"tool_source_sha256": sha, "config_sha256": sha, "bundle_sha256": sha,
				"requests": []map[string]any{{"case_id": "c1", "state": "completed", "duration_ns": int64(100), "output_sha256": sha}},
			}
			if isV2 {
				arm["measurement_path"] = "run_trial.v1"
				arm["trial_plan_sha256"] = sha
			}
			arms[i] = arm
		}
		return map[string]any{
			"spec": sp, "evidence_kind": "fixture", "rows": arms,
			"guard": map[string]any{
				"pid": int64(200), "clock_id": "boot:CLOCK_MONOTONIC", "policy_sha256": polDig,
				"samples": []map[string]any{
					{"monotonic_ns": int64(500), "safe": true, "environment_identity": envID},
					{"monotonic_ns": int64(5500), "safe": true, "environment_identity": envID},
				},
			},
		}
	}

	packets := map[string]map[string]any{
		"closed_concurrency.v1":     closedPkt,
		"native_tools.v1":           ntPkt,
		"total_observer_control.v1": makeTotalPkt("total_observer_control.v1"),
		"total_observer_control.v2": makeTotalPkt("total_observer_control.v2"),
	}

	for name, pkt := range packets {
		t.Run(name, func(t *testing.T) {
			pktPath := filepath.Join(t.TempDir(), "packet.json")
			raw, _ := canonicaljson.MarshalCompact(pkt)
			mustWriteFile(t, pktPath, raw)

			goRes := ReplayExtension(ctx, ReplayOptions{PacketPath: pktPath, OutDir: filepath.Join(t.TempDir(), "go-rep")})
			if goRes.ExitCode != 0 || goRes.Status != "software_verified" || goRes.EvidenceDir == nil {
				t.Fatalf("ReplayExtension(%s) failed: %+v", name, goRes)
			}
			verified, err := reporting.VerifyExtensionPacket(ctx, *goRes.EvidenceDir, nil)
			if err != nil {
				t.Fatalf("VerifyExtensionPacket(%s) failed: %v", name, err)
			}
			pyOut := filepath.Join(t.TempDir(), "py-rep")
			pyCode, pyPayload := runPyExtCLI(t, "extension", "replay", "--packet", pktPath, "--out", pyOut)
			if pyCode != 0 {
				t.Fatalf("python replay(%s) failed: %d %v", name, pyCode, pyPayload)
			}
			pyBytes, _ := canonicaljson.MarshalCompact(pyPayload["details"])
			assertJSONParity(t, name+" replay summary", goRes.Details, pyBytes)
			assertJSONParity(t, name+" verified summary", verified, pyBytes)
		})
	}

	t.Run("rejects_live_fixture_import", func(t *testing.T) {
		livePkt := deepCopyMap(closedPkt)
		livePkt["evidence_kind"] = "live"
		pktPath := filepath.Join(t.TempDir(), "live.json")
		raw, _ := canonicaljson.MarshalCompact(livePkt)
		mustWriteFile(t, pktPath, raw)
		res := ReplayExtension(ctx, ReplayOptions{PacketPath: pktPath, OutDir: filepath.Join(t.TempDir(), "out")})
		if res.ExitCode != 4 || len(res.Limitations) == 0 || res.Limitations[0] != "offline_import_cannot_grant_live_qualification" {
			t.Fatalf("expected offline_import_cannot_grant_live_qualification, got %+v", res)
		}
	})

	t.Run("rejects_symlink_output_dir", func(t *testing.T) {
		if goruntime.GOOS == "windows" {
			t.Skip("symlink test skipped on Windows")
		}
		pktPath := filepath.Join(t.TempDir(), "pkt.json")
		raw, _ := canonicaljson.MarshalCompact(closedPkt)
		mustWriteFile(t, pktPath, raw)
		linkOut := filepath.Join(t.TempDir(), "link-out")
		if err := os.Symlink(filepath.Join(t.TempDir(), "real"), linkOut); err != nil {
			t.Fatal(err)
		}
		res := ReplayExtension(ctx, ReplayOptions{PacketPath: pktPath, OutDir: linkOut})
		if res.ExitCode != 4 || res.Status != "error" {
			t.Fatalf("expected symlink rejection on replay, got %+v", res)
		}
	})
}
