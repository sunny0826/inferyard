package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestW4aFlagsAndHelpParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	badCases := [][]string{
		{"plan"},
		{"plan", "--", "--help"},
		{"plan", "--experiment", "e.json"},
		{"plan", "--experiment", "e.json", "--dry-run", "--out", "o"},
		{"plan", "--experiment", "e.json", "--dry-run=false"},
		{"plan", "--experiment", "e.json", "--preset", "context-speed", "--dry-run"},
		{"plan", "--experiment", "e.json", "--config", "c.toml", "--dry-run"},
		{"plan", "--preset", "context-speed", "--dry-run"},
		{"plan", "--preset", "bad-preset", "--config", "c.toml", "--dry-run"},
		{"plan", "--experiment", "e.json", "--dry-run", "--json"},
		{"plan", "--experiment", "e.json", "--dry-run", "--json=false"},
		{"plan", "--experiment", "e.json", "--dry-run", "extra"},
		{"probe"},
		{"probe", "--", "--help"},
		{"probe", "--config", "c.toml", "--output-root", "o"},
		{"probe", "--config", "c.toml", "--json"},
		{"probe", "--config", "c.toml", "--json=false"},
		{"probe", "--config", "c.toml", "--recovery-confirm", "tok"},
		{"probe", "--config", "c.toml", "--recovery-note", "note"},
		{"probe", "--config", "c.toml", "extra"},
		{"run"},
		{"run", "--", "--help"},
		{"run", "--config", "c.toml", "--plan", "p", "--output-root", "o"},
		{"run", "--config", "c.toml", "--rerun-from", "r", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "1"},
		{"run", "--config", "c.toml", "--diagnostic=false"},
		{"run", "--config", "c.toml", "--output-root", "o"},
		{"run", "--config", "c.toml", "--endpoint-url", "http://127.0.0.1:8080"},
		{"run", "--config", "c.toml", "--server-pid", "1"},
		{"run", "--config", "c.toml", "--api-key-env", "MY_KEY"},
		{"run", "--config", "c.toml", "--workload", "wl"},
		{"run", "--config", "c.toml", "--handoff-note", "note"},
		{"run", "--config", "c.toml", "--service-binding", "b.json"},
		{"run", "--config", "c.toml", "--recovery-confirm", "tok"},
		{"run", "--config", "c.toml", "--json"},
		{"run", "--config", "c.toml", "--json=false"},
		{"run", "--config", "c.toml", "extra"},
		{"run", "--rerun-from", "r"},
		{"run", "--rerun-from", "r", "--endpoint-url", "http://127.0.0.1:8080"},
		{"run", "--rerun-from", "r", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "1", "--workload", "wl"},
		{"run", "--plan", "p"},
		{"run", "--plan", "p", "--output-root", "o", "--endpoint-url", "http://127.0.0.1:8080"},
		{"run", "--plan", "p", "--output-root", "o", "--server-pid", "1"},
		{"run", "--plan", "p", "--output-root", "o", "--service-binding", "b.json"},
		{"resume"},
		{"resume", "--", "--help"},
		{"resume", "--from-run", "r", "--endpoint-url", "http://127.0.0.1:8080"},
		{"resume", "--from-run", "r", "--server-pid", "1"},
		{"resume", "--from-run", "r", "--service-binding", "b.json"},
		{"resume", "--from-run", "r", "--recovery-confirm", "tok"},
		{"resume", "--from-run", "r", "--json"},
		{"resume", "--from-run", "r", "extra"},
	}
	for _, args := range badCases {
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		pyCode, _, pyErr := runW2bPythonCLI(t, root, env, args...)
		if goCode != 2 || pyCode != 2 {
			t.Errorf("%v codes: go=%d (%s) py=%d (%s), want 2", args, goCode, goErr, pyCode, pyErr)
			continue
		}
		var doc struct {
			Status       string   `json:"status"`
			Completeness string   `json:"completeness"`
			Limitations  []string `json:"limitations"`
		}
		if err := json.Unmarshal(goOut, &doc); err != nil {
			t.Errorf("%v invalid Go JSON: %v\n%s", args, err, goOut)
			continue
		}
		if doc.Status != "blocked" || doc.Completeness != "incomplete" || len(doc.Limitations) != 1 || doc.Limitations[0] != "invalid_input" {
			t.Errorf("%v unexpected Go envelope: %s", args, goOut)
		}
	}

	contractCases := [][]string{
		{"run", "--rerun-from", "r", "--endpoint-url", "http://example.com:8080", "--server-pid", "1"},
		{"run", "--rerun-from", "r", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "0"},
		{"run", "--plan", "p", "--output-root", "o", "--endpoint-url", "http://example.com:8080", "--server-pid", "1"},
		{"run", "--plan", "p", "--output-root", "o", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "0"},
		{"resume", "--from-run", "r", "--endpoint-url", "http://example.com:8080", "--server-pid", "1"},
		{"resume", "--from-run", "r", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "0"},
	}
	for _, args := range contractCases {
		assertW3aParityMatch(t, root, goBin, env, args, 2, true)
	}

	helpCases := [][]string{
		{"plan", "-h"}, {"plan", "--help"}, {"plan", "--experiment", "x", "--help"},
		{"probe", "-h"}, {"probe", "--help"}, {"probe", "--config", "x", "--help"},
		{"run", "-h"}, {"run", "--help"}, {"run", "--config", "x", "--help"},
		{"resume", "-h"}, {"resume", "--help"}, {"resume", "--from-run", "x", "--help"},
	}
	for _, args := range helpCases {
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, args...)
		if goCode != 0 || pyCode != 0 {
			t.Errorf("%v help codes: go=%d (%s) py=%d (%s), want 0", args, goCode, goErr, pyCode, pyErr)
		}
		if strings.TrimSpace(string(goOut)) == "" || strings.TrimSpace(string(pyOut)) == "" {
			t.Errorf("%v expected non-empty help stdout: go=%q py=%q", args, goOut, pyOut)
		}
	}
}
