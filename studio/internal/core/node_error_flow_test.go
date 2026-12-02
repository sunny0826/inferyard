package core

import (
	"encoding/json"
	"fmt"
	"inferyard/studio/internal/remote"
	"strings"
	"testing"
)

func TestNodeEventErrorUnwrappingAndRemoteNormalization(t *testing.T) {
	cases := []struct {
		err      error
		wantCode string
		reason   string
	}{
		{fmt.Errorf("pairing: %w", remote.ErrHostKeyRejected), "conflict", "request_rejected"},
		{fmt.Errorf("pairing: %w", remote.ErrPairingExpired), "conflict", "request_rejected"},
		{fmt.Errorf("pairing: %w", remote.ErrPairingRejected), "conflict", "request_rejected"},
		{fmt.Errorf("dial: %w", remote.ErrPeerOffline), "node_offline", ""},
		{fmt.Errorf("dial: %w", remote.ErrNodeOffline), "node_offline", ""},
		{fmt.Errorf("close: %w", remote.ErrTunnelNotFound), "not_found", ""},
		{fmt.Errorf("auth: %w", remote.ErrUnauthorized), "unauthorized", ""},
		{fmt.Errorf("ssh: %w", remote.ErrHostKeyChanged), "host_key_changed", ""},
		{fmt.Errorf("check: %w", remote.ErrCLIOutdated), "cli_outdated", ""},
		{fmt.Errorf("meta: %w", remote.ErrPlatformUnknown), "node_platform_unknown", ""},
		{fmt.Errorf("alloc: %w", remote.ErrTunnelPortExhaust), "tunnel_port_exhausted", ""},
		{fmt.Errorf("ssh flag -o ProxyCommand: %w", remote.ErrInvalidSSHCommand), "invalid_request", ""},
		{fmt.Errorf("bad workspace: %w", remote.ErrInvalidWorkspace), "invalid_request", ""},
		{fmt.Errorf("bad endpoint: %w", remote.ErrInvalidNodeEndpoint), "invalid_request", ""},
		{fmt.Errorf("bad option: %w", remote.ErrInvalidOption), "invalid_request", ""},
	}
	for _, tc := range cases {
		got := nodeEventError(tc.err)
		if got == nil || got.Code != tc.wantCode {
			t.Fatalf("nodeEventError(%v) = %+v, want code %q", tc.err, got, tc.wantCode)
		}
		if tc.reason != "" && got.Details["reason"] != tc.reason {
			t.Fatalf("nodeEventError(%v) reason = %v, want %q", tc.err, got.Details["reason"], tc.reason)
		}
	}

	wrappedRPC := fmt.Errorf("remote call failed: %w", &remote.RPCError{
		Code:    "engine_exited",
		Message: "\x1b[31mservice exited with token hf_secret98765\x1b[0m",
		Details: map[string]any{
			"log_tail": "line1\nhttps://user:pass@example.com/model.gguf",
			"port":     48860,
		},
	})
	rpcGot := nodeEventError(wrappedRPC)
	if rpcGot == nil || rpcGot.Code != "engine_exited" {
		t.Fatalf("unexpected RPCError mapping: %+v", rpcGot)
	}
	if strings.Contains(rpcGot.Message, "hf_secret98765") || strings.Contains(rpcGot.Message, "\x1b") {
		t.Fatalf("RPCError message was not sanitized: %q", rpcGot.Message)
	}
	if tail, _ := rpcGot.Details["log_tail"].(string); !strings.Contains(tail, "https://[REDACTED]@example.com/model.gguf") || strings.Contains(tail, "user:pass") {
		t.Fatalf("RPCError details not sanitized: %+v", rpcGot.Details)
	}

	sshHandshakeAuthErr := fmt.Errorf(
		"SSH handshake: %w (ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey], no supported methods remain, proxy https://bob:hunter2@proxy.local:8080)",
		remote.ErrUnauthorized,
	)
	authGot := nodeEventError(sshHandshakeAuthErr)
	if authGot == nil || authGot.Code != "unauthorized" {
		t.Fatalf("expected unauthorized for SSH handshake auth failure, got %+v", authGot)
	}
	authDetail, _ := authGot.Details["detail"].(string)
	if !strings.Contains(authDetail, "unable to authenticate") || strings.Contains(authDetail, "hunter2") {
		t.Fatalf("expected sanitized SSH handshake detail on unauthorized, got %q", authDetail)
	}

	sshErr := fmt.Errorf("SSH dial: proxy https://bob:hunter2@proxy.local:8080 connection reset")
	fallbackGot := nodeEventError(sshErr)
	if fallbackGot == nil || fallbackGot.Code != "remote_rpc_failed" {
		t.Fatalf("unexpected fallback error: %+v", fallbackGot)
	}
	detail, _ := fallbackGot.Details["detail"].(string)
	if !strings.Contains(detail, "connection reset") || strings.Contains(detail, "hunter2") {
		t.Fatalf("unexpected fallback detail: %q", detail)
	}

	cleanRecord := map[string]any{"task_id": "job-1", "state": "failed", "error": "model_context_unsupported"}
	rawClean, _ := json.Marshal(cleanRecord)
	cleanTask, err := decodeRemoteTask(rawClean)
	if err != nil || cleanTask.Error == nil || cleanTask.Error.Code != "model_context_unsupported" {
		t.Fatalf("expected clean snake_case remote error code, got task=%+v err=%v", cleanTask, err)
	}

	dirtyRecord := map[string]any{"task_id": "job-2", "state": "failed", "error": "RuntimeError: CUDA out of memory (Bearer sk-topsecret123)"}
	rawDirty, _ := json.Marshal(dirtyRecord)
	dirtyTask, err := decodeRemoteTask(rawDirty)
	if err != nil || dirtyTask.Error == nil || dirtyTask.Error.Code != "remote_rpc_failed" {
		t.Fatalf("expected non-snake_case remote error mapped to remote_rpc_failed, got task=%+v err=%v", dirtyTask, err)
	}
	dirtyDetail, _ := dirtyTask.Error.Details["detail"].(string)
	if !strings.Contains(dirtyDetail, "RuntimeError: CUDA out of memory") || strings.Contains(dirtyDetail, "sk-topsecret123") {
		t.Fatalf("expected sanitized remote diagnostic detail, got %q", dirtyDetail)
	}
}

func TestDetectServiceExitHintMetalFalsePositiveAndRealOOM(t *testing.T) {
	normalMetalAndBadFlag := []string{
		"ggml_metal_init: allocating",
		"ggml_metal_init: picking default device: Apple M3 Max",
		"llama_kv_cache_init: Metal KV buffer size = 512.00 MiB",
		"ggml_backend_metal_buffer_type_alloc_buffer: allocated buffer, size = 2048.00 MiB",
		"loading model bloom-7b1-q4_k_m.gguf",
		"error: invalid argument: --unknown-flag",
	}
	if got := detectServiceExitHint(normalMetalAndBadFlag); got != "" {
		t.Fatalf("expected empty hint on normal Metal init + unrelated flag error, got %q", got)
	}

	for _, oomLines := range [][]string{
		{"[METAL] Command buffer execution failed: Insufficient Memory (00000008:kIOGPUCommandBufferCallbackErrorOutOfMemory)"},
		{"ggml_backend_metal_buffer_type_alloc_buffer: error: failed to allocate buffer, size = 16384.00 MiB"},
		{"ggml_metal_graph_compute: metal failed to allocate memory"},
		{"RuntimeError: [metal::malloc] Attempting to allocate 34359738368 bytes which is greater than the maximum allowed buffer size"},
		{"CUDA error: out of memory"},
		{"vk::Device::allocateMemory: ErrorOutOfDeviceMemory (VK_ERROR_OUT_OF_DEVICE_MEMORY)"},
	} {
		if got := detectServiceExitHint(oomLines); got != ExitHintOOM {
			t.Fatalf("detectServiceExitHint(%q) = %q, want %q", oomLines, got, ExitHintOOM)
		}
	}

	if got := detectServiceExitHint([]string{"OSError: [Errno 48] Address already in use"}); got != ExitHintPortInUse {
		t.Fatalf("expected %q for EADDRINUSE, got %q", ExitHintPortInUse, got)
	}
}
