package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/extensions"
)

func buildEngineFitAndExtFixtures(t *testing.T, base string) map[string]string {
	t.Helper()
	efBase := map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "definition": "engine_fit_plan.v1",
		"model": map[string]any{"path": "/m/q", "files": []any{map[string]any{"path": "config.json", "size": int64(128), "mtime_ns": int64(1700000000000000000)}}},
		"host": map[string]any{"platform": "Linux", "sha256": strings.Repeat("a", 64)},
		"engines": []any{"vllm"}, "cases": []any{map[string]any{"id": "c1", "prompt": "1+1?"}},
		"parameters": map[string]any{
			"max_tokens": int64(64), "temperature": int64(0), "repetitions": int64(1),
			"request_timeout_seconds": int64(30), "min_free_memory_bytes": int64(256) << 20, "min_free_disk_bytes": int64(256) << 20,
		},
		"request_count": int64(1), "max_request_wall_seconds": int64(30),
	}
	efPlanID, err := canonicaljson.Digest(efBase, true)
	if err != nil {
		t.Fatal(err)
	}
	efp := cloneMapJSON(t, efBase)
	efp["plan_id"] = efPlanID
	efPF := filepath.Join(base, "ef.json")
	mustWriteCanonicalJSON(t, efPF, efp)
	efPD := filepath.Join(base, "ef_pd")
	mustWriteCanonicalJSON(t, filepath.Join(efPD, "plan.json"), efp)
	efr := []any{map[string]any{
		"request_id": "r000001", "case_id": "c1", "status": "completed", "reason": nil,
		"response": map[string]any{
			"text": "2", "finish_reason": "stop", "elapsed_ms": 50.0, "first_content_ms": 10.0,
			"prompt_tokens": int64(5), "completion_tokens": int64(2), "usage_missing_reason": nil,
		},
	}}
	idle := map[string]any{
		"idle": true, "source": "/metrics",
		"values": []any{
			map[string]any{"metric": "vllm:num_requests_running", "labels": map[string]any{"model_name": "m"}, "value": int64(0)},
			map[string]any{"metric": "vllm:num_requests_waiting", "labels": map[string]any{"model_name": "m"}, "value": int64(0)},
		},
	}
	cnt := map[string]any{"planned": int64(1), "completed": int64(1), "failed": int64(0), "invalid": int64(0), "cancelled": int64(0), "not_executed": int64(0)}
	efRun := map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "definition": "engine_fit_run.v1",
		"run_id": "ef1", "plan_id": efPlanID, "engine": "vllm", "diagnostic": true,
		"performance_comparison_qualified": false, "completeness": "complete", "stop_reason": nil,
		"binding": map[string]any{
			"pid": int64(42), "start_ticks": int64(99), "origin": "http://127.0.0.1:8080",
			"address": "127.0.0.1", "port": int64(8080), "executable_sha256": strings.Repeat("b", 64),
			"argv_sha256": strings.Repeat("c", 64), "listener_inode": "123",
			"model_binding": map[string]any{"engine": "vllm", "path": "/m/q", "device": int64(1), "inode": int64(2), "source": "verified_startup_directory_identity"},
		},
		"service": map[string]any{
			"engine": "vllm", "version": "1.0", "served_model": "q", "version_source": "/version",
			"measurement_source_sha256": strings.Repeat("e", 64), "idle_before": idle,
		},
		"resources": []any{map[string]any{
			"phase": "before_run", "memory_available_bytes": int64(6_000_000_000),
			"process_tree_rss_bytes": int64(900_000_000), "process_tree_cpu_seconds": 0.5,
			"process_count": int64(1), "scope": map[string]any{"collector": "psutil", "pid": int64(42)},
			"missing_reasons": map[string]any{}, "temperature_samples": []any{},
			"temperature_missing_reason": "unavailable", "idle": idle, "disk_free_bytes": int64(40_000_000_000),
		}},
		"counts": cnt, "limitations": []any{"diagnostic_only_no_performance_qualification"},
	}
	sealEF := func(d, mdef string) {
		_ = os.MkdirAll(d, 0o755)
		blobs := map[string][]byte{
			"plan.json": mustCanonicalBytes(t, efp), "run.json": mustCanonicalBytes(t, efRun), "requests.json": mustCanonicalBytes(t, efr),
		}
		if strings.HasSuffix(mdef, ".v2") {
			blobs["report.html"] = []byte("<html/>\n")
		}
		files := map[string]any{}
		for k, v := range blobs {
			_ = os.WriteFile(filepath.Join(d, k), v, 0o600)
			files[k] = evidence.SHA256Bytes(v)
		}
		mustWriteCanonicalJSON(t, filepath.Join(d, "manifest.json"), map[string]any{
			"schema_version": int64(evidence.SchemaVersion), "definition": mdef, "kind": "run", "files": files,
		})
	}
	efS, efL := filepath.Join(base, "ef_s"), filepath.Join(base, "ef_l")
	sealEF(efS, "engine_fit_manifest.v3")
	sealEF(efL, "engine_fit_manifest.v2")
	efCK := filepath.Join(base, "ef_ck")
	mustWriteCanonicalJSON(t, filepath.Join(efCK, "plan.json"), efp)
	ckRun := cloneMapJSON(t, efRun)
	ckRun["completeness"], ckRun["stop_reason"] = "incomplete", "run_in_progress"
	ckRun["counts"] = map[string]any{"planned": int64(1), "completed": int64(0), "failed": int64(0), "invalid": int64(0), "cancelled": int64(0), "not_executed": int64(1)}
	mustWriteCanonicalJSON(t, filepath.Join(efCK, "checkpoint.json"), map[string]any{"definition": "engine_fit_checkpoint.v1", "run": ckRun})
	mustWriteCanonicalJSON(t, filepath.Join(efCK, "requests.json"), []any{map[string]any{"request_id": "r000001", "case_id": "c1", "status": "not_executed", "reason": "not_started", "response": nil}})

	extDir, _, err := extensions.SavePacket(filepath.Join(base, "ext_c"), map[string]any{
		"spec": map[string]any{
			"schema_version": int64(evidence.SchemaVersion), "definition": "closed_concurrency.v1",
			"case_ids": []any{"a"}, "concurrency": int64(1), "server_slots": int64(2),
			"timeout_seconds": int64(1), "drain_timeout_seconds": 0.1, "max_wall_seconds": int64(3),
			"latency_limit_ms": int64(100), "require_quality": true,
			"max_dispatch_delay_ns": int64(1_000_000_000), "max_client_cpu_fraction": 0.5,
		},
		"rows": []any{map[string]any{
			"case_id": "a", "request_id": "a", "slot_id": int64(0), "send_ns": int64(1),
			"end_ns": int64(101), "drain_end_ns": int64(101), "state": "completed",
			"protocol_complete": true, "quality_pass": true, "idle_confirmed": true, "dispatch_delay_ns": int64(1),
		}},
		"evidence_kind": "fixture",
	}, "fixture", strings.Repeat("2", 64))
	if err != nil {
		t.Fatalf("extensions.SavePacket: %v", err)
	}
	return map[string]string{
		"ef_pf": efPF, "ef_pd": efPD, "ef_s": efS, "ef_ck": efCK, "ef_l": efL, "ext": extDir,
	}
}
