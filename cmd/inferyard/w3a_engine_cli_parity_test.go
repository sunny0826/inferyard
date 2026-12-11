package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeMockTarGz(t *testing.T, dest string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for name, body := range files {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func hasTransferProgressStage(stderr, wantStage string) bool {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Event string `json:"event"`
			Stage string `json:"stage"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil && ev.Event == "transfer.progress" && ev.Stage == wantStage {
			return true
		}
	}
	return false
}

func TestW3aEngineAcquireAndPrepareCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	existingOut := filepath.Join(tmp, "existing-out")
	if err := os.MkdirAll(existingOut, 0o755); err != nil {
		t.Fatal(err)
	}
	freshOut := filepath.Join(tmp, "fresh-out")
	validURL := "https://github.com/ggml-org/llama.cpp/releases/download/b1/llama-b1-bin.tar.gz"
	rtURL := "https://github.com/ggml-org/llama.cpp/releases/download/b1/cudart.zip"

	cases := [][]string{
		{"engine", "acquire", "--source", "http://example.com/llama.tar.gz", "--out", freshOut},
		{"engine", "acquire", "--source", validURL, "--out", freshOut, "--timeout-seconds", "0"},
		{"engine", "acquire", "--source", validURL, "--out", freshOut, "--timeout-seconds", "-1"},
		{"engine", "acquire", "--source", validURL, "--out", freshOut, "--proxy-origin", ""},
		{"engine", "acquire", "--source", validURL, "--out", existingOut},
		{"engine", "prepare", "--source", "http://example.com/llama.tar.gz", "--out", freshOut},
		{"engine", "prepare", "--source", validURL, "--out", freshOut, "--expected-sha256", "not-hex"},
		{"engine", "prepare", "--source", validURL, "--out", freshOut, "--expected-sha256", ""},
		{"engine", "prepare", "--source", validURL, "--out", freshOut, "--runtime-source", rtURL, "--runtime-expected-sha256", ""},
		{"engine", "prepare", "--source", validURL, "--out", freshOut, "--runtime-expected-sha256", strings.Repeat("a", 64)},
		{"engine", "prepare", "--source", validURL, "--out", freshOut, "--timeout-seconds", "0"},
		{"engine", "prepare", "--source", validURL, "--out", freshOut, "--proxy-origin", "http://user:pass@127.0.0.1:8080"},
		{"engine", "prepare", "--source", validURL, "--out", existingOut},
	}
	for _, args := range cases {
		canon, _ := assertGoCLIExpect(t, root, goBin, env, args, 2, true)
		if !strings.Contains(canon, `"status":"blocked"`) {
			t.Errorf("%v expected status=blocked: %s", args, canon)
		}
	}
}

func TestW3aEngineVenvStrataAndPolystrataCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	freshOut := filepath.Join(tmp, "fresh-engine-out")
	existingOut := filepath.Join(tmp, "existing-engine-out")
	if err := os.MkdirAll(existingOut, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"engine", "prepare-venv", "--family", "mlx-lm", "--out", freshOut},
		{"engine", "prepare-venv", "--family", "vllm", "--out", filepath.Join(tmp, "missing-venv"), "--upgrade", "--package", "vllm"},
		{"engine", "prepare-strata", "--out", freshOut, "--expected-sha256", "bad"},
		{"engine", "prepare-strata", "--out", freshOut, "--expected-sha256", ""},
		{"engine", "prepare-strata", "--out", freshOut, "--feed", "http://insecure.example/feed"},
		{"engine", "prepare-strata", "--out", freshOut, "--timeout-seconds", "0"},
		{"engine", "prepare-strata", "--out", freshOut, "--proxy-origin", ""},
		{"engine", "prepare-polystrata", "--out", freshOut, "--expected-sha256", "bad"},
		{"engine", "prepare-polystrata", "--out", freshOut, "--expected-sha256", ""},
		{"engine", "prepare-polystrata", "--out", freshOut, "--engine-only", "--prebuilt-expected-sha256", ""},
		{"engine", "prepare-polystrata", "--out", freshOut, "--context", "0"},
		{"engine", "prepare-polystrata", "--out", freshOut, "--timeout-seconds", "0"},
		{"engine", "prepare-polystrata", "--out", freshOut, "--proxy-origin", ""},
		{"engine", "prepare-polystrata", "--out", existingOut},
	}
	for _, args := range cases {
		canon, _ := assertGoCLIExpect(t, root, goBin, env, args, 2, true)
		if !strings.Contains(canon, `"status":"blocked"`) {
			t.Errorf("%v expected status=blocked: %s", args, canon)
		}
	}
}

func TestW3aProgressStreamStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock uv fixture")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)

	// 1. engine prepare-venv --progress-stream emits creating_venv NDJSON on stderr before uv error.
	fakeUVDir := filepath.Join(tmp, "uv-bin")
	if err := os.MkdirAll(fakeUVDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeUV := filepath.Join(fakeUVDir, "uv")
	if err := os.WriteFile(fakeUV, []byte("#!/bin/sh\necho 'error: mock uv failure' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	venvEnv := w2bEnvWithOverrides(map[string]string{
		"INFERYARD_NO_DAEMON": "1",
		"INFERYARD_UV_DIR":    fakeUVDir,
	})
	goVenvOut := filepath.Join(tmp, "go-venv")
	gCode, gOut, gErr := runCLI(t, root, venvEnv, goBin,
		"engine", "prepare-venv", "--family", "mlx-lm", "--out", goVenvOut, "--package", "mlx-lm", "--progress-stream",
	)
	if gCode != 2 {
		t.Fatalf("prepare-venv progress exit=%d (%s), want 2", gCode, gErr)
	}
	_ = canonicalizeJSON(t, "prepare-venv", gOut)
	if !strings.Contains(string(gOut), `"engine_install_failed"`) {
		t.Errorf("expected engine_install_failed limitation: %s", gOut)
	}
	if !hasTransferProgressStage(string(gErr), "creating_venv") {
		t.Errorf("expected creating_venv NDJSON progress on stderr:\n%s", gErr)
	}
	if !strings.Contains(string(gErr), "engine venv preparation failed: engine_install_failed (error: mock uv failure)") {
		t.Errorf("unexpected Go prepare-venv stderr: %q", string(gErr))
	}

	// 2. engine prepare-strata --progress-stream emits preflight NDJSON on local invalid-layout archive.
	badStrata := filepath.Join(tmp, "strata-control-0.1.74-macos-arm64.tar.gz")
	writeMockTarGz(t, badStrata, map[string]string{"README.txt": "not a terminal"})
	strataEnv := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})
	gSCode, gSOut, gSErr := runCLI(t, root, strataEnv, goBin,
		"engine", "prepare-strata", "--out", filepath.Join(tmp, "strata-go"),
		"--terminal", badStrata, "--skip-engine", "--progress-stream",
	)
	if gSCode != 2 {
		t.Fatalf("prepare-strata progress exit=%d (%s), want 2", gSCode, gSErr)
	}
	doc := decodeJSONMap(t, "prepare-strata", gSOut)
	if doc["status"] != "blocked" {
		t.Errorf("expected blocked status: %s", gSOut)
	}
	if !hasTransferProgressStage(string(gSErr), "preflight") {
		t.Errorf("expected preflight NDJSON progress on stderr:\n%s", gSErr)
	}
}
