package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestW3bServePrepareRepeatAndBracketCPUParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	gguf := w3bWriteGGUF(t, filepath.Join(tmp, "models", "qwen3.gguf"), "Qwen3-Repeat", 16384)
	llamaDir := filepath.Join(tmp, "engines", "llama-bin")
	llamaExe := w3bFakeLlamaBin(t, llamaDir)

	// 1. Repeat serve prepare into the same --out directory updates serve-plan.json (2048 -> 4096).
	goOut := filepath.Join(tmp, "repeat-go")
	pyOut := filepath.Join(tmp, "repeat-py")
	for _, ctxSize := range []string{"2048", "4096"} {
		gCode, gStdout, gStderr := runCLI(t, root, env, goBin,
			"serve", "prepare", "--model", gguf, "--engine", llamaExe,
			"--context-size", ctxSize, "--port", "48945", "--out", goOut,
		)
		pCode, pStdout, pStderr := runW2bPythonCLI(t, root, env,
			"serve", "prepare", "--model", gguf, "--engine", llamaExe,
			"--context-size", ctxSize, "--port", "48945", "--out", pyOut,
		)
		if gCode != 0 || pCode != 0 {
			t.Fatalf("repeat ctx=%s exit go=%d (%s) py=%d (%s)", ctxSize, gCode, gStderr, pCode, pStderr)
		}
		if strings.ReplaceAll(canonicalizeJSON(t, "go repeat", gStdout), goOut, "<OUT>") !=
			strings.ReplaceAll(canonicalizeJSON(t, "py repeat", pStdout), pyOut, "<OUT>") {
			t.Fatalf("repeat ctx=%s stdout mismatch:\nGO=%s\nPY=%s", ctxSize, gStdout, pStdout)
		}
		gDisk, err := os.ReadFile(filepath.Join(goOut, "serve-plan.json"))
		if err != nil {
			t.Fatalf("read go serve-plan.json: %v", err)
		}
		pDisk, err := os.ReadFile(filepath.Join(pyOut, "serve-plan.json"))
		if err != nil {
			t.Fatalf("read py serve-plan.json: %v", err)
		}
		if canonicalizeJSON(t, "go disk", gDisk) != canonicalizeJSON(t, "py disk", pDisk) {
			t.Fatalf("repeat ctx=%s disk serve-plan.json mismatch:\nGO=%s\nPY=%s", ctxSize, gDisk, pDisk)
		}
	}

	// 2. CPU-only engine in a directory containing glob brackets ("[CPU]") must emit -ngl 0 on both CLIs.
	if runtime.GOOS == "darwin" {
		cpuDir := filepath.Join(tmp, "engines", "llama [CPU]")
		if err := os.MkdirAll(cpuDir, 0o755); err != nil {
			t.Fatal(err)
		}
		cpuExe := filepath.Join(cpuDir, "llama-server")
		if err := os.WriteFile(cpuExe, []byte("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cpuDir, "libggml-base.dylib"), []byte("cpu-only"), 0o644); err != nil {
			t.Fatal(err)
		}
		outBrackets := filepath.Join(tmp, "serve-brackets")
		gFiles, pFiles := w3bRunAndCompareSameOut(t, "serve-cpu-brackets", root, goBin, env, []string{
			"serve", "prepare", "--model", gguf, "--engine", cpuExe,
			"--context-size", "4096", "--port", "48946", "--out", outBrackets,
		}, outBrackets)
		if canonicalizeJSON(t, "go cpu brackets", gFiles[outBrackets+"/serve-plan.json"]) !=
			canonicalizeJSON(t, "py cpu brackets", pFiles[outBrackets+"/serve-plan.json"]) {
			t.Fatalf("serve-cpu-brackets serve-plan.json mismatch")
		}
		var plan map[string]any
		if err := json.Unmarshal(gFiles[outBrackets+"/serve-plan.json"], &plan); err != nil {
			t.Fatal(err)
		}
		rawArgv, _ := plan["argv"].([]any)
		argv := make([]string, 0, len(rawArgv))
		for _, item := range rawArgv {
			if s, ok := item.(string); ok {
				argv = append(argv, s)
			}
		}
		if idx := slices.Index(argv, "-ngl"); idx < 0 || argv[idx+1] != "0" {
			t.Fatalf("expected -ngl 0 for llama [CPU], got %v", argv)
		}
	}
}

func w3bWriteLargeVocabGGUF(t *testing.T, p string, vocabCount int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	writeStr := func(s string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(s)))
		buf.WriteString(s)
	}
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(12))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(4))
	// KV 1: large string array (tokenizer.ggml.tokens) to exercise mid-read cancellation.
	writeStr("tokenizer.ggml.tokens")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(9)) // array
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8)) // string elements
	_ = binary.Write(&buf, binary.LittleEndian, uint64(vocabCount))
	for i := 0; i < vocabCount; i++ {
		writeStr("tok")
	}
	// KV 2..4: valid model metadata after the large array.
	writeStr("general.name")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
	writeStr("LargeVocab")
	writeStr("general.architecture")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
	writeStr("qwen3")
	writeStr("qwen3.context_length")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16384))
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestW3bServePrepareSIGINTDuringGGUFReadReturns130(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX SIGINT test")
	}
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	largeGGUF := w3bWriteLargeVocabGGUF(t, filepath.Join(tmp, "large-vocab.gguf"), 500000)
	llamaExe := w3bFakeLlamaBin(t, filepath.Join(tmp, "llama"))
	outDir := filepath.Join(tmp, "sigint-serve-out")

	cmd := exec.Command(goBin,
		"serve", "prepare", "--model", largeGGUF, "--engine", llamaExe,
		"--context-size", "4096", "--port", "48947", "--out", outDir,
	)
	cmd.Dir = root
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start serve prepare: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(outDir); err == nil && info.IsDir() {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("signal SIGINT: %v", err)
	}
	waitErr := cmd.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) || exitErr.ExitCode() != 130 {
		t.Fatalf("expected exit 130 on SIGINT, got err=%v stdout=%s stderr=%q", waitErr, stdout.String(), stderr.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("invalid stdout JSON: %v\nraw=%s", err, stdout.String())
	}
	lims, _ := payload["limitations"].([]any)
	if payload["status"] != "interrupted" || len(lims) != 1 || lims[0] != "cancelled" {
		t.Fatalf("unexpected SIGINT payload: %+v", payload)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "serve-plan.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected serve-plan.json absent after SIGINT, stat err=%v", statErr)
	}
}
