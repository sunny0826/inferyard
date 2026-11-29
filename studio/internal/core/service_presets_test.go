package core

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestServicePresetRejectsPlaintextCredentials(t *testing.T) {
	var calls atomic.Int32
	s, _, model, engine := setupStandaloneTestService(t, true, &calls, nil)

	forbidden := [][]string{
		{"--api-key", "secret123"},
		{"--api-key=secret123"},
		{"--hf-token", "hf_123"},
		{"--alias", "sk-live-secret"},
	}
	for _, extra := range forbidden {
		err := s.SaveServicePreset(ServicePreset{
			Model:       model,
			Engine:      engine,
			ContextSize: 8192,
			ExtraArgs:   extra,
		})
		var apiErr *ApiError
		if !errors.As(err, &apiErr) || apiErr.Code != "engine_credentials_forbidden" {
			t.Fatalf("expected engine_credentials_forbidden for %v, got %v", extra, err)
		}
	}
	if got := s.RecentServices(); len(got) != 0 {
		t.Fatalf("expected no presets written when credentials rejected, got %+v", got)
	}

	if _, apiErr := s.StartStandalone(context.Background(), StandaloneStartRequest{
		Model:       model,
		Engine:      engine,
		ContextSize: 8192,
		ExtraArgs:   []string{"--api-key", "secret123"},
	}); apiErr == nil || apiErr.Code != "engine_credentials_forbidden" {
		t.Fatalf("expected StartStandalone engine_credentials_forbidden, got %+v", apiErr)
	}
}
