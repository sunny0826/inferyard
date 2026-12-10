package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func w3bAppendGGUFString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.LittleEndian, uint64(len(s)))
	buf.WriteString(s)
}

func w3bWriteGGUF(t *testing.T, p, name string, ctxLen uint32) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	type kv struct {
		k string
		v any
	}
	kvs := []kv{
		{"general.name", name},
		{"general.architecture", "qwen3"},
		{"qwen3.context_length", ctxLen},
		{"qwen3.block_count", uint32(8)},
		{"tokenizer.chat_template", "{% for m in messages %}{{ m.content }}{% endfor %}"},
	}
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(12))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kvs)))
	for _, item := range kvs {
		w3bAppendGGUFString(&buf, item.k)
		switch v := item.v.(type) {
		case string:
			_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
			w3bAppendGGUFString(&buf, v)
		case uint32:
			_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
			_ = binary.Write(&buf, binary.LittleEndian, v)
		}
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func w3bFakeLlamaBin(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exeName := "llama-server"
	script := "#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(dir, exeName)
	if err := os.WriteFile(exePath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		_ = os.WriteFile(filepath.Join(dir, "libggml-base.dylib"), []byte("dylib-base"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "libggml-metal.dylib"), []byte("dylib-metal"), 0o644)
	}
	return exePath
}

func w3bWriteInstallation(t *testing.T, p, family, exe, cwd string) string {
	t.Helper()
	doc := map[string]any{
		"schema_version":    3,
		"definition":        config.LocalInstallationDefinition,
		"family":            family,
		"executable":        exe,
		"working_directory": cwd,
		"runtime_roots":     []string{cwd},
		"environment":       map[string]string{},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func w3bRunAndCompareSameOut(
	t *testing.T, label, root, goBin string, env []string, args []string, cleanDirs ...string,
) (map[string][]byte, map[string][]byte) {
	t.Helper()
	goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
	if goCode != 0 {
		t.Fatalf("%s Go exit=%d stderr=%q stdout=%s", label, goCode, goErr, goOut)
	}
	goFiles := w3bSnapshotDirs(t, label+" go", cleanDirs, true)
	pyCode, pyOut, pyErr := runW2bPythonCLI(t, root, env, args...)
	if pyCode != 0 {
		t.Fatalf("%s Python exit=%d stderr=%q stdout=%s", label, pyCode, pyErr, pyOut)
	}
	if string(goErr) != string(pyErr) {
		t.Errorf("%s stderr mismatch:\nGO: %q\nPY: %q", label, goErr, pyErr)
	}
	if gC, pC := canonicalizeJSON(t, label+" go", goOut), canonicalizeJSON(t, label+" py", pyOut); gC != pC {
		t.Errorf("%s stdout JSON mismatch:\nGO: %s\nPY: %s", label, gC, pC)
	}
	return goFiles, w3bSnapshotDirs(t, label+" py", cleanDirs, false)
}

func w3bSnapshotDirs(t *testing.T, label string, dirs []string, remove bool) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatalf("%s read dir %s: %v", label, d, err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			raw, rErr := os.ReadFile(filepath.Join(d, e.Name()))
			if rErr != nil {
				t.Fatal(rErr)
			}
			out[d+"/"+e.Name()] = raw
		}
		if remove {
			if err := os.RemoveAll(d); err != nil {
				t.Fatal(err)
			}
		}
	}
	return out
}

func TestW3bBindHelperProcess(t *testing.T) {
	mode := os.Getenv("GO_W3B_BIND_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "sleep":
		_, _ = fmt.Printf("READY %d\n", os.Getpid())
		_, _ = io.ReadAll(os.Stdin)
	case "listen":
		portStr := "0"
		for i := 1; i < len(os.Args); i++ {
			if os.Args[i] == "--port" && i+1 < len(os.Args) {
				portStr = os.Args[i+1]
				break
			}
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:"+portStr)
		if err != nil {
			os.Exit(2)
		}
		defer func() { _ = ln.Close() }()
		_, _ = fmt.Printf("READY %d\n", os.Getpid())
		_, _ = io.ReadAll(os.Stdin)
	}
	os.Exit(0)
}

func w3bFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func w3bStartBindHelper(t *testing.T, mode, dir string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO_W3B_BIND_HELPER_MODE="+mode)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper (%s): %v", mode, err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("helper (%s) ready failed: line=%q err=%v", mode, line, err)
	}
	return cmd
}

func w3bWriteBindLocalCandidate(t *testing.T, root, dir, exeResolved string, port int) (candPath, workDir, modelPath string) {
	t.Helper()
	workDir = filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundlePath := writeConfigParityBundle(t, root, dir)
	modelPath = w3bWriteGGUF(t, filepath.Join(dir, "model.gguf"), "BindLocal", 16384)
	tplBytes := []byte("{{ messages[0].content }}")
	tplPath := filepath.Join(dir, "chat.jinja")
	_ = os.WriteFile(tplPath, tplBytes, 0o600)
	exeID, err := config.HashFile(context.Background(), exeResolved, "")
	if err != nil {
		t.Fatal(err)
	}
	rtDoc := map[string]any{
		"schema_version": int64(3),
		"definition":     config.LocalRuntimeDefinition,
		"installation": map[string]any{
			"schema_version": int64(3), "definition": config.LocalInstallationDefinition,
			"family": "llama-cpp", "executable": exeResolved, "working_directory": workDir,
			"runtime_roots": []any{workDir}, "environment": map[string]any{},
		},
		"python": nil,
		"roots": []any{map[string]any{
			"path": exeResolved,
			"entries": []any{map[string]any{
				"path": filepath.Base(exeResolved), "sha256": exeID.SHA256, "size": exeID.Size, "symlink": nil,
			}},
		}},
		"unresolved_libraries": []any{},
	}
	rtRaw, err := canonicaljson.MarshalCompact(rtDoc)
	if err != nil {
		t.Fatal(err)
	}
	rtPath := filepath.Join(dir, "runtime.json")
	_ = os.WriteFile(rtPath, rtRaw, 0o600)
	startupArgs := []string{
		"-test.run=^TestW3bBindHelperProcess$", "--",
		"-m", modelPath, "-c", "4096", "-ngl", "99",
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
	}
	quoted := make([]string, len(startupArgs))
	for i, a := range startupArgs {
		quoted[i] = quoteConfigTOML(a)
	}
	tomlText := fmt.Sprintf(`schema_version = 3
definition = "local-engine-config.v1"
[device]
id = "LAB-W3B-001"
client_position = "same_host_native"
[model]
display_name = "W3b Local Bind"
repo = "local"
revision = "local"
kind = "gguf"
local_path = %s
packing = "GGUF"
template_path = %s
template_sha256 = %s
[engine]
adapter = "local_openai_v1"
family = "llama-cpp"
backend = "cpu"
installation_path = %s
installation_sha256 = %s
startup_args = [%s]
working_directory = %s
served_model = "w3b-local"
[engine.environment]
[endpoint]
url = "http://127.0.0.1:%d"
server_pid = 1
process_start_ticks = 1
[bundle]
path = %s
version = "fixture-v1"
[generation]
temperature = 0
max_tokens = 256
reasoning_mode = "off"
[conditions]
context_size = 4096
cache_policy = "unknown"
ac_online = true
profile = "balanced"
governor = "unknown"
epp = "unknown"
model_loaded = true
background_load = "idle"
[safety]
interval_seconds = 1
check_environment = false
[output]
root = "results"
`,
		quoteConfigTOML(modelPath), quoteConfigTOML(tplPath), quoteConfigTOML(evidence.SHA256Bytes(tplBytes)),
		quoteConfigTOML(rtPath), quoteConfigTOML(evidence.SHA256Bytes(rtRaw)),
		strings.Join(quoted, ", "), quoteConfigTOML(workDir), port, quoteConfigTOML(bundlePath),
	)
	candPath = filepath.Join(dir, "candidate.toml")
	if err := os.WriteFile(candPath, []byte(tomlText), 0o600); err != nil {
		t.Fatal(err)
	}
	return candPath, workDir, modelPath
}
