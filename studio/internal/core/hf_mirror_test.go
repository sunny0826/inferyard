package core

import (
	"encoding/json"
	"testing"
)

func TestUseHFMirrorSettingPersistsAndToggles(t *testing.T) {
	svc := testService(t)

	if svc.UseHFMirror() || svc.Settings().Effective.UseHFMirror {
		t.Fatalf("expected use_hf_mirror default false")
	}

	resp, apiErr := svc.UpdateSettings(map[string]json.RawMessage{
		"use_hf_mirror": json.RawMessage("true"),
	})
	if apiErr != nil {
		t.Fatalf("UpdateSettings(true) failed: %v", apiErr)
	}
	if !resp.Settings.UseHFMirror || !resp.Effective.UseHFMirror || !svc.UseHFMirror() {
		t.Fatalf("expected use_hf_mirror enabled after patch, got %+v", resp)
	}

	resp, apiErr = svc.UpdateSettings(map[string]json.RawMessage{
		"use_hf_mirror": json.RawMessage("false"),
	})
	if apiErr != nil {
		t.Fatalf("UpdateSettings(false) failed: %v", apiErr)
	}
	if resp.Settings.UseHFMirror || resp.Effective.UseHFMirror || svc.UseHFMirror() {
		t.Fatalf("expected use_hf_mirror disabled after patch, got %+v", resp)
	}
}

func TestIsResolvableModelURLAcceptsHFMirror(t *testing.T) {
	if !IsResolvableModelURL("https://hf-mirror.com/org/repo/blob/main/model.gguf") {
		t.Fatalf("expected hf-mirror.com blob URL to be resolvable")
	}
	if !IsResolvableModelURL("https://hf-mirror.com/org/repo/tree/main") {
		t.Fatalf("expected hf-mirror.com tree URL to be resolvable")
	}
}
