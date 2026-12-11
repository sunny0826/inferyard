package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestW4bMissingSubcommandsFlagsAndHelpParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	badCases := [][]string{
		{"overhead"},
		{"overhead", "--", "--help"},
		{"overhead", "--plan", "p", "--trial", "t1", "--tolerance-ratio", "0.1", "--max-wall-seconds", "10", "--output-root", "o", "--common-observer", "--boundary-observer"},
		{"overhead", "--plan", "p", "--trial", "t1", "--tolerance-ratio", "0.1", "--max-wall-seconds", "10", "--output-root", "o", "--common-observer=false"},
		{"overhead", "--plan", "p", "--trial", "t1", "--tolerance-ratio", "0.1", "--max-wall-seconds", "10", "--output-root", "o", "extra"},
		{"prepare-length"},
		{"prepare-length", "--", "--help"},
		{"prepare-length", "--config", "c", "--spec", "s", "--out", "o", "--endpoint-url", "http://127.0.0.1:8080"},
		{"prepare-length", "--config", "c", "--spec", "s", "--out", "o", "--server-pid", "1"},
		{"prepare-length", "--config", "c", "--spec", "s", "--out", "o", "extra"},
		{"compare-plan"},
		{"compare-plan", "--", "--help"},
		{"compare-plan", "--left-config", "a", "--right-config", "b"},
		{"compare-plan", "--left-config", "a", "--right-config", "b", "--dry-run", "--out", "o"},
		{"compare-plan", "--left-config", "a", "--right-config", "b", "--dry-run=false"},
		{"compare-plan", "--left-config", "a", "--right-config", "b", "--dry-run", "--experiment-id", "   "},
		{"compare-plan", "--left-config", "a", "--right-config", "b", "--dry-run", "extra"},
		{"catalog"},
		{"catalog", "plan-matrix", "--", "--help"},
		{"catalog", "plan-matrix", "--reasoning-mode", "bad"},
		{"catalog", "plan-matrix", "extra"},
		{"catalog", "import-evidence"},
		{"catalog", "import-evidence", "--", "--help"},
		{"catalog", "import-evidence", "--report", "r.json", "extra"},
		{"catalog", "add"},
		{"catalog", "add", "--", "--help"},
		{"catalog", "add", "--source", "https://huggingface.co/a/b/blob/main/x.gguf"},
		{"catalog", "add", "--source", "https://huggingface.co/a/b/blob/main/x.gguf", "--model", "m", "--no-mirror-probe=false"},
		{"engine-fit"},
		{"engine-fit", "unknown"},
		{"engine-fit", "plan"},
		{"engine-fit", "plan", "--", "--help"},
		{"engine-fit", "plan", "--model", "m", "--out", "o", "--engines", "bad-engine"},
		{"engine-fit", "plan", "--model", "m", "--out", "o", "--min-free-memory-mib", "256", "--skip-memory-stop", "reason"},
		{"engine-fit", "plan", "--model", "m", "--out", "o", "extra"},
		{"engine-fit", "run"},
		{"engine-fit", "run", "--", "--help"},
		{"engine-fit", "run", "--plan", "p", "--engine", "bad", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "1", "--served-model", "m", "--out", "o"},
		{"engine-fit", "run", "--plan", "p", "--engine", "llama-cpp", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "1", "--served-model", "m", "--out", "o", "--recovery-confirm", "tok"},
		{"engine-fit", "compare"},
		{"engine-fit", "compare", "--", "--help"},
		{"engine-fit", "compare", "--runs", "a", "b"},
		{"engine-fit", "compare", "--runs", "a", "b", "--out", "o", "extra"},
		{"engine-fit", "verify"},
		{"engine-fit", "verify", "--", "--help"},
		{"engine-fit", "verify", "--path", "p", "extra"},
		{"extension"},
		{"extension", "unknown"},
		{"extension", "freeze"},
		{"extension", "freeze", "--", "--help"},
		{"extension", "freeze", "--spec", "s", "--out", "o"},
		{"extension", "run"},
		{"extension", "run", "--", "--help"},
		{"extension", "run", "--plan", "p", "--out", "o"},
		{"extension", "replay"},
		{"extension", "replay", "--", "--help"},
		{"extension", "replay", "--packet", "p", "--config", "c", "--out", "o"},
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

	// Contract validation parity on endpoint/PID bounds.
	contractCases := [][]string{
		{"prepare-length", "--config", "c", "--spec", "s", "--out", "o", "--endpoint-url", "http://example.com:8080", "--server-pid", "1"},
		{"prepare-length", "--config", "c", "--spec", "s", "--out", "o", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "0"},
		{"engine-fit", "run", "--plan", "p", "--engine", "llama-cpp", "--endpoint-url", "http://example.com:8080", "--server-pid", "1", "--served-model", "m", "--out", "o"},
		{"engine-fit", "run", "--plan", "p", "--engine", "llama-cpp", "--endpoint-url", "http://127.0.0.1:8080", "--server-pid", "0", "--served-model", "m", "--out", "o"},
	}
	for _, args := range contractCases {
		assertW3aParityMatch(t, root, goBin, env, args, 2, true)
	}

	helpCases := [][]string{
		{"overhead", "-h"}, {"overhead", "--help"}, {"overhead", "--plan", "x", "--help"},
		{"prepare-length", "-h"}, {"prepare-length", "--help"}, {"prepare-length", "--config", "x", "--help"},
		{"compare-plan", "-h"}, {"compare-plan", "--help"}, {"compare-plan", "--left-config", "x", "--help"},
		{"catalog", "--help"},
		{"catalog", "plan-matrix", "-h"}, {"catalog", "plan-matrix", "--help"}, {"catalog", "plan-matrix", "--node", "x", "--help"},
		{"catalog", "import-evidence", "-h"}, {"catalog", "import-evidence", "--help"}, {"catalog", "import-evidence", "--report", "x", "--help"},
		{"catalog", "add", "-h"}, {"catalog", "add", "--help"}, {"catalog", "add", "--model", "x", "--help"},
		{"engine-fit", "-h"}, {"engine-fit", "--help"},
		{"engine-fit", "plan", "-h"}, {"engine-fit", "plan", "--help"}, {"engine-fit", "plan", "--model", "x", "--help"},
		{"engine-fit", "run", "-h"}, {"engine-fit", "run", "--help"}, {"engine-fit", "run", "--plan", "x", "--help"},
		{"engine-fit", "compare", "-h"}, {"engine-fit", "compare", "--help"}, {"engine-fit", "compare", "--runs", "x", "--help"},
		{"engine-fit", "verify", "-h"}, {"engine-fit", "verify", "--help"}, {"engine-fit", "verify", "--path", "x", "--help"},
		{"extension", "-h"}, {"extension", "--help"},
		{"extension", "freeze", "-h"}, {"extension", "freeze", "--help"}, {"extension", "freeze", "--spec", "x", "--help"},
		{"extension", "run", "-h"}, {"extension", "run", "--help"}, {"extension", "run", "--plan", "x", "--help"},
		{"extension", "replay", "-h"}, {"extension", "replay", "--help"}, {"extension", "replay", "--packet", "x", "--help"},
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

	// Internal guard worker CLI wiring sanity (invalid init JSON -> exit 2).
	var stdout, stderr bytes.Buffer
	if code := runInternalIO([]string{"extension-guard"}, strings.NewReader("not-json\n"), &stdout, &stderr); code != exitBlocked {
		t.Errorf("_internal extension-guard invalid JSON exit=%d, want 2 (stderr=%q)", code, stderr.String())
	}
}
