package core

import (
	"context"
	"inferyard/studio/internal/inferyard"
	"testing"
)

func TestDiscoverExcludesLocalMagpieServices(t *testing.T) {
	payload := `{
		"command": "service discover",
		"status": "discovered",
		"completeness": "complete",
		"run_id": null,
		"evidence_dir": null,
		"limitations": [],
		"details": {
			"model_requests_sent": 0,
			"services": [
				{
					"pid": 100,
					"process_name": "magpie",
					"process_start_ticks": 1001,
					"endpoints": [{"url": "http://127.0.0.1:3425", "health": "4xx", "models": ["cloud/a"], "reason": null, "ambiguous_listener": false}]
				},
				{
					"pid": 101,
					"process_name": "Magpie.exe",
					"process_start_ticks": 1002,
					"endpoints": [{"url": "http://127.0.0.1:3426", "health": "4xx", "models": ["cloud/b"], "reason": null, "ambiguous_listener": false}]
				},
				{
					"pid": 102,
					"process_name": "magpie-bun",
					"process_start_ticks": 1003,
					"endpoints": [{"url": "http://127.0.0.1:3488", "health": "4xx", "models": null, "reason": "models_http_4xx", "ambiguous_listener": false}]
				},
				{
					"pid": 103,
					"process_name": "Magpie Helper",
					"process_start_ticks": 1004,
					"endpoints": [{"url": "http://127.0.0.1:3489", "health": "4xx", "models": ["cloud/c"], "reason": null, "ambiguous_listener": false}]
				},
				{
					"pid": 200,
					"process_name": "llama-server",
					"process_start_ticks": 2001,
					"endpoints": [{"url": "http://127.0.0.1:48857", "health": "2xx", "models": ["qwen3-8b"], "reason": null, "ambiguous_listener": false}]
				},
				{
					"pid": 201,
					"process_name": "ollama",
					"process_start_ticks": 2002,
					"endpoints": [{"url": "http://127.0.0.1:11434", "health": "2xx", "models": ["llama3.2"], "reason": null, "ambiguous_listener": false}]
				}
			]
		}
	}`
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		return inferyard.Execution{ExitCode: 0, Stdout: []byte(payload)}, nil
	})

	got, apiErr := s.Discover(context.Background())
	mustAPI(t, apiErr)
	if len(got.Services) != 2 {
		t.Fatalf("expected 2 non-magpie services, got %d: %+v", len(got.Services), got.Services)
	}
	if got.Services[0].ProcessName != "llama-server" || got.Services[1].ProcessName != "ollama" {
		t.Fatalf("unexpected remaining services: %+v", got.Services)
	}
}

func TestDiscoverReturnsEmptySliceWhenOnlyMagpieFound(t *testing.T) {
	payload := `{
		"command": "service discover",
		"status": "discovered",
		"completeness": "complete",
		"run_id": null,
		"evidence_dir": null,
		"limitations": [],
		"details": {
			"model_requests_sent": 0,
			"services": [
				{
					"pid": 100,
					"process_name": "magpie",
					"process_start_ticks": 1001,
					"endpoints": [{"url": "http://127.0.0.1:3425", "health": "4xx", "models": ["cloud/a"], "reason": null, "ambiguous_listener": false}]
				}
			]
		}
	}`
	s := testService(t, func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
		if v, ok := cliVersionReply(args); ok {
			return v, nil
		}
		return inferyard.Execution{ExitCode: 0, Stdout: []byte(payload)}, nil
	})

	got, apiErr := s.Discover(context.Background())
	mustAPI(t, apiErr)
	if got.Services == nil || len(got.Services) != 0 {
		t.Fatalf("expected non-nil empty services slice, got %#v", got.Services)
	}
}
