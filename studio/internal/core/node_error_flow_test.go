package core

import (
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/remote"
	"strings"
	"testing"
)

func TestNodeEventErrorUnwrappingAndRemoteNormalization(t *testing.T) {
	for _, tc := range []struct {
		err              error
		wantCode, reason string
	}{
		{fmt.Errorf("pairing: %w", remote.ErrPairingExpired), "conflict", "request_rejected"},
		{fmt.Errorf("pairing: %w", remote.ErrPairingRejected), "conflict", "request_rejected"},
		{fmt.Errorf("dial: %w", remote.ErrPeerOffline), "node_offline", ""},
		{fmt.Errorf("dial: %w", remote.ErrNodeOffline), "node_offline", ""},
		{fmt.Errorf("close: %w", remote.ErrTunnelNotFound), "not_found", ""},
		{fmt.Errorf("auth: %w", remote.ErrUnauthorized), "unauthorized", ""},
		{fmt.Errorf("check: %w", remote.ErrCLIOutdated), "cli_outdated", ""},
		{fmt.Errorf("meta: %w", remote.ErrPlatformUnknown), "node_platform_unknown", ""},
		{fmt.Errorf("alloc: %w", remote.ErrTunnelPortExhaust), "tunnel_port_exhausted", ""},
		{fmt.Errorf("bad workspace: %w", remote.ErrInvalidWorkspace), "invalid_request", ""},
		{fmt.Errorf("bad endpoint: %w", remote.ErrInvalidNodeEndpoint), "invalid_request", ""},
		{fmt.Errorf("bad option: %w", remote.ErrInvalidOption), "invalid_request", ""},
	} {
		got := nodeEventError(tc.err)
		if got == nil || got.Code != tc.wantCode || (tc.reason != "" && got.Details["reason"] != tc.reason) {
			t.Fatalf("nodeEventError(%v) = %+v, want (%q, %q)", tc.err, got, tc.wantCode, tc.reason)
		}
	}

	rpcGot := nodeEventError(fmt.Errorf("remote call failed: %w", &remote.RPCError{
		Code: "engine_exited", Message: "\x1b[31mservice exited with token hf_secret98765\x1b[0m",
		Details: map[string]any{"log_tail": "line1\nhttps://user:pass@example.com/model.gguf", "port": 48860},
	}))
	if rpcGot == nil || rpcGot.Code != "engine_exited" || strings.Contains(rpcGot.Message, "hf_secret98765") || strings.Contains(rpcGot.Message, "\x1b") {
		t.Fatalf("unexpected/unsanitized RPCError: %+v", rpcGot)
	}
	if tail, _ := rpcGot.Details["log_tail"].(string); !strings.Contains(tail, "https://[REDACTED]@example.com/model.gguf") || strings.Contains(tail, "user:pass") {
		t.Fatalf("RPCError details not sanitized: %+v", rpcGot.Details)
	}

	for _, tc := range []struct {
		err                          error
		wantCode, wantSub, forbidSub string
	}{
		{fmt.Errorf("SSH handshake: %w (ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain, proxy https://bob:hunter2@proxy.local:8080)", remote.ErrUnauthorized), "unauthorized", "unable to authenticate", "hunter2"},
		{fmt.Errorf("SSH dial: proxy https://bob:hunter2@proxy.local:8080 connection reset"), "remote_rpc_failed", "connection reset", "hunter2"},
	} {
		got := nodeEventError(tc.err)
		detail, _ := got.Details["detail"].(string)
		if got == nil || got.Code != tc.wantCode || !strings.Contains(detail, tc.wantSub) || strings.Contains(detail, tc.forbidSub) {
			t.Fatalf("nodeEventError(%v) = %+v detail=%q", tc.err, got, detail)
		}
	}

	rawClean, _ := json.Marshal(map[string]any{"task_id": "job-1", "state": "failed", "error": "model_context_unsupported"})
	if cleanTask, err := decodeRemoteTask(rawClean); err != nil || cleanTask.Error == nil || cleanTask.Error.Code != "model_context_unsupported" {
		t.Fatalf("expected clean snake_case remote error code, got task=%+v err=%v", cleanTask, err)
	}
	rawDirty, _ := json.Marshal(map[string]any{"task_id": "job-2", "state": "failed", "error": "RuntimeError: CUDA out of memory (Bearer sk-topsecret123)"})
	dirtyTask, err := decodeRemoteTask(rawDirty)
	if err != nil || dirtyTask.Error == nil || dirtyTask.Error.Code != "remote_rpc_failed" {
		t.Fatalf("expected non-snake_case remote error mapped to remote_rpc_failed, got task=%+v err=%v", dirtyTask, err)
	}
	if d, _ := dirtyTask.Error.Details["detail"].(string); !strings.Contains(d, "RuntimeError: CUDA out of memory") || strings.Contains(d, "sk-topsecret123") {
		t.Fatalf("expected sanitized remote diagnostic detail, got %q", d)
	}
}

func TestDetectServiceExitHintMetalFalsePositiveAndRealOOM(t *testing.T) {
	normalMetalAndBadFlag := []string{
		"ggml_metal_init: allocating", "ggml_metal_init: picking default device: Apple M3 Max",
		"llama_kv_cache_init: Metal KV buffer size = 512.00 MiB",
		"ggml_backend_metal_buffer_type_alloc_buffer: allocated buffer, size = 2048.00 MiB",
		"loading model bloom-7b1-q4_k_m.gguf", "error: invalid argument: --unknown-flag",
	}
	if got := detectServiceExitHint(normalMetalAndBadFlag); got != "" {
		t.Fatalf("expected empty hint on normal Metal init + unrelated flag error, got %q", got)
	}
	for _, tc := range []struct {
		lines []string
		want  string
	}{
		{[]string{"[METAL] Command buffer execution failed: Insufficient Memory (00000008:kIOGPUCommandBufferCallbackErrorOutOfMemory)"}, ExitHintOOM},
		{[]string{"ggml_backend_metal_buffer_type_alloc_buffer: error: failed to allocate buffer, size = 16384.00 MiB"}, ExitHintOOM},
		{[]string{"ggml_metal_graph_compute: metal failed to allocate memory"}, ExitHintOOM},
		{[]string{"RuntimeError: [metal::malloc] Attempting to allocate 34359738368 bytes which is greater than the maximum allowed buffer size"}, ExitHintOOM},
		{[]string{"CUDA error: out of memory"}, ExitHintOOM},
		{[]string{"vk::Device::allocateMemory: ErrorOutOfDeviceMemory (VK_ERROR_OUT_OF_DEVICE_MEMORY)"}, ExitHintOOM},
		{[]string{"OSError: [Errno 48] Address already in use"}, ExitHintPortInUse},
	} {
		if got := detectServiceExitHint(tc.lines); got != tc.want {
			t.Fatalf("detectServiceExitHint(%q) = %q, want %q", tc.lines, got, tc.want)
		}
	}
}
