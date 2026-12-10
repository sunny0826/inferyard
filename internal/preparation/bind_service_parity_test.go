package preparation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"inferyard/internal/provisioning"
)

const bindPyScript = `
import json, sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.config import service_binding
from inferyard.config.loader import load_config
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.local_engines.service import verify_bound_service
from inferyard.provisioning.preparation_io import PreparationError

payload = json.loads(sys.argv[1])
mode = payload.get("mode", "bind")

if mode == "verify_bound":
    cfg = load_config(Path(payload["config"])).config.to_dict()
    svc = verify_bound_service(cfg)
    sys.stdout.buffer.write(json_bytes({"ok": True, "pid": svc["pid"]}))
    raise SystemExit(0)

req = SimpleNamespace(
    command="config bind",
    candidate=Path(payload["candidate"]),
    server_pid=payload["pid"],
    endpoint_url=payload["endpoint"],
    out=Path(payload["out"]),
)
try:
    res = service_binding.prepare(req)
    sys.stdout.buffer.write(json_bytes({"ok": True, "result": res}))
except PreparationError as exc:
    sys.stdout.buffer.write(json_bytes({"ok": False, "kind": "preparation", "code": exc.reason}))
except PreflightError as exc:
    sys.stdout.buffer.write(json_bytes({"ok": False, "kind": "preflight", "code": str(exc)}))
except ContractError as exc:
    sys.stdout.buffer.write(json_bytes({"ok": False, "kind": "contract", "field": exc.path, "code": exc.reason}))
`

func bindParityRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func bindRunPython(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	root := bindParityRepoRoot(t)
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
	argBytes, _ := json.Marshal(payload)
	var cmd *exec.Cmd
	if pyExe != "" {
		cmd = exec.Command(pyExe, "-B", "-c", bindPyScript, string(argBytes))
	} else if uvPath, err := exec.LookPath("uv"); err == nil {
		cmd = exec.Command(uvPath, "run", "--frozen", "--project", cliDir, "python", "-B", "-c", bindPyScript, string(argBytes))
	} else {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python bind helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	parsed, err := canonicaljson.ParseStrict(stdout.Bytes())
	if err != nil {
		t.Fatalf("parse python output: %v\nraw=%s", err, stdout.String())
	}
	return parsed.(map[string]any)
}

func bindAssertCanonEqual(t *testing.T, label string, goVal, pyVal any) {
	t.Helper()
	gb, err := canonicaljson.MarshalCompact(goVal)
	if err != nil {
		t.Fatalf("%s marshal go: %v", label, err)
	}
	pb, err := canonicaljson.MarshalCompact(pyVal)
	if err != nil {
		t.Fatalf("%s marshal py: %v", label, err)
	}
	if !bytes.Equal(gb, pb) {
		t.Fatalf("%s mismatch:\n--- GO ---\n%s\n--- PY ---\n%s", label, string(gb), string(pb))
	}
}

func bindReadJSONStrict(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	parsed, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return parsed.(map[string]any)
}

func TestBindServiceParityLocalLlamaCpp(t *testing.T) {
	tmp := t.TempDir()
	resTmp, _ := evidence.ResolvePathStrict(tmp)
	exeResolved, err := evidence.ResolvePathStrict(os.Args[0])
	if err != nil {
		t.Fatalf("resolve exe: %v", err)
	}
	port := bindTestFreePort(t)
	fix := bindTestBuildLlamaLocalFixture(t, resTmp, exeResolved, port, []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", "$MODEL", "-c", "4096", "-ngl", "99",
		"--host", "127.0.0.1", "--port", "$PORT",
	})
	liveArgs := []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", fix.modelPath, "-c", "4096", "-ngl", "99",
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
	}
	cmd, _, _ := bindTestStartHelper(t, "listen", fix.workDir, liveArgs...)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	outDir := filepath.Join(resTmp, "bound-local")

	goRes, err := BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: cmd.Process.Pid, Endpoint: endpoint, OutDir: outDir,
	})
	if err != nil {
		t.Fatalf("Go BindService(local): %v", err)
	}
	goBindingRaw, err := os.ReadFile(filepath.Join(outDir, "binding.json"))
	if err != nil {
		t.Fatalf("read go binding.json: %v", err)
	}
	goCfg, err := config.LoadConfig(filepath.Join(outDir, "config.toml"))
	if err != nil {
		t.Fatalf("load go config.toml: %v", err)
	}
	goPrep := bindReadJSONStrict(t, filepath.Join(outDir, "preparation.json"))

	// Verify Python's live verify_bound_service accepts Go's bound config + binding.json!
	pyVerify := bindRunPython(t, map[string]any{
		"mode":   "verify_bound",
		"config": filepath.Join(outDir, "config.toml"),
	})
	if pyVerify["ok"] != true {
		t.Fatalf("Python verify_bound_service rejected Go binding: %#v", pyVerify)
	}

	if err := os.RemoveAll(outDir); err != nil {
		t.Fatalf("cleanup outDir: %v", err)
	}

	pyOut := bindRunPython(t, map[string]any{
		"candidate": fix.candidatePath, "pid": cmd.Process.Pid, "endpoint": endpoint, "out": outDir,
	})
	if pyOut["ok"] != true {
		t.Fatalf("Python bind failed: %#v", pyOut)
	}
	pyBindingRaw, err := os.ReadFile(filepath.Join(outDir, "binding.json"))
	if err != nil {
		t.Fatalf("read py binding.json: %v", err)
	}
	if !bytes.Equal(goBindingRaw, pyBindingRaw) {
		t.Fatalf("binding.json byte-for-byte mismatch:\n--- GO ---\n%s\n--- PY ---\n%s", goBindingRaw, pyBindingRaw)
	}
	pyCfg, err := config.LoadConfig(filepath.Join(outDir, "config.toml"))
	if err != nil {
		t.Fatalf("load py config.toml: %v", err)
	}
	pyPrep := bindReadJSONStrict(t, filepath.Join(outDir, "preparation.json"))

	bindAssertCanonEqual(t, "local return payload", goRes, pyOut["result"])
	bindAssertCanonEqual(t, "local config.toml semantic", goCfg, pyCfg)
	bindAssertCanonEqual(t, "local preparation.json", goPrep, pyPrep)
}

func TestBindServiceParityCommunity(t *testing.T) {
	tmp := t.TempDir()
	resTmp, _ := evidence.ResolvePathStrict(tmp)
	port := bindTestFreePort(t)
	candArgs := []string{"-test.run=^TestBindServiceHelperProcess$", "--", "--host", "127.0.0.1", "--port", "8080"}
	fix := bindTestBuildCommunityFixture(t, resTmp, candArgs, 8080)
	liveArgs := []string{"-test.run=^TestBindServiceHelperProcess$", "--", "--host", "127.0.0.1", "--port", strconv.Itoa(port)}
	cmd, _, _ := bindTestStartHelper(t, "sleep", fix.workDir, liveArgs...)
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	outDir := filepath.Join(resTmp, "bound-comm")

	goRes, err := BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: cmd.Process.Pid, Endpoint: endpoint, OutDir: outDir,
	})
	if err != nil {
		t.Fatalf("Go BindService(community): %v", err)
	}
	goCfg, err := config.LoadConfig(filepath.Join(outDir, "config.toml"))
	if err != nil {
		t.Fatalf("load go community config.toml: %v", err)
	}
	goPrep := bindReadJSONStrict(t, filepath.Join(outDir, "preparation.json"))

	if err := os.RemoveAll(outDir); err != nil {
		t.Fatalf("cleanup outDir: %v", err)
	}
	pyOut := bindRunPython(t, map[string]any{
		"candidate": fix.candidatePath, "pid": cmd.Process.Pid, "endpoint": endpoint, "out": outDir,
	})
	if pyOut["ok"] != true {
		t.Fatalf("Python community bind failed: %#v", pyOut)
	}
	pyCfg, err := config.LoadConfig(filepath.Join(outDir, "config.toml"))
	if err != nil {
		t.Fatalf("load py community config.toml: %v", err)
	}
	pyPrep := bindReadJSONStrict(t, filepath.Join(outDir, "preparation.json"))

	bindAssertCanonEqual(t, "community return payload", goRes, pyOut["result"])
	bindAssertCanonEqual(t, "community config.toml semantic", goCfg, pyCfg)
	bindAssertCanonEqual(t, "community preparation.json", goPrep, pyPrep)
}

func bindExtractErrKindCode(err error) (string, string) {
	var pe *provisioning.PreparationError
	if errors.As(err, &pe) {
		return "preparation", pe.Reason
	}
	var pf *evidence.PreflightError
	if errors.As(err, &pf) {
		return "preflight", pf.Code
	}
	var ce *evidence.ContractError
	if errors.As(err, &ce) {
		return "contract", ce.Reason
	}
	return "other", fmt.Sprint(err)
}

func TestBindServiceParityErrorCodes(t *testing.T) {
	tmp := t.TempDir()
	resTmp, _ := evidence.ResolvePathStrict(tmp)
	exeResolved, _ := evidence.ResolvePathStrict(os.Args[0])
	port := bindTestFreePort(t)
	localFix := bindTestBuildLlamaLocalFixture(t, filepath.Join(resTmp, "loc"), exeResolved, port, []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", "$MODEL", "-c", "4096", "-ngl", "99", "--host", "127.0.0.1", "--port", "$PORT",
	})
	commFix := bindTestBuildCommunityFixture(t, filepath.Join(resTmp, "comm"), []string{
		"-test.run=^TestBindServiceHelperProcess$", "--", "--host", "127.0.0.1", "--port", "8080",
	}, 8080)
	existingOut := filepath.Join(resTmp, "exists")
	_ = os.MkdirAll(existingOut, 0o755)
	cmd, _, _ := bindTestStartHelper(t, "sleep", localFix.workDir,
		"-test.run=^TestBindServiceHelperProcess$", "--", "--wrong-flag", "1",
	)

	cases := []struct {
		name      string
		candidate string
		pid       int
		endpoint  string
		outDir    string
	}{
		{"local_non_loopback", localFix.candidatePath, os.Getpid(), "http://example.com:8080", filepath.Join(resTmp, "e1")},
		{"local_bad_pid", localFix.candidatePath, 0, fmt.Sprintf("http://127.0.0.1:%d", port), filepath.Join(resTmp, "e2")},
		{"local_out_exists", localFix.candidatePath, os.Getpid(), fmt.Sprintf("http://127.0.0.1:%d", port), existingOut},
		{"local_startup_mismatch", localFix.candidatePath, cmd.Process.Pid, fmt.Sprintf("http://127.0.0.1:%d", port), filepath.Join(resTmp, "e3")},
		{"local_missing_pid", localFix.candidatePath, 99999999, fmt.Sprintf("http://127.0.0.1:%d", port), filepath.Join(resTmp, "e4")},
		{"comm_non_loopback", commFix.candidatePath, os.Getpid(), "http://192.168.0.2:8080", filepath.Join(resTmp, "e5")},
		{"comm_bad_pid", commFix.candidatePath, -5, "http://127.0.0.1:8080", filepath.Join(resTmp, "e6")},
		{"comm_out_exists", commFix.candidatePath, os.Getpid(), "http://127.0.0.1:8080", existingOut},
		{"comm_args_mismatch", commFix.candidatePath, cmd.Process.Pid, "http://127.0.0.1:8080", filepath.Join(resTmp, "e7")},
		{"comm_missing_pid", commFix.candidatePath, 99999999, "http://127.0.0.1:8080", filepath.Join(resTmp, "e8")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, goErr := BindService(context.Background(), BindServiceOptions{
				CandidatePath: tc.candidate, PID: tc.pid, Endpoint: tc.endpoint, OutDir: tc.outDir,
			})
			if goErr == nil {
				t.Fatalf("expected Go error for %s", tc.name)
			}
			goKind, goCode := bindExtractErrKindCode(goErr)
			pyOut := bindRunPython(t, map[string]any{
				"candidate": tc.candidate, "pid": tc.pid, "endpoint": tc.endpoint, "out": tc.outDir,
			})
			if pyOut["ok"] != false {
				t.Fatalf("expected Python error for %s, got %#v", tc.name, pyOut)
			}
			pyKind := bindStrVal(pyOut["kind"])
			pyCode := bindStrVal(pyOut["code"])
			if goKind != pyKind || !strings.EqualFold(goCode, pyCode) {
				t.Fatalf("%s error mismatch: go=(%s, %q) py=(%s, %q)", tc.name, goKind, goCode, pyKind, pyCode)
			}
		})
	}
}
