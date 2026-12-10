package core

import (
	"context"
	"inferyard/internal/platforms"
	"testing"
)

func discoveredServiceRow(pid int64, name string, ticks int64, url, health string, models any, reason any) map[string]any {
	return map[string]any{
		"pid": pid, "process_name": name, "process_start_ticks": ticks,
		"endpoints": []map[string]any{{
			"url": url, "health": health, "models": models, "reason": reason, "ambiguous_listener": false,
		}},
	}
}

func TestDiscoverExcludesLocalMagpieServices(t *testing.T) {
	t.Cleanup(SetTestDiscoverServices(func(_ context.Context) (*platforms.ServiceDiscoveryExecution, error) {
		return &platforms.ServiceDiscoveryExecution{
			ExitCode: 0, Status: "discovered", Completeness: "complete", Limitations: []string{},
			Details: map[string]any{
				"model_requests_sent": 0,
				"services": []map[string]any{
					discoveredServiceRow(100, "magpie", 1001, "http://127.0.0.1:3425", "4xx", []string{"cloud/a"}, nil),
					discoveredServiceRow(101, "Magpie.exe", 1002, "http://127.0.0.1:3426", "4xx", []string{"cloud/b"}, nil),
					discoveredServiceRow(102, "magpie-bun", 1003, "http://127.0.0.1:3488", "4xx", nil, "models_http_4xx"),
					discoveredServiceRow(103, "Magpie Helper", 1004, "http://127.0.0.1:3489", "4xx", []string{"cloud/c"}, nil),
					discoveredServiceRow(200, "llama-server", 2001, "http://127.0.0.1:48857", "2xx", []string{"qwen3-8b"}, nil),
					discoveredServiceRow(201, "ollama", 2002, "http://127.0.0.1:11434", "2xx", []string{"llama3.2"}, nil),
				},
			},
		}, nil
	}))
	s := newTestService(t, Options{})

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
	t.Cleanup(SetTestDiscoverServices(func(_ context.Context) (*platforms.ServiceDiscoveryExecution, error) {
		return &platforms.ServiceDiscoveryExecution{
			ExitCode: 0, Status: "discovered", Completeness: "complete", Limitations: []string{},
			Details: map[string]any{
				"model_requests_sent": 0,
				"services": []map[string]any{
					discoveredServiceRow(100, "magpie", 1001, "http://127.0.0.1:3425", "4xx", []string{"cloud/a"}, nil),
				},
			},
		}, nil
	}))
	s := newTestService(t, Options{})

	got, apiErr := s.Discover(context.Background())
	mustAPI(t, apiErr)
	if got.Services == nil || len(got.Services) != 0 {
		t.Fatalf("expected non-nil empty services slice, got %#v", got.Services)
	}
}
