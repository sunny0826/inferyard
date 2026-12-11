package reporting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const (
	extBootID  = "boot-parity-001"
	extClockID = extBootID + ":CLOCK_MONOTONIC"
)

var extToolSHA = strings.Repeat("d", 64)

func extEnvSnap() map[string]any {
	return map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "6.8.0-parity",
		"os_release": map[string]any{"ID": "parity", "VERSION_ID": "1"},
		"cpu_flags":  []any{"avx2"}, "scaling_driver": "acpi-cpufreq",
		"cpu_model": "Parity CPU", "logical_cpus": int64(4),
		"memory_total_bytes": int64(16) << 30, "ac_online": true,
		"profile": "balanced", "governor": "powersave", "epp": "balance_performance",
		"swap_pages": map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
		"cpu_policies": map[string]any{
			"source": "linux.sysfs.cpufreq.policy.v1", "online_cpus": []any{int64(0), int64(1), int64(2), int64(3)},
			"policies": []any{map[string]any{
				"policy_id": "policy0", "affected_cpus": []any{int64(0), int64(1), int64(2), int64(3)},
				"related_cpus": []any{int64(0), int64(1), int64(2), int64(3)},
				"scaling_driver": "acpi-cpufreq", "scaling_governor": "powersave",
				"energy_performance_preference": "balance_performance",
				"scaling_min_freq": int64(2000000), "scaling_max_freq": int64(4000000),
			}},
		},
	}
}

func sealExtPacketDir(t *testing.T, dir, runID string) {
	t.Helper()
	for _, name := range []string{"events.jsonl", "memory.jsonl", "environment.jsonl", "schedule.jsonl"} {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatalf("create empty %s: %v", name, err)
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	files := make(map[string]any, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == "manifest.json" || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		sha, size, err := evidence.SHA256File(full)
		if err != nil {
			t.Fatalf("sha256 %s: %v", full, err)
		}
		files[name] = map[string]any{
			"sha256":  sha,
			"bytes":   size,
			"derived": name == "summary.json" || name == "report.html" || name == "requests.jsonl",
		}
	}
	manifest := map[string]any{
		"schema_version": int64(evidence.SchemaVersion),
		"run_id":         runID,
		"sealed":         true,
		"files":          files,
	}
	if err := evidence.ValidateManifestDocument(manifest); err != nil {
		t.Fatalf("ValidateManifestDocument(%s): %v", dir, err)
	}
	writeCanonicalFile(t, filepath.Join(dir, "manifest.json"), manifest)
}

func writeSealedExtPacket(t *testing.T, dir, runID, kind, origin string, pkt map[string]any, extra map[string]any) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	for name, doc := range extra {
		writeCanonicalFile(t, filepath.Join(dir, name), doc)
	}
	summary, err := ReduceExtensionPacket(pkt)
	if err != nil {
		t.Fatalf("ReduceExtensionPacket(%s): %v", runID, err)
	}
	writeCanonicalFile(t, filepath.Join(dir, "run.json"), map[string]any{
		"kind":               kind,
		"origin":             origin,
		"tool_source_sha256": extToolSHA,
		"evidence_kind":      pkt["evidence_kind"],
	})
	writeCanonicalFile(t, filepath.Join(dir, "packet.json"), pkt)
	writeCanonicalFile(t, filepath.Join(dir, "summary.json"), summary)
	sealExtPacketDir(t, dir, runID)
	return dir
}

func buildCoreExtPackets(t *testing.T, base string) (closedDir, condDir, ntDir, v1Dir string) {
	t.Helper()
	closedCaseIDs := []any{"a", "b", "c", "d"}
	closedSpec := map[string]any{
		"schema_version": int64(3), "definition": "closed_concurrency.v1", "case_ids": closedCaseIDs,
		"concurrency": int64(2), "server_slots": int64(4), "timeout_seconds": int64(1),
		"drain_timeout_seconds": 0.1, "max_wall_seconds": int64(3), "latency_limit_ms": int64(100),
		"require_quality": true, "max_dispatch_delay_ns": int64(1_000_000_000), "max_client_cpu_fraction": 0.5,
	}
	closedRows := make([]any, len(closedCaseIDs))
	for i, rawC := range closedCaseIDs {
		c := rawC.(string)
		closedRows[i] = map[string]any{
			"case_id": c, "request_id": c, "slot_id": int64(i % 2),
			"send_ns": int64(1 + (i/2)*100), "end_ns": int64(101 + (i/2)*100), "drain_end_ns": int64(101 + (i/2)*100),
			"state": "completed", "protocol_complete": true, "quality_pass": i != 3,
			"idle_confirmed": true, "dispatch_delay_ns": int64(1),
		}
	}
	closedPkt := map[string]any{"spec": closedSpec, "rows": closedRows, "evidence_kind": "fixture"}
	closedDir = writeSealedExtPacket(t, filepath.Join(base, "ext_closed"), "ext-closed-01", "extension_packet.v2", "offline_fixture", closedPkt, nil)
	v1Dir = writeSealedExtPacket(t, filepath.Join(base, "ext_v1"), "ext-v1-01", "extension_packet.v1", "offline_fixture", closedPkt, nil)

	condPkt := map[string]any{
		"spec":          map[string]any{"definition": "conditional_events.v1", "clock_id": "clk-1"},
		"evidence_kind": "fixture",
		"rows": []any{
			map[string]any{
				"kind": "tokens", "source_semantics": "verified_per_token_events", "usage_tokens": int64(3),
				"events": []any{
					map[string]any{"token_index": int64(0), "token_id": int64(10), "clock_id": "clk-1", "monotonic_ns": int64(1_000_000)},
					map[string]any{"token_index": int64(1), "token_id": int64(11), "clock_id": "clk-1", "monotonic_ns": int64(2_000_000)},
					map[string]any{"token_index": int64(2), "token_id": int64(12), "clock_id": "clk-1", "monotonic_ns": int64(4_500_000)},
				},
			},
			map[string]any{
				"kind": "queue", "source_semantics": "verified_server_queue_events",
				"events": []any{
					map[string]any{"event": "enqueued", "request_id": "r1", "clock_id": "clk-1", "monotonic_ns": int64(10_000_000)},
					map[string]any{"event": "execution_started", "request_id": "r1", "clock_id": "clk-1", "monotonic_ns": int64(13_000_000)},
				},
			},
			map[string]any{
				"kind": "startup", "source_semantics": "verified_process_lifecycle_events",
				"start_kind": "cold_process", "os_cache_state": "cold",
				"events": []any{
					map[string]any{"event": "process_started", "pid": int64(42), "process_start_ticks": int64(99), "clock_id": "clk-1", "monotonic_ns": int64(1_000_000_000)},
					map[string]any{"event": "ready", "pid": int64(42), "process_start_ticks": int64(99), "clock_id": "clk-1", "monotonic_ns": int64(2_000_000_000)},
					map[string]any{"event": "first_valid_answer", "pid": int64(42), "process_start_ticks": int64(99), "protocol_complete": true, "clock_id": "clk-1", "monotonic_ns": int64(2_500_000_000)},
				},
			},
			map[string]any{"kind": "tokens", "source_semantics": "chunk_only"},
		},
	}
	condDir = writeSealedExtPacket(t, filepath.Join(base, "ext_cond"), "ext-cond-01", "extension_packet.v2", "offline_fixture", condPkt, nil)

	ntCases := []any{
		map[string]any{"case_id": "t-add", "prompt": "add 2+3", "expected_tool": "add", "expected_arguments": map[string]any{"a": int64(2), "b": int64(3)}, "expected_final": "5"},
		map[string]any{"case_id": "t-look", "prompt": "lookup alpha", "expected_tool": "lookup", "expected_arguments": map[string]any{"key": "alpha"}, "expected_final": "北京"},
	}
	ntDig, err := canonicaljson.Digest(ntCases, true)
	if err != nil {
		t.Fatalf("digest ntCases: %v", err)
	}
	ntSpec := map[string]any{
		"schema_version": int64(3), "definition": "native_tools.v1", "cases": ntCases,
		"timeout_seconds": int64(10), "max_calls": int64(4), "max_rounds": int64(4),
		"track": "reviewed_formal", "content_review_sha256": ntDig,
	}
	makeNTRow := func(cid, tool string, args map[string]any, res any, final string) map[string]any {
		argsJSON, _ := json.Marshal(args)
		r1 := map[string]any{
			"choices": []any{map[string]any{"index": int64(0), "finish_reason": "tool_calls", "message": map[string]any{
				"role": "assistant", "content": nil,
				"tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": tool, "arguments": string(argsJSON)}}},
			}}},
			"usage": map[string]any{"prompt_tokens": int64(5), "completion_tokens": int64(4)},
		}
		r2 := map[string]any{
			"choices": []any{map[string]any{"index": int64(0), "finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": final}}},
			"usage":   map[string]any{"prompt_tokens": int64(9), "completion_tokens": int64(2)},
		}
		return map[string]any{
			"case_id": cid, "state": "completed", "error": nil, "replies": []any{r1, r2},
			"executions": []any{map[string]any{"tool_call_id": "c1", "name": tool, "arguments": args, "result": res}},
			"checks":     map[string]any{"selection": true, "arguments": true, "execution": true, "final_answer": true, "all_pass": true},
		}
	}
	ntPkt := map[string]any{
		"spec":          ntSpec,
		"evidence_kind": "fixture",
		"rows": []any{
			makeNTRow("t-add", "add", map[string]any{"a": int64(2), "b": int64(3)}, int64(5), "5"),
			makeNTRow("t-look", "lookup", map[string]any{"key": "alpha"}, "北京", "北京"),
		},
	}
	ntDir = writeSealedExtPacket(t, filepath.Join(base, "ext_nt"), "ext-nt-01", "extension_packet.v2", "offline_fixture", ntPkt, nil)
	return closedDir, condDir, ntDir, v1Dir
}
