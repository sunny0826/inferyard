package mcp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPresetManageErrorCodesNotMisclassifiedAsConflict(t *testing.T) {
	svc := newTestCoreService(t)
	h := NewHandler(svc)

	invalidRes, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action": "save",
		"preset": map[string]any{"preset_name": "Broken", "model": "", "engine": ""},
	})
	if !isErr || invalidRes["code"] != "invalid_input" {
		t.Fatalf("expected invalid_input for empty model/engine, got isErr=%v payload=%+v", isErr, invalidRes)
	}

	validPreset := map[string]any{"preset_name": "Alpha", "model": "demo-model", "engine": "llama-cpp"}
	if res, isErr := callTool(t, h, "service_preset_manage", map[string]any{"action": "save", "preset": validPreset}); isErr {
		t.Fatalf("initial save failed: %+v", res)
	}
	dupRes, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action":          "save",
		"preset":          validPreset,
		"allow_overwrite": false,
	})
	if !isErr || dupRes["code"] != "conflict" {
		t.Fatalf("expected conflict on duplicate save, got isErr=%v payload=%+v", isErr, dupRes)
	}

	presetsFile := filepath.Join(svc.ConfigDir(), "workspace", "service-presets.json")
	if err := os.WriteFile(presetsFile, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	ioRes, isErr := callTool(t, h, "service_preset_manage", map[string]any{
		"action":          "save",
		"preset":          validPreset,
		"allow_overwrite": true,
	})
	if !isErr || ioRes["code"] != "io_error" {
		t.Fatalf("expected io_error for corrupt presets file, got isErr=%v payload=%+v", isErr, ioRes)
	}
}
