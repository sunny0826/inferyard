package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/scoring"
)

func TestInternalScoreJSONLReferenceAndFailingParity(t *testing.T) {
	raw, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatalf("BundleBytes(zh-core): %v", err)
	}
	refCtx := scoring.NewContext()
	doc, err := refCtx.PrepareBundleBytes(raw)
	if err != nil {
		t.Fatalf("PrepareBundleBytes: %v", err)
	}
	policy, _ := doc["answer_policy"].(map[string]any)
	rawCases, _ := doc["cases"].([]any)
	if len(rawCases) == 0 {
		t.Fatal("zh-core has no cases")
	}

	type testRow struct {
		caseID       string
		category     string
		answer       string
		finishReason *string
		expectPass   bool
	}
	lengthReason := "length"
	stopReason := "stop"

	var rows []testRow
	var stdinBuf bytes.Buffer
	stdinBuf.WriteString("\n   \n")
	for _, item := range rawCases {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		cid, _ := cm["case_id"].(string)
		cat, _ := cm["category"].(string)
		refAns, _ := cm["reference_answer"].(string)
		rows = append(rows, testRow{
			caseID:     cid,
			category:   cat,
			answer:     refAns,
			expectPass: cat != "performance" && cat != "svg",
		})
		line, err := json.Marshal(map[string]any{
			"case_id":       cid,
			"answer":        refAns,
			"finish_reason": nil,
		})
		if err != nil {
			t.Fatal(err)
		}
		stdinBuf.Write(line)
		stdinBuf.WriteString("\n")
	}
	// Add failing cases (wrong answer + truncated length finish_reason) and interspersed blank line.
	stdinBuf.WriteString("\n")
	firstCase := rawCases[0].(map[string]any)
	firstID := firstCase["case_id"].(string)
	firstCat := firstCase["category"].(string)
	firstRef := firstCase["reference_answer"].(string)

	extraCases := []testRow{
		{caseID: firstID, category: firstCat, answer: "", finishReason: &stopReason, expectPass: false},
		{caseID: firstID, category: firstCat, answer: firstRef, finishReason: &lengthReason, expectPass: false},
	}
	for _, item := range rawCases {
		cm := item.(map[string]any)
		if cm["category"] == "math" || cm["category"] == "structured" {
			extraCases = append(extraCases, testRow{
				caseID:       cm["case_id"].(string),
				category:     cm["category"].(string),
				answer:       "completely wrong output",
				finishReason: nil,
				expectPass:   false,
			})
			if len(extraCases) >= 4 {
				break
			}
		}
	}
	for _, ex := range extraCases {
		rows = append(rows, ex)
		payload := map[string]any{
			"case_id":       ex.caseID,
			"answer":        ex.answer,
			"finish_reason": ex.finishReason,
		}
		line, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		stdinBuf.Write(line)
		stdinBuf.WriteString("\n")
	}

	var stdout, stderr bytes.Buffer
	code := runInternalIO([]string{"score-jsonl", "--bundle", "zh-core"}, &stdinBuf, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit=%d, want 0; stderr=%s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %s", stderr.String())
	}

	outLines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(outLines) != len(rows) {
		t.Fatalf("output lines=%d, want %d", len(outLines), len(rows))
	}

	for i, row := range rows {
		finish := ""
		if row.finishReason != nil {
			finish = *row.finishReason
		}
		wantScore, err := refCtx.Score(row.caseID, row.answer, policy, scoring.ScorerVersion, finish)
		if err != nil {
			t.Fatalf("direct Score(%s): %v", row.caseID, err)
		}
		wantObj := map[string]any{
			"case_id":       row.caseID,
			"quality_state": wantScore["quality_state"],
			"rule_results":  wantScore["rule_results"],
		}
		wantRaw, err := canonicaljson.MarshalCompact(wantObj)
		if err != nil {
			t.Fatalf("marshal want: %v", err)
		}
		gotVal, err := canonicaljson.ParseStrict([]byte(outLines[i]))
		if err != nil {
			t.Fatalf("line %d invalid JSON: %v\nraw=%s", i, err, outLines[i])
		}
		gotRaw, err := canonicaljson.MarshalCompact(gotVal)
		if err != nil {
			t.Fatalf("marshal got: %v", err)
		}
		if string(gotRaw) != string(wantRaw) {
			t.Fatalf("line %d (%s) mismatch:\n got=%s\nwant=%s", i, row.caseID, gotRaw, wantRaw)
		}
		qs, _ := wantScore["quality_state"].(string)
		if row.expectPass && qs != "pass" {
			t.Errorf("line %d (%s): expected pass, got %q", i, row.caseID, qs)
		}
		if !row.expectPass && row.category != "performance" && row.category != "svg" && qs == "pass" {
			t.Errorf("line %d (%s): expected non-pass, got pass", i, row.caseID)
		}
	}
}

func TestInternalScoreJSONLBinaryHelpAndErrors(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)

	// 1. Public --help must not expose _internal.
	helpCode, helpOut, _ := runCLI(t, root, os.Environ(), goBin, "--help")
	if helpCode != 0 {
		t.Fatalf("--help exit=%d", helpCode)
	}
	if strings.Contains(string(helpOut), "_internal") {
		t.Fatalf("public --help must not list _internal:\n%s", helpOut)
	}

	// 2. Local .json bundle path & bundle_id work over stdin/stdout pipes.
	raw, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	firstCase := doc["cases"].([]any)[0].(map[string]any)
	localPath := filepath.Join(t.TempDir(), "custom-zh-core.json")
	if err := os.WriteFile(localPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	inputLine, err := json.Marshal(map[string]any{
		"case_id":       firstCase["case_id"],
		"answer":        firstCase["reference_answer"],
		"finish_reason": nil,
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, spec := range []string{localPath, doc["bundle_id"].(string)} {
		cmd := exec.Command(goBin, "_internal", "score-jsonl", "--bundle", spec)
		cmd.Dir = root
		cmd.Stdin = bytes.NewReader(inputLine) // intentionally no trailing newline
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			t.Fatalf("_internal score-jsonl --bundle %s failed: %v\nstderr=%s", spec, err, errBuf.String())
		}
		var got map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(outBuf.Bytes()), &got); err != nil {
			t.Fatalf("decode output for %s: %v\nraw=%s", spec, err, outBuf.String())
		}
		if got["case_id"] != firstCase["case_id"] || got["quality_state"] != "pass" {
			t.Errorf("bundle %s unexpected score: %+v", spec, got)
		}
	}

	// 3. Error cases return non-zero and write clear diagnostics to stderr.
	errCases := []struct {
		name  string
		args  []string
		stdin string
	}{
		{name: "no_subcmd", args: nil},
		{name: "unknown_subcmd", args: []string{"bogus"}},
		{name: "missing_bundle_flag", args: []string{"score-jsonl"}},
		{name: "unknown_bundle", args: []string{"score-jsonl", "--bundle", "does-not-exist"}},
		{name: "bad_json", args: []string{"score-jsonl", "--bundle", "zh-core"}, stdin: "{not json\n"},
		{name: "missing_case_id", args: []string{"score-jsonl", "--bundle", "zh-core"}, stdin: `{"answer":"hi"}` + "\n"},
		{name: "unknown_case_id", args: []string{"score-jsonl", "--bundle", "zh-core"}, stdin: `{"case_id":"no-such-case","answer":"hi"}` + "\n"},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			var outBuf, errBuf bytes.Buffer
			code := runInternalIO(tc.args, strings.NewReader(tc.stdin), &outBuf, &errBuf)
			if code == exitOK {
				t.Fatalf("expected non-zero exit code for %s", tc.name)
			}
			if strings.TrimSpace(errBuf.String()) == "" {
				t.Fatalf("expected stderr message for %s", tc.name)
			}
		})
	}
}
