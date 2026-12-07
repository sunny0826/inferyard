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
	if status["status"] == nil || status["readiness"] == nil || status["environment"] == nil {
		t.Fatalf("unexpected studio_status payload: %v", status)
	}
	cancelled, isErr := callTool(t, h, "studio_provision", map[string]any{"action": "cancel"})
	if isErr || cancelled["action"] != "cancel" || cancelled["environment"] == nil {
		t.Fatalf("studio_provision cancel failed: %v (isErr=%v)", cancelled, isErr)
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

	// Settings update must emit settings.updated so idle GUI windows refresh live.
	settingsEvResp, isErr := callTool(t, h, "studio_events", map[string]any{"limit": 20})
	if isErr {
		t.Fatalf("studio_events after settings update failed: %v", settingsEvResp)
	}
	foundSettingsEvent := false
	for _, item := range settingsEvResp["events"].([]any) {
		if item.(map[string]any)["type"] == "settings.updated" {
			foundSettingsEvent = true
			break
		}
	}
	if !foundSettingsEvent {
		t.Fatalf("expected settings.updated event after studio_settings_update, got %v", settingsEvResp)
	}

	// EventBus recent + incremental pagination (must never skip events when count > limit).
	_ = svc.Bus.Publish("mcp.test.one", map[string]any{"n": 1})
	evResp, isErr := callTool(t, h, "studio_events", map[string]any{"limit": 10})
	if isErr {
		t.Fatalf("studio_events failed: %v", evResp)
	}
	latestID := evResp["latest_id"].(string)

	_ = svc.Bus.Publish("mcp.test.two", map[string]any{"n": 2})
	_ = svc.Bus.Publish("mcp.test.three", map[string]any{"n": 3})
	_ = svc.Bus.Publish("mcp.test.four", map[string]any{"n": 4})

	page1, isErr := callTool(t, h, "studio_events", map[string]any{"after_id": latestID, "limit": 2})
	if isErr {
		t.Fatalf("page 1 incremental studio_events failed: %v", page1)
	}
	if page1["resync"] != false || page1["has_more"] != true {
		t.Fatalf("expected resync=false and has_more=true on page 1, got %v", page1)
	}
	p1Events := page1["events"].([]any)
	if len(p1Events) != 2 || p1Events[0].(map[string]any)["type"] != "mcp.test.two" || p1Events[1].(map[string]any)["type"] != "mcp.test.three" {
		t.Fatalf("unexpected page 1 events: %v", p1Events)
	}

	page2, isErr := callTool(t, h, "studio_events", map[string]any{"after_id": page1["latest_id"].(string), "limit": 2})
	if isErr {
		t.Fatalf("page 2 incremental studio_events failed: %v", page2)
	}
	if page2["resync"] != false || page2["has_more"] != false {
		t.Fatalf("expected resync=false and has_more=false on page 2, got %v", page2)
	}
	p2Events := page2["events"].([]any)
	if len(p2Events) != 1 || p2Events[0].(map[string]any)["type"] != "mcp.test.four" {
		t.Fatalf("unexpected page 2 events: %v", p2Events)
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

	// Pairing decisions enforce explicit option enums.
	if res, isErr := callTool(t, h, "node_pairing", map[string]any{
		"action":     "decide",
		"request_id": "req-1",
		"option":     "yes",
	}); !isErr || res["code"] != "invalid_request" {
		t.Fatalf("expected invalid_request for non-enum pairing option, got isErr=%v res=%v", isErr, res)
	}

	// Local-only vs remote-only routing guards remain intact across tools.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"service_start", map[string]any{"node_id": "node-1", "candidate": "/tmp/c.toml"}},
		{"service_stop", map[string]any{"node_id": "node-1", "primary_engine": true}},
		{"service_logs", map[string]any{"node_id": "node-1", "primary_engine": true}},
		{"benchmark_control", map[string]any{"node_id": "local", "action": "rerun"}},
		{"context_speed_get", map[string]any{"node_id": "node-1"}},
		{"download_start", map[string]any{"node_id": "local", "mode": "node"}},
		{"download_control", map[string]any{"node_id": "node-1", "action": "retry", "task_id": "t1"}},
	} {
		res, isErr := callTool(t, h, tc.name, tc.args)
		if !isErr || res["code"] != "invalid_request" {
			t.Fatalf("%s(%v) expected invalid_request, got isErr=%v res=%v", tc.name, tc.args, isErr, res)
		}
	}
}
