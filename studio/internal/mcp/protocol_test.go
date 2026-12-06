package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"inferyard/studio/internal/core"
)

func TestProtocolInitializeAndNegotiation(t *testing.T) {
	h := NewHandler(nil)

	// Supported version is echoed back.
	reply, isInit, ver := h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	if !isInit || ver != "2025-03-26" {
		t.Fatalf("expected init with 2025-03-26, got isInit=%v ver=%q", isInit, ver)
	}
	var resp map[string]any
	if err := json.Unmarshal(reply, &resp); err != nil {
		t.Fatalf("unmarshal reply: %v", err)
	}
	result := resp["result"].(map[string]any)
	if result["protocolVersion"] != "2025-03-26" {
		t.Fatalf("unexpected protocolVersion: %v", result["protocolVersion"])
	}
	info := result["serverInfo"].(map[string]any)
	if info["name"] != ServerName {
		t.Fatalf("unexpected serverInfo.name: %v", info["name"])
	}

	// Unsupported version falls back to DefaultProtocolVersion.
	_, isInit, ver = h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`))
	if !isInit || ver != DefaultProtocolVersion {
		t.Fatalf("expected fallback to %s, got %s", DefaultProtocolVersion, ver)
	}

	// Notifications return nil.
	notifReply, _, _ := h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if notifReply != nil {
		t.Fatalf("expected nil reply for notification, got %s", string(notifReply))
	}
}

func TestProtocolToolsCatalogIntegrity(t *testing.T) {
	h := NewHandler(nil)
	tools := h.Tools()
	if len(tools) < 40 {
		t.Fatalf("expected comprehensive tool catalog, got only %d tools", len(tools))
	}
	seen := map[string]bool{}
	destructiveChecked := map[string]bool{
		"asset_delete":      false,
		"workspace_cleanup": false,
		"node_remove":       false,
		"services_stop_all": false,
	}
	for _, tool := range tools {
		if tool.Name == "" {
			t.Fatal("tool with empty name")
		}
		if seen[tool.Name] {
			t.Fatalf("duplicate tool name: %s", tool.Name)
		}
		seen[tool.Name] = true
		if tool.Description == "" {
			t.Fatalf("tool %s missing description", tool.Name)
		}
		if tool.InputSchema["type"] != "object" {
			t.Fatalf("tool %s inputSchema.type must be object", tool.Name)
		}
		if _, ok := destructiveChecked[tool.Name]; ok {
			destructiveChecked[tool.Name] = true
			if tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint {
				t.Fatalf("tool %s must have destructiveHint=true", tool.Name)
			}
			props := tool.InputSchema["properties"].(map[string]any)
			if _, hasConfirm := props["confirm"]; !hasConfirm {
				t.Fatalf("destructive tool %s must require confirm parameter", tool.Name)
			}
		}
	}
	for name, found := range destructiveChecked {
		if !found {
			t.Fatalf("expected destructive tool %s to be registered", name)
		}
	}
}

func TestProtocolErrorsAndBatch(t *testing.T) {
	h := NewOfflineHandler("test offline")

	// Parse error.
	raw, _, _ := h.HandlePayload(context.Background(), []byte(`{not-json`))
	var errResp rpcResponse
	if err := json.Unmarshal(raw, &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != -32700 {
		t.Fatalf("expected -32700 parse error, got %s", string(raw))
	}

	// Unknown method.
	raw, _, _ = h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"unknown/method"}`))
	if err := json.Unmarshal(raw, &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != -32601 {
		t.Fatalf("expected -32601 method not found, got %s", string(raw))
	}

	// Unknown tool.
	raw, _, _ = h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"does_not_exist"}}`))
	if err := json.Unmarshal(raw, &errResp); err != nil || errResp.Error == nil || errResp.Error.Code != -32602 {
		t.Fatalf("expected -32602 unknown tool, got %s", string(raw))
	}

	// Offline tool call yields structured studio_not_running tool error (not JSON-RPC crash).
	raw, _, _ = h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"studio_status"}}`))
	var callResp map[string]any
	if err := json.Unmarshal(raw, &callResp); err != nil {
		t.Fatalf("unmarshal offline tool call: %v", err)
	}
	result := callResp["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("expected isError=true for offline call, got %v", result)
	}

	// Batch containing ping + notification + tools/list.
	batchReq := []byte(`[{"jsonrpc":"2.0","id":10,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":11,"method":"tools/list"}]`)
	raw, _, _ = h.HandlePayload(context.Background(), batchReq)
	var batchResp []map[string]any
	if err := json.Unmarshal(raw, &batchResp); err != nil {
		t.Fatalf("unmarshal batch response: %v (%s)", err, string(raw))
	}
	if len(batchResp) != 2 {
		t.Fatalf("expected 2 responses in batch (notification omitted), got %d", len(batchResp))
	}
}

func TestStructuredContentPreserves64BitIntegers(t *testing.T) {
	const exactNS = "1796553443533469123"
	h := NewHandler(nil)
	h.service = newTestCoreService(t)
	h.index["test_big_int"] = Tool{
		Meta: ToolMeta{Name: "test_big_int", Description: "test", InputSchema: objSchema(nil)},
		Handler: func(_ context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			return map[string]any{"st_mtime_ns": int64(1796553443533469123)}, nil
		},
	}
	raw, _, _ := h.HandlePayload(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"test_big_int"}}`))
	if !bytes.Contains(raw, []byte(`"structuredContent":{"st_mtime_ns":`+exactNS+`}`)) {
		t.Fatalf("structuredContent lost 64-bit integer precision: %s", string(raw))
	}
}
