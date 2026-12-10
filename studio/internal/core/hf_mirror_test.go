package core

import (
	"context"
	"encoding/json"
	"inferyard/studio/internal/inferyard"
	"slices"
	"testing"
)

func TestUseHFMirrorSettingPersistsAndInjectsEnv(t *testing.T) {
	var seenEnv []string
	svc := testService(t, func(ctx context.Context, _ string, _ ...string) (inferyard.Execution, error) {
		seenEnv = inferyard.EnvOverrides(ctx)
		return inferyard.Execution{ExitCode: inferyard.ExitComplete, Status: inferyard.Complete}, nil
	})

	if svc.UseHFMirror() || svc.Settings().Effective.UseHFMirror {
		t.Fatalf("expected use_hf_mirror default false")
	}
	if _, err := svc.exec(context.Background(), "inferyard", "--version"); err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if len(seenEnv) != 0 {
		t.Fatalf("expected no env overrides when disabled, got %v", seenEnv)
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

	if _, err := svc.exec(context.Background(), "inferyard", "--version"); err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	want := "HF_ENDPOINT=" + HFMirrorEndpoint
	if !slices.Contains(seenEnv, want) {
		t.Fatalf("expected %q in env overrides, got %v", want, seenEnv)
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
