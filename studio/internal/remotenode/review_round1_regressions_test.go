package remotenode

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/studio/internal/remote"
)

func TestW4cReviewRemoteNodeStandardJobPreservesConfigurationSource(t *testing.T) {
	stateDir := t.TempDir()
	lockDir := t.TempDir()
	t.Setenv("INFERYARD_HOST_LOCK_DIR", lockDir)

	fx := newJobTestFixture(t, stateDir)
	// Write a distinctive TOML configuration containing comments and formatting so it is
	// byte-distinct from canonical JSON `_prepared_config.json`.
	submittedTOML := []byte("# Original operator submission comment\n" +
		"schema_version = 3\n\n" +
		"[device]\n" +
		"id = \"REVIEW-NODE-1\"\n" +
		"client_position = \"same_host_native\"\n\n" +
		"[endpoint]\n" +
		"url = \"http://127.0.0.1:48999\"\n" +
		"server_pid = 999999\n" +
		"process_start_ticks = 123456\n\n" +
		"[model]\n" +
		"display_name = \"demo-review\"\n" +
		"repo = \"test/demo\"\n" +
		"revision = \"v1\"\n" +
		"packing = \"Q4_K_M\"\n" +
		"local_path = " + mustTOMLQuote(fx.modelPath) + "\n" +
		"template_path = " + mustTOMLQuote(fx.templatePath) + "\n" +
		"template_sha256 = " + mustTOMLQuote(fx.templateSHA) + "\n\n" +
		"[engine]\n" +
		"adapter = \"prism_llama_server_v1\"\n" +
		"release = \"prism-b10743-adfffbe41\"\n" +
		"backend = \"cpu\"\n" +
		"binary_path = " + mustTOMLQuote(fx.binaryPath) + "\n" +
		"binary_sha256 = " + mustTOMLQuote(fx.binarySHA) + "\n" +
		"startup_args = [\"-m\", " + mustTOMLQuote(fx.modelPath) + ", \"--host\", \"127.0.0.1\", \"--port\", \"48999\", \"-ngl\", \"0\", \"-t\", \"4\", \"-tb\", \"8\", \"--reasoning\", \"off\", \"--no-cache-prompt\", \"--no-cache-idle-slots\", \"--cache-ram\", \"0\"]\n\n" +
		"[conditions]\n" +
		"context_size = 4096\n" +
		"threads = 4\n" +
		"threads_batch = 8\n" +
		"slots = 1\n" +
		"cache_policy = \"disabled\"\n" +
		"model_loaded = true\n" +
		"ac_online = true\n" +
		"profile = \"balanced\"\n" +
		"governor = \"powersave\"\n" +
		"epp = \"balance_performance\"\n" +
		"background_load = \"synthetic\"\n\n" +
		"[generation]\n" +
		"seed = 42\n" +
		"seed_support = \"supported\"\n" +
		"temperature = 0.0\n" +
		"top_k = 40\n" +
		"top_p = 1.0\n" +
		"min_p = 0.0\n" +
		"presence_penalty = 0.0\n" +
		"repeat_penalty = 1.0\n" +
		"max_tokens = 64\n" +
		"reasoning_mode = \"off\"\n" +
		"stop = []\n\n" +
		"[execution]\n" +
		"concurrency = 1\n" +
		"repeats = 1\n" +
		"order = \"fixed\"\n" +
		"timeout_seconds = 30\n" +
		"warmup_count = 0\n" +
		"warmup_prompt = \"准备就绪\"\n" +
		"probe_prompt = \"请回答北京\"\n" +
		"idle_wait_seconds = 5\n\n" +
		"[telemetry]\n" +
		"interval_ms = 50\n" +
		"baseline_seconds = 0\n" +
		"system_memory_required = true\n" +
		"service_rss_required = false\n" +
		"window_definition = \"v1\"\n\n" +
		"[evidence]\n" +
		"parameter_evidence = []\n" +
		"service_evidence = []\n\n" +
		"[output]\n" +
		"root = " + mustTOMLQuote(filepath.Join(stateDir, "runs")) + "\n" +
		"min_disk_bytes = 5368709120\n" +
		"min_available_memory_bytes = 1073741824\n\n" +
		"[bundle]\n" +
		"path = " + mustTOMLQuote(fx.bundlePath) + "\n" +
		"version = \"3.1.0\"\n")

	cfgFile := filepath.Join(stateDir, "submitted.toml")
	if err := os.WriteFile(cfgFile, submittedTOML, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := newJobManager(stateDir, nil, nil, func(remote.ControlV2Frame) {})
	defer mgr.Close()
	outRoot := filepath.Join(stateDir, "runs")
	res, rpcErr := mgr.Start(context.Background(), map[string]any{
		"job_id":      "job-source-preserve",
		"config_path": cfgFile,
		"output_root": outRoot,
	})
	if rpcErr != nil {
		t.Fatalf("JobManager.Start failed: %+v", rpcErr)
	}
	rec, _ := res.(map[string]any)
	jobID := stringField(rec, "job_id")
	if jobID != "job-source-preserve" {
		t.Fatalf("unexpected start record: %+v", res)
	}
	// Wait for the default production worker to seal evidence (preflight blocks cleanly on dead PID).
	doneRec := waitJobTerminalState(t, mgr, jobID, 15*time.Second)
	evDir := stringField(doneRec, "evidence_dir")
	if evDir == "" {
		t.Fatalf("expected sealed evidence_dir in terminal job record, got %+v", doneRec)
	}
	ev, err := evidence.LoadTrialEvidence(evDir, evidence.LoadOptions{AllowUnsealed: false})
	if err != nil {
		t.Fatalf("LoadTrialEvidence: %v", err)
	}
	cfgSrc, err := ev.ConfigurationSource()
	if err != nil {
		t.Fatalf("ConfigurationSource: %v", err)
	}
	if cfgSrc.MediaType != "application/toml" {
		t.Fatalf("configuration_source.MediaType = %q, want application/toml", cfgSrc.MediaType)
	}
	if !bytes.Equal(cfgSrc.Data, submittedTOML) {
		t.Fatalf("configuration_source bytes do not match submitted TOML (got %d bytes, want %d bytes)", len(cfgSrc.Data), len(submittedTOML))
	}
}

func TestW4cReviewDirtyRecoveryFieldsHonorsHostLockDirEnv(t *testing.T) {
	lockDir := t.TempDir()
	t.Setenv("INFERYARD_HOST_LOCK_DIR", lockDir)

	lockPath := filepath.Join(lockDir, hostlock.LockFileName)
	statePath := filepath.Join(lockDir, hostlock.StateFileName)
	lk, err := hostlock.Acquire(lockPath, statePath)
	if err != nil {
		t.Fatalf("hostlock.Acquire: %v", err)
	}
	// Mark dirty with a dead PID so dirtyRecoveryFields should recover the token from lockDir.
	tok, err := lk.MarkDirty("dead-run", "http://127.0.0.1:48998", 999997, 777777, "req-dead", "run")
	if err != nil {
		_ = lk.Release()
		t.Fatalf("MarkDirty: %v", err)
	}
	_ = lk.Release()

	gotTok, gotNote := dirtyRecoveryFields(jobServiceEndpoint{})
	if gotTok != tok || gotNote == "" {
		t.Fatalf("dirtyRecoveryFields with INFERYARD_HOST_LOCK_DIR = (%q, %q), want (%q, non-empty)", gotTok, gotNote, tok)
	}

	// Now mark dirty with current live PID -> must NOT return a recovery token.
	pid := os.Getpid()
	ticks, err := platforms.ProcessStartTicks(pid)
	if err != nil {
		t.Fatalf("ProcessStartTicks: %v", err)
	}
	lk2, err := hostlock.Acquire(lockPath, statePath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = lk2.MarkDirty("live-run", "http://127.0.0.1:48998", int64(pid), ticks, "req-live", "run")
	_ = lk2.Release()

	if liveTok, _ := dirtyRecoveryFields(jobServiceEndpoint{}); liveTok != "" {
		t.Fatalf("expected empty recovery token for live process in INFERYARD_HOST_LOCK_DIR, got %q", liveTok)
	}
}

type jobSourceFixture struct {
	modelPath    string
	binaryPath   string
	binarySHA    string
	templatePath string
	templateSHA  string
	bundlePath   string
}

func newJobTestFixture(t *testing.T, dir string) jobSourceFixture {
	t.Helper()
	writeF := func(name string, data []byte) (string, string) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o700); err != nil {
			t.Fatal(err)
		}
		return p, evidence.SHA256Bytes(data)
	}
	modelPath, _ := writeF("model.gguf", []byte("gguf-data"))
	binPath, binSHA := writeF("llama-server", []byte("#!/bin/sh\n"))
	tmplPath, tmplSHA := writeF("chat.jinja", []byte("{{ messages }}\n"))
	bundleDoc := map[string]any{
		"schema_version": int64(3),
		"bundle_id":      "test-review-v3",
		"version":        "3.1.0",
		"language":       "zh-CN",
		"task_protocol":  "quality",
		"license_note":   "synthetic unit test bundle",
		"answer_policy": map[string]any{
			"ignore_empty_lines":    true,
			"instruction_newlines":  "crlf_to_lf",
			"reasoning":             "separate_channel_excluded_content_unchanged",
			"strip_line_edges":      true,
			"unicode_normalization": "none",
		},
		"cases": []any{
			map[string]any{
				"case_id":          "math-01",
				"category":         "math",
				"prompt":           "计算1+1米",
				"reference_answer": "2米",
				"rules":            map[string]any{"expected": 2, "unit": "米", "absolute_tolerance": 0, "relative_tolerance": 0},
			},
		},
	}
	bundleBytes, err := canonicaljson.MarshalCompact(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath, _ := writeF("bundle.json", bundleBytes)
	return jobSourceFixture{
		modelPath: modelPath, binaryPath: binPath, binarySHA: binSHA,
		templatePath: tmplPath, templateSHA: tmplSHA, bundlePath: bundlePath,
	}
}

func mustTOMLQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
