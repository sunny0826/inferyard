package mcp

import (
	"context"
	"encoding/json"
	"testing"
)

func callTool(t *testing.T, h *Handler, name string, args map[string]any) (map[string]any, bool) {
	t.Helper()
	reqObj := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}
	rawReq, err := json.Marshal(reqObj)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	rawResp, _, _ := h.HandlePayload(context.Background(), rawReq)
	var envelope struct {
		Result map[string]any `json:"result"`
		Error  *rpcError      `json:"error"`
	}
	if err := json.Unmarshal(rawResp, &envelope); err != nil {
		t.Fatalf("unmarshal response for %s: %v (%s)", name, err, string(rawResp))
	}
	if envelope.Error != nil {
		t.Fatalf("unexpected JSON-RPC error for %s: %+v", name, envelope.Error)
	}
	isErr, _ := envelope.Result["isError"].(bool)
	if isErr {
		content := envelope.Result["content"].([]any)[0].(map[string]any)["text"].(string)
		var errPayload map[string]any
		_ = json.Unmarshal([]byte(content), &errPayload)
		return errPayload, true
	}
	if structured, ok := envelope.Result["structuredContent"].(map[string]any); ok {
		return structured, false
	}
	return envelope.Result, false
}

func TestSystemSettingsAndEventsTools(t *testing.T) {
	svc := newTestCoreService(t)
	h := NewHandler(svc)

	status, isErr := callTool(t, h, "studio_status", nil)
	if isErr {
		t.Fatalf("studio_status failed: %v", status)
	}
	if status["status"] == nil || status["readiness"] == nil {
		t.Fatalf("unexpected studio_status payload: %v", status)
	}

	// Update settings via patch and read back.
	updated, isErr := callTool(t, h, "studio_settings_update", map[string]any{
		"patch": map[string]any{
			"theme":          "dark",
			"language":       "en",
			"reasoning_mode": "on",
		},
	})
	if isErr {
		t.Fatalf("studio_settings_update failed: %v", updated)
	}
	gotSettings, isErr := callTool(t, h, "studio_settings_get", nil)
	if isErr {
		t.Fatalf("studio_settings_get failed: %v", gotSettings)
	}
	effective := gotSettings["effective"].(map[string]any)
	if effective["theme"] != "dark" || effective["language"] != "en" || effective["reasoning_mode"] != "on" {
		t.Fatalf("settings did not persist: %v", effective)
	}

	// EventBus recent + incremental polling.
	_ = svc.Bus.Publish("mcp.test.one", map[string]any{"n": 1})
	_ = svc.Bus.Publish("mcp.test.two", map[string]any{"n": 2})

	evResp, isErr := callTool(t, h, "studio_events", map[string]any{"limit": 10})
	if isErr {
		t.Fatalf("studio_events failed: %v", evResp)
	}
	events := evResp["events"].([]any)
	if len(events) < 2 {
		t.Fatalf("expected at least 2 recent events, got %d", len(events))
	}
	latestID := evResp["latest_id"].(string)

	_ = svc.Bus.Publish("mcp.test.three", map[string]any{"n": 3})
	incResp, isErr := callTool(t, h, "studio_events", map[string]any{"after_id": latestID})
	if isErr {
		t.Fatalf("incremental studio_events failed: %v", incResp)
	}
	if incResp["resync"] != false {
		t.Fatalf("expected resync=false for exact string cursor, got %v", incResp)
	}
	incEvents := incResp["events"].([]any)
	if len(incEvents) != 1 {
		t.Fatalf("expected 1 incremental event, got %d (%v)", len(incEvents), incResp)
	}
	first := incEvents[0].(map[string]any)
	if first["type"] != "mcp.test.three" {
		t.Fatalf("unexpected incremental event type: %v", first["type"])
	}
}

func TestServicePresetsAndDestructiveConfirmationGuards(t *testing.T) {
	svc := newTestCoreService(t)
	h := NewHandler(svc)

	// Save preset -> conflict without overwrite -> overwrite -> list -> delete.
	preset := map[string]any{
		"preset_name":  "Fast",
		"model":        "demo-model",
		"engine":       "llama-cpp",
		"context_size": 8192,
	}
	if res, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action": "save",
		"preset": preset,
	}); isErr {
		t.Fatalf("save preset failed: %v", res)
	}
	if res, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action":          "save",
		"preset":          preset,
		"allow_overwrite": false,
	}); !isErr {
		t.Fatalf("expected conflict on duplicate preset without allow_overwrite, got %v", res)
	}
	if res, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action":          "save",
		"preset":          preset,
		"allow_overwrite": true,
	}); isErr {
		t.Fatalf("overwrite preset failed: %v", res)
	}
	listed, isErr := callTool(t, h, "service_presets_list", map[string]any{
		"model":  "demo-model",
		"engine": "llama-cpp",
	})
	if isErr {
		t.Fatalf("service_presets_list failed: %v", listed)
	}
	if len(listed["presets"].([]any)) != 1 {
		t.Fatalf("expected 1 preset, got %v", listed["presets"])
	}
	if res, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action":      "delete",
		"model":       "demo-model",
		"engine":      "llama-cpp",
		"preset_name": "Fast",
	}); isErr {
		t.Fatalf("delete preset failed: %v", res)
	}

	// Destructive confirmation guards across all 4 destructive tools.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"asset_delete", map[string]any{"kind": "model", "name": "foo"}},
		{"workspace_cleanup", map[string]any{"scope": "local_workspace"}},
		{"node_remove", map[string]any{"node_id": "node-1"}},
		{"services_stop_all", map[string]any{}},
	} {
		res, isErr := callTool(t, h, tc.name, tc.args)
		if !isErr || res["code"] != "confirmation_required" {
			t.Fatalf("%s without confirm=true must fail with confirmation_required, got isErr=%v res=%v", tc.name, isErr, res)
		}
	}
}

func TestReadOnlyDomainsAndExplicitOptionContracts(t *testing.T) {
	svc := newTestCoreService(t)
	h := NewHandler(svc)

	for _, toolName := range []string{
		"assets_list",
		"downloads_list",
		"services_list",
		"runs_list",
		"sweep_get",
		"reports_list",
		"nodes_list",
		"tunnels_list",
	} {
		res, isErr := callTool(t, h, toolName, nil)
		if isErr {
			t.Fatalf("%s returned unexpected error: %v", toolName, res)
		}
	}

	// SSH command parsing works read-only.
	parsed, isErr := callTool(t, h, "node_ssh_connect", map[string]any{
		"action":  "parse",
		"command": "ssh -p 2222 alice@10.0.0.5",
	})
	if isErr {
		t.Fatalf("node_ssh_connect parse failed: %v", parsed)
	}
	if parsed["user"] != "alice" || parsed["host"] != "10.0.0.5" || int(parsed["port"].(float64)) != 2222 {
		t.Fatalf("unexpected parsed SSH command: %v", parsed)
	}

	// Pairing & HostKey decisions enforce explicit option enums.
	if res, isErr := callTool(t, h, "node_pairing", map[string]any{
		"action":     "decide",
		"request_id": "req-1",
		"option":     "yes",
	}); !isErr || res["code"] != "invalid_request" {
		t.Fatalf("expected invalid_request for non-enum pairing option, got isErr=%v res=%v", isErr, res)
	}
	if res, isErr := callTool(t, h, "node_ssh_connect", map[string]any{
		"action":     "decide_hostkey",
		"request_id": "hk-1",
		"option":     "true",
	}); !isErr || res["code"] != "invalid_request" {
		t.Fatalf("expected invalid_request for non-enum hostkey option, got isErr=%v res=%v", isErr, res)
	}
}
