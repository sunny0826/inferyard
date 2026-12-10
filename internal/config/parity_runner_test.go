package config

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPython(t *testing.T, script string, stdin []byte, args ...string) []byte {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyExe string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyExe = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyExe != "" {
		cmdArgs := append([]string{"-B", "-c", script}, args...)
		cmd = exec.Command(pyExe, cmdArgs...)
	} else if uvPath, err := exec.LookPath("uv"); err == nil {
		cmdArgs := append([]string{"run", "--frozen", "--project", cliDir, "python", "-B", "-c", script}, args...)
		cmd = exec.Command(uvPath, cmdArgs...)
	} else {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func assertJSONParity(t *testing.T, label string, goVal any, pyBytes []byte) {
	t.Helper()
	goBytes, err := canonicaljson.MarshalCompact(goVal)
	if err != nil {
		t.Fatalf("%s: marshal go value: %v", label, err)
	}
	if bytes.Equal(goBytes, pyBytes) {
		return
	}
	var goPretty, pyPretty bytes.Buffer
	_ = json.Indent(&goPretty, goBytes, "", "  ")
	_ = json.Indent(&pyPretty, pyBytes, "", "  ")
	t.Fatalf("%s: canonical JSON mismatch (go %d bytes vs py %d bytes)\n--- GO ---\n%s\n--- PY ---\n%s",
		label, len(goBytes), len(pyBytes), goPretty.String(), pyPretty.String())
}

func writeTestBundle(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	src := filepath.Join(repoRoot(t), "cli", "tests", "fixtures", "contracts", "bundle.valid.json")
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read fixture bundle: %v", err)
	}
	dst := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatalf("write bundle: %v", err)
	}
	return dst, raw
}

func writeCanonicalJSONFile(t *testing.T, dst string, val any) (string, string) {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(val)
	if err != nil {
		t.Fatalf("marshal %s: %v", dst, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dst, err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
	return dst, evidence.SHA256Bytes(raw)
}

type ggufKV struct {
	key  string
	kind uint32
	val  any
}

func buildSyntheticGGUF(t *testing.T, version uint32, tensors uint64, kvs []ggufKV) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, version)
	_ = binary.Write(&buf, binary.LittleEndian, tensors)
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(kvs)))
	writeStr := func(s string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(s)))
		buf.WriteString(s)
	}
	for _, kv := range kvs {
		writeStr(kv.key)
		_ = binary.Write(&buf, binary.LittleEndian, kv.kind)
		switch kv.kind {
		case 0:
			buf.WriteByte(kv.val.(uint8))
		case 4:
			_ = binary.Write(&buf, binary.LittleEndian, kv.val.(uint32))
		case 5:
			_ = binary.Write(&buf, binary.LittleEndian, kv.val.(int32))
		case 6:
			_ = binary.Write(&buf, binary.LittleEndian, kv.val.(float32))
		case 7:
			if kv.val.(bool) {
				buf.WriteByte(1)
			} else {
				buf.WriteByte(0)
			}
		case 8:
			writeStr(kv.val.(string))
		case 9:
			items := kv.val.([]string)
			_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
			_ = binary.Write(&buf, binary.LittleEndian, uint64(len(items)))
			for _, item := range items {
				writeStr(item)
			}
		case 10:
			_ = binary.Write(&buf, binary.LittleEndian, kv.val.(uint64))
		default:
			t.Fatalf("unsupported test gguf kind %d", kv.kind)
		}
	}
	return buf.Bytes()
}

func makeExecutable(t *testing.T, p string, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatalf("write exe %s: %v", p, err)
	}
	res, err := resolvePath(p)
	if err != nil {
		t.Fatalf("resolve %s: %v", p, err)
	}
	return res
}

func requireDarwinArm64(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("mlx-lm local engine tests require darwin/arm64")
	}
}

func quoteTOML(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func stringsJoinTOML(items []string) string {
	parts := make([]string, len(items))
	for i, s := range items {
		parts[i] = quoteTOML(s)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}
