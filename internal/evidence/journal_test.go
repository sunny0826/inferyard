package evidence

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type testRedactor struct {
	mu      sync.Mutex
	secrets []string
	changed bool
}

func newTestRedactor(secrets ...string) *testRedactor {
	return &testRedactor{secrets: secrets}
}

func (r *testRedactor) Text(s string) string {
	out := s
	for _, sec := range r.secrets {
		if sec != "" && strings.Contains(out, sec) {
			r.mu.Lock()
			r.changed = true
			r.mu.Unlock()
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}

func (r *testRedactor) Clean(v any) any {
	switch val := v.(type) {
	case string:
		return r.Text(val)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[r.Text(k)] = r.Clean(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = r.Clean(item)
		}
		return out
	case []string:
		out := make([]string, len(val))
		for i, item := range val {
			out[i] = r.Text(item)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(val))
		for i, item := range val {
			out[i] = r.Clean(item).(map[string]any)
		}
		return out
	default:
		return v
	}
}

func (r *testRedactor) ContainsSecret(v any) bool {
	if len(r.secrets) == 0 {
		return false
	}
	probe := &testRedactor{secrets: r.secrets}
	_ = probe.Clean(v)
	return probe.changed
}

func (r *testRedactor) Changed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func minimalJournalOpts(root, runID string) TrialJournalOptions {
	zeroHash := strings.Repeat("a", 64)
	return TrialJournalOptions{
		OutputRoot: root,
		RunID:      runID,
		RunMeta: map[string]any{
			"schema_version": SchemaVersion, "run_id": runID, "experiment_id": "exp-unit",
			"trial_id": "trial-unit", "kind": "run", "execution_mode": "single", "origin": "measured",
		},
		Plan: map[string]any{
			"schema_version": SchemaVersion, "plan_sha256": zeroHash,
			"experiment": map[string]any{"experiment_id": "exp-unit"},
		},
		Selection: map[string]any{
			"schema_version": SchemaVersion, "run_id": runID, "trial_id": "trial-unit",
			"case_ids": []string{"case-0"}, "scorer_sha256": zeroHash,
		},
		Config: map[string]any{
			"schema_version": SchemaVersion,
			"engine":         map[string]any{"adapter": "prism_llama_server_v1"},
			"model":          map[string]any{"display_name": "unit-model"},
			"generation":     map[string]any{"max_tokens": 16, "temperature": 0.0},
		},
		Bundle: map[string]any{
			"schema_version": SchemaVersion,
			"cases":          []any{map[string]any{"case_id": "case-0"}},
		},
	}
}

func sampleRequestBody(prompt string) map[string]any {
	return map[string]any{
		"model":      "unit-model",
		"messages":   []any{map[string]any{"role": "user", "content": prompt}},
		"stream":     true,
		"generation": map[string]any{"max_tokens": 16, "temperature": 0.0},
	}
}

func TestTrialJournalOpenAndPathSafety(t *testing.T) {
	tmp := t.TempDir()
	opts := minimalJournalOpts(tmp, "run-open-1")
	j, err := OpenTrialJournal(opts)
	if err != nil {
		t.Fatalf("OpenTrialJournal: %v", err)
	}
	defer j.Close()

	for _, name := range append([]string{"inputs.json"}, layout2CoreLogs...) {
		if _, err := os.Lstat(filepath.Join(j.Dir(), name)); err != nil {
			t.Fatalf("expected core file %s: %v", name, err)
		}
	}
	for _, absent := range []string{"external-cpu.jsonl", "request-environment.jsonl", "safety-checks.jsonl", "run.json", "summary.json", "records.jsonl"} {
		if _, err := os.Lstat(filepath.Join(j.Dir(), absent)); !os.IsNotExist(err) {
			t.Fatalf("unexpected file %s present before use", absent)
		}
	}

	// Reject existing directory (never overwrite).
	if _, err := OpenTrialJournal(opts); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("reopening existing run dir got %v, want os.ErrExist", err)
	}

	// Reject symlink run dir.
	linkPath := filepath.Join(tmp, "run-symlink")
	if err := os.Symlink(filepath.Join(tmp, "nonexistent-target"), linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	symOpts := minimalJournalOpts("", "run-symlink")
	symOpts.RunDir = linkPath
	if _, err := OpenTrialJournal(symOpts); !IsEvidenceCode(err, "unsafe_evidence_symlink") {
		t.Fatalf("symlink RunDir got %v, want unsafe_evidence_symlink", err)
	}

	// Preserve symlink/.. traversal order (link -> real/nested => link/.. == real, not anchor).
	realNested := filepath.Join(tmp, "real", "nested")
	anchorDir := filepath.Join(tmp, "anchor")
	if err := os.MkdirAll(realNested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(anchorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	anchorLink := filepath.Join(anchorDir, "link")
	if err := os.Symlink(realNested, anchorLink); err != nil {
		t.Fatal(err)
	}
	j2, err := OpenTrialJournal(minimalJournalOpts(anchorLink+"/../out", "run-dotdot"))
	if err != nil {
		t.Fatalf("OpenTrialJournal(symlink/..): %v", err)
	}
	defer j2.Close()
	wantReal, _ := ResolvePath(filepath.Join(tmp, "real", "out", "run-dotdot"))
	if j2.Dir() != wantReal {
		t.Fatalf("symlink/.. resolved to %q, want %q", j2.Dir(), wantReal)
	}
	if _, err := os.Lstat(filepath.Join(anchorDir, "out")); !os.IsNotExist(err) {
		t.Fatalf("lexical collapse occurred: %s should not exist", filepath.Join(anchorDir, "out"))
	}

	// Reject invalid RunID and auto-generate when omitted.
	if _, err := OpenTrialJournal(minimalJournalOpts(tmp, "../escape")); !IsEvidenceCode(err, "invalid_run_id") {
		t.Fatalf("invalid run_id got %v, want invalid_run_id", err)
	}
	autoOpts := minimalJournalOpts(tmp, "")
	delete(autoOpts.RunMeta, "run_id")
	delete(autoOpts.Selection, "run_id")
	jAuto, err := OpenTrialJournal(autoOpts)
	if err != nil {
		t.Fatalf("auto RunID OpenTrialJournal: %v", err)
	}
	defer jAuto.Close()
	if !isValidRunID(jAuto.RunID()) {
		t.Fatalf("generated invalid RunID: %q", jAuto.RunID())
	}
}

func TestTrialJournalFsyncPolicy(t *testing.T) {
	tmp := t.TempDir()
	nowNS := int64(1_000_000_000)
	opts := minimalJournalOpts(tmp, "run-fsync")
	opts.FlushInterval = 500 * time.Millisecond
	opts.MonotonicNS = func() int64 { return nowNS }

	j, err := OpenTrialJournal(opts)
	if err != nil {
		t.Fatalf("OpenTrialJournal: %v", err)
	}
	defer j.Close()

	synced := map[string]int{}
	j.syncFileFn = func(f *os.File) error {
		synced[filepath.Base(f.Name())]++
		return f.Sync()
	}

	reqID := "run-fsync:formal:1"
	body := sampleRequestBody("hello")
	if err := j.PrepareRequest(map[string]any{"request_id": reqID, "phase": "formal", "ordinal": 1, "body": body}); err != nil {
		t.Fatalf("PrepareRequest: %v", err)
	}
	if synced["request-bodies.jsonl"] != 1 {
		t.Fatalf("PrepareRequest fsync count = %d, want 1", synced["request-bodies.jsonl"])
	}
	// PrepareRequest flushes all initially pending created logs (including events.jsonl).
	if synced["events.jsonl"] != 1 {
		t.Fatalf("initial pending events.jsonl sync count = %d, want 1", synced["events.jsonl"])
	}

	// Immediate sync on request_started even within 10ms (< 500ms).
	nowNS += 10_000_000
	evBefore := synced["events.jsonl"]
	if err := j.AppendEvent(map[string]any{
		"event_type": "request_started", "phase": "formal", "request_id": reqID,
		"monotonic_ns": nowNS,
		"data":         map[string]any{"case_id": "case-0", "plan_index": 0, "attempt": 1, "body": body},
	}); err != nil {
		t.Fatalf("request_started: %v", err)
	}
	if synced["events.jsonl"] != evBefore+1 {
		t.Fatalf("request_started fsync count = %d, want %d", synced["events.jsonl"], evBefore+1)
	}

	// Non-critical event within 500ms must NOT fsync immediately.
	nowNS += 50_000_000
	evBefore = synced["events.jsonl"]
	if err := j.AppendEvent(map[string]any{
		"event_type": "content", "phase": "formal", "request_id": reqID,
		"monotonic_ns": nowNS, "data": map[string]any{"text": "hi"},
	}); err != nil {
		t.Fatalf("content: %v", err)
	}
	if synced["events.jsonl"] != evBefore {
		t.Fatalf("content within interval fsync count = %d, want %d", synced["events.jsonl"], evBefore)
	}

	// Once FlushInterval (500ms) elapses, periodic flush fsyncs events.jsonl.
	nowNS += 500_000_000
	if err := j.AppendEvent(map[string]any{
		"event_type": "content", "phase": "formal", "request_id": reqID,
		"monotonic_ns": nowNS, "data": map[string]any{"text": " world"},
	}); err != nil {
		t.Fatalf("content after interval: %v", err)
	}
	if synced["events.jsonl"] != evBefore+1 {
		t.Fatalf("content after FlushInterval fsync count = %d, want %d", synced["events.jsonl"], evBefore+1)
	}

	// Immediate sync on request_finished, score, run_stopped within 10ms each.
	for _, ev := range []map[string]any{
		{
			"event_type": "request_finished", "phase": "formal", "request_id": reqID,
			"monotonic_ns": nowNS + 10_000_000,
			"data": map[string]any{
				"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
				"error_category": nil, "protocol_complete": true,
				"t_send_ns": nowNS, "t_first_content_ns": nowNS + 1, "t_first_answer_ns": nowNS + 1,
				"t_terminal_ns": nowNS + 5_000_000, "content": "hi world", "reasoning": "",
				"completion_tokens": 2, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			},
		},
		{
			"event_type": "score", "phase": "scoring", "request_id": reqID,
			"monotonic_ns": nowNS + 20_000_000,
			"data": map[string]any{
				"schema_version": SchemaVersion, "category": "qa",
				"quality_state": "pass", "scorer_sha256": strings.Repeat("a", 64), "reason": nil,
			},
		},
		{
			"event_type": "run_stopped", "phase": "finalizing", "request_id": nil,
			"monotonic_ns": nowNS + 30_000_000,
			"data":         map[string]any{"reason": "plan_finished"},
		},
	} {
		nowNS += 10_000_000
		before := synced["events.jsonl"]
		if err := j.AppendEvent(ev); err != nil {
			t.Fatalf("%s: %v", ev["event_type"], err)
		}
		if synced["events.jsonl"] != before+1 {
			t.Fatalf("%s did not fsync immediately: got %d, want %d", ev["event_type"], synced["events.jsonl"], before+1)
		}
	}
}

func TestTrialJournalUnsealedCloseAndEngineObservation(t *testing.T) {
	tmp := t.TempDir()
	jUnsealed, err := OpenTrialJournal(minimalJournalOpts(tmp, "run-unsealed"))
	if err != nil {
		t.Fatalf("OpenTrialJournal: %v", err)
	}
	if err := jUnsealed.AppendEnvironment(map[string]any{"monotonic_ns": 1, "snapshot": map[string]any{"ok": true}}); err != nil {
		t.Fatalf("AppendEnvironment: %v", err)
	}
	if err := jUnsealed.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := jUnsealed.Close(); err != nil {
		t.Fatalf("second idempotent Close: %v", err)
	}
	if err := jUnsealed.AppendEnvironment(map[string]any{"monotonic_ns": 2, "snapshot": map[string]any{"ok": true}}); err == nil {
		t.Fatal("expected error appending after Close")
	}
	if lims, err := VerifyManifest(jUnsealed.Dir()); err != nil || len(lims) != 1 || lims[0] != "manifest_missing_unsealed_run" {
		t.Fatalf("unsealed VerifyManifest = %v, %v", lims, err)
	}

	// Seal with a valid local_openai_v1 engine_observation and verify manifest.json.
	opts := minimalJournalOpts(tmp, "run-engine-obs")
	jObs, err := OpenTrialJournal(opts)
	if err != nil {
		t.Fatalf("OpenTrialJournal(obs): %v", err)
	}
	engineObs := map[string]any{
		"mode":             "native",
		"engine":           LocalAdapter,
		"generation":       "/v1/chat/completions",
		"endpoints":        map[string]any{},
		"request_id_scope": "client_only",
		"native_cancel":    map[string]any{"value": nil, "missing_reason": "not_supported"},
		"process_evidence": "pid_bound",
		"definition":       LocalObservationDefinition,
		"family":           "llama-cpp",
	}
	manifest, err := jObs.Seal(TrialSealOptions{EngineObservation: engineObs})
	if err != nil {
		t.Fatalf("Seal(EngineObservation): %v", err)
	}
	if manifest["engine_observation"] == nil {
		t.Fatal("expected engine_observation in sealed manifest")
	}
	if lims, err := VerifyManifest(jObs.Dir()); err != nil || len(lims) != 0 {
		t.Fatalf("VerifyManifest(EngineObservation) = %v, %v", lims, err)
	}
}
