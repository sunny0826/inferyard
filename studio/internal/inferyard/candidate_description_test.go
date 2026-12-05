package inferyard

import (
	"encoding/json"
	"testing"
)

func TestCandidateDescriptionAcceptsLocalStrataHighBudgetAndContext(t *testing.T) {
	hash := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	details := map[string]any{
		"schema_version": 3,
		"definition":     "local-engine-description.v2",
		"family":         "strata",
		"launch": map[string]any{
			"kind": "direct_process", "argv": []string{"/strata/python", "/strata/server.py"},
			"working_directory": "/strata", "environment": map[string]string{}, "ownership": "operator",
		},
		"assets": map[string]any{
			"installation": map[string]any{"path": "/candidate/installation.json", "sha256": hash, "declaration_sha256": hash},
			"model":        map[string]any{"path": "/models/Qwen4.strata", "kind": "strata"},
			"template":     map[string]any{"path": "/candidate/chat-template.jinja", "sha256": hash},
		},
		"generation": map[string]any{"temperature": 0, "max_tokens": 32512, "reasoning_mode": "on"},
		"conditions": map[string]any{"context_size": 131072},
		"endpoint":   map[string]any{"url": "http://127.0.0.1:48857", "server_pid": 1, "process_start_ticks": 1},
		"safety":     map[string]any{"interval_seconds": 1, "check_environment": false},
		"bound":      false, "effective_parameters": nil, "effective_template": nil,
		"effective_unknown_reason": "requires_live_engine_observation", "model_requests_sent": 0,
	}
	raw, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseCandidateDescriptionDetails(raw)
	if err != nil {
		t.Fatalf("CLI local-engine-description.v2 with strata model was rejected: %v", err)
	}
	if parsed.Assets.Model.Kind != "strata" || parsed.Generation.MaxTokens != 32512 {
		t.Fatalf("high-budget strata candidate was not preserved: %+v", parsed)
	}
}
