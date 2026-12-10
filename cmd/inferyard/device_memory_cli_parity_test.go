package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/platforms"
)

func decodeJSONMap(t *testing.T, label string, raw []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("%s invalid JSON: %v\nraw=%s", label, err, string(raw))
	}
	return doc
}

func buildBinary(t *testing.T, root, name, pkg string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), name)
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, pkg)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s (%s) failed: %v\n%s", name, pkg, err, out)
	}
	return bin
}

func TestDeviceCheckCLIParityAndBehavior(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")

	// 1. --help (including trailing --help before --) exits 0.
	for _, args := range [][]string{{"device-check", "--help"}, {"device-check", "--json", "--help"}} {
		code, out, _ := runCLI(t, root, env, goBin, args...)
		if code != 0 || !strings.Contains(string(out), "usage: inferyard device-check") {
			t.Fatalf("%v: exit=%d out=%s", args, code, out)
		}
	}

	// 2. Mutually exclusive --json and --format human -> exit 2; pre-scan keeps JSON on error.
	if code, out, _ := runCLI(t, root, env, goBin, "device-check", "--json", "--format", "human"); code != 2 {
		t.Fatalf("--json --format human: exit=%d want 2 (out=%s)", code, out)
	}
	code, out, _ := runCLI(t, root, env, goBin, "device-check", "--json", "--unknown-flag")
	if code != 2 {
		t.Fatalf("--json --unknown-flag exit=%d want 2", code)
	}
	errDoc := decodeJSONMap(t, "json arg error", out)
	if errDoc["command"] != "device-check" || errDoc["status"] != "blocked" {
		t.Fatalf("unexpected json arg error envelope: %+v", errDoc)
	}

	// 3. Human output smoke test (default format).
	hCode, hOut, hErr := runCLI(t, root, env, goBin, "device-check", "--no-models-roots")
	if hCode != 0 {
		t.Fatalf("human device-check exit=%d stderr=%s", hCode, hErr)
	}
	hText := string(hOut)
	for _, want := range []string{"设备检测：完成", "系统：", "CPU：", "内存：", "磁盘：", "GPU：", "本地模型：发现 0 个", "本次未发送模型请求"} {
		if !strings.Contains(hText, want) {
			t.Errorf("human output missing %q:\n%s", want, hText)
		}
	}

	// 4. --models-root <empty> --out <newdir> --json -> exit 2 blocked + device-preflight.json written;
	//    re-running with existing --out -> exit 4 io_error.
	tmp := t.TempDir()
	emptyRoot := filepath.Join(tmp, "empty-models")
	if err := os.MkdirAll(emptyRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "preflight-out ")
	if runtime.GOOS == "windows" {
		outDir = filepath.Join(tmp, "preflight-out")
	}
	bCode, bOut, _ := runCLI(t, root, env, goBin, "device-check", "--models-root", emptyRoot, "--out", outDir, "--json")
	if bCode != 2 {
		t.Fatalf("empty models-root exit=%d want 2 (out=%s)", bCode, bOut)
	}
	bDoc := decodeJSONMap(t, "blocked device-check", bOut)
	if bDoc["status"] != "blocked" || bDoc["completeness"] != "complete" {
		t.Fatalf("unexpected blocked envelope: %+v", bDoc)
	}
	if _, err := os.Stat(filepath.Join(outDir, "device-preflight.json")); err != nil {
		t.Fatalf("expected device-preflight.json in %q: %v", outDir, err)
	}

	dupCode, dupOut, _ := runCLI(t, root, env, goBin, "device-check", "--models-root", emptyRoot, "--out", outDir, "--json")
	if dupCode != 4 {
		t.Fatalf("existing --out exit=%d want 4 (out=%s)", dupCode, dupOut)
	}
	dupDoc := decodeJSONMap(t, "existing out error", dupOut)
	if dupDoc["status"] != "error" {
		t.Fatalf("existing --out status=%v want error", dupDoc["status"])
	}

	// 5. Real macOS host Go vs Python CLI parity on --json --no-models-roots.
	if runtime.GOOS != "darwin" {
		return
	}
	diskDir := t.TempDir()
	parityArgs := []string{"device-check", "--json", "--no-models-roots", "--disk-path", diskDir}
	goCode, goOut, goErr := runCLI(t, root, env, goBin, parityArgs...)
	pyCode, pyOut, pyErr := runPyInferyard(t, root, env, parityArgs...)
	if goCode != 0 || pyCode != 0 {
		t.Fatalf("parity exit codes: go=%d (%s) py=%d (%s)", goCode, goErr, pyCode, pyErr)
	}
	goDoc := decodeJSONMap(t, "go device-check", goOut)
	pyDoc := decodeJSONMap(t, "py device-check", pyOut)
	for _, k := range []string{"command", "status", "completeness", "limitations"} {
		if !reflect.DeepEqual(goDoc[k], pyDoc[k]) {
			t.Errorf("envelope.%s mismatch: go=%#v py=%#v", k, goDoc[k], pyDoc[k])
		}
	}
	goDet := goDoc["details"].(map[string]any)
	pyDet := pyDoc["details"].(map[string]any)
	for _, k := range []string{"kind", "platform_capabilities", "recommendation"} {
		if !reflect.DeepEqual(goDet[k], pyDet[k]) {
			t.Errorf("details.%s mismatch:\n  go=%#v\n  py=%#v", k, goDet[k], pyDet[k])
		}
	}
	goStarter := cloneTopMap(goDet["starter_recommendation"].(map[string]any))
	pyStarter := cloneTopMap(pyDet["starter_recommendation"].(map[string]any))
	delete(goStarter, "disk_free_bytes")
	delete(pyStarter, "disk_free_bytes")
	if !reflect.DeepEqual(goStarter, pyStarter) {
		t.Errorf("details.starter_recommendation mismatch:\n  go=%#v\n  py=%#v", goStarter, pyStarter)
	}
	goHW := goDet["hardware"].(map[string]any)
	pyHW := pyDet["hardware"].(map[string]any)
	for _, k := range []string{"platform", "architecture", "cpu_model", "logical_cpus", "physical_cpus", "memory_total_bytes", "apple_silicon"} {
		if !reflect.DeepEqual(goHW[k], pyHW[k]) {
			t.Errorf("hardware.%s mismatch: go=%#v py=%#v", k, goHW[k], pyHW[k])
		}
	}
	goGPU := goHW["gpu"].(map[string]any)
	pyGPU := pyHW["gpu"].(map[string]any)
	if goGPU["status"] != pyGPU["status"] {
		t.Errorf("gpu.status mismatch: go=%v py=%v", goGPU["status"], pyGPU["status"])
	}
}

func TestMemoryCheckCLIAndSelfReExec(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := os.Environ()

	// 1. --help exits 0.
	for _, args := range [][]string{{"memory-check", "--help"}, {"memory-check", "--protect-pid", "1", "--help"}} {
		code, out, _ := runCLI(t, root, env, goBin, args...)
		if code != 0 || !strings.Contains(string(out), "usage: inferyard memory-check") {
			t.Fatalf("%v: exit=%d out=%s", args, code, out)
		}
	}

	// 2. Invalid --protect-pid (0, -1, non-int) exits 2 with invalid_input.
	for _, bad := range []string{"0", "-1", "abc"} {
		code, out, _ := runCLI(t, root, env, goBin, "memory-check", "--protect-pid", bad)
		if code != 2 {
			t.Fatalf("--protect-pid %s exit=%d want 2 (out=%s)", bad, code, out)
		}
		doc := decodeJSONMap(t, "bad pid "+bad, out)
		if doc["command"] != "memory-check" || doc["status"] != "blocked" {
			t.Fatalf("--protect-pid %s unexpected envelope: %+v", bad, doc)
		}
	}

	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return
	}

	// 3. Real compiled binary running memory-check --protect-pid <self> --out <newdir>,
	//    exercising self-re-exec `_internal sample-memory` end-to-end.
	selfPID := strconv.Itoa(os.Getpid())
	outDir := filepath.Join(t.TempDir(), "mem-check-out")
	code, out, stderr := runCLI(t, root, env, goBin, "memory-check", "--protect-pid", selfPID, "--out", outDir)
	if code != 0 && code != 3 {
		t.Fatalf("memory-check exit=%d stderr=%s out=%s", code, stderr, out)
	}
	parsed, err := canonicaljson.ParseStrict(out)
	if err != nil {
		t.Fatalf("memory-check stdout invalid JSON: %v\nraw=%s", err, out)
	}
	doc := parsed.(map[string]any)
	if doc["command"] != "memory-check" {
		t.Fatalf("command=%v want memory-check", doc["command"])
	}
	details, ok := doc["details"].(map[string]any)
	if !ok {
		t.Fatalf("missing details object: %+v", doc)
	}
	if err := platforms.ValidateMemoryCheckResult(details); err != nil {
		t.Fatalf("ValidateMemoryCheckResult failed: %v", err)
	}
	reqs, _ := details["protected_requests"].([]any)
	if len(reqs) != 1 || reqs[0].(map[string]any)["status"] != "verified" {
		t.Fatalf("expected self PID verified in protected_requests, got %+v", reqs)
	}

	diskRaw, err := os.ReadFile(filepath.Join(outDir, "memory-check.json"))
	if err != nil {
		t.Fatalf("read memory-check.json: %v", err)
	}
	diskVal, err := canonicaljson.ParseStrict(diskRaw)
	if err != nil {
		t.Fatalf("parse memory-check.json: %v", err)
	}
	if err := platforms.ValidateMemoryCheckResult(diskVal.(map[string]any)); err != nil {
		t.Fatalf("on-disk memory-check.json failed validation: %v", err)
	}

	// 4. Existing --out rejected with exit 4 io_error.
	dupCode, dupOut, _ := runCLI(t, root, env, goBin, "memory-check", "--out", outDir)
	if dupCode != 4 {
		t.Fatalf("existing --out exit=%d want 4 (out=%s)", dupCode, dupOut)
	}
	dupDoc := decodeJSONMap(t, "existing mem out", dupOut)
	if dupDoc["status"] != "error" {
		t.Fatalf("existing --out status=%v want error", dupDoc["status"])
	}
}

func TestInternalSampleMemoryAllShippedBinaries(t *testing.T) {
	root := repoRoot(t)
	env := os.Environ()
	binaries := []struct {
		name string
		pkg  string
	}{
		{"inferyard", "./cmd/inferyard"},
		{"inferyard-studio", "./studio"},
		{"inferyardd", "./studio/cmd/inferyardd"},
	}
	for _, target := range binaries {
		t.Run(target.name, func(t *testing.T) {
			bin := buildBinary(t, root, target.name, target.pkg)

			// Public --help must not expose _internal.
			hCode, hOut, hErr := runCLI(t, root, env, bin, "--help")
			if hCode != 0 {
				t.Fatalf("%s --help exit=%d stderr=%s", target.name, hCode, hErr)
			}
			if strings.Contains(string(hOut)+string(hErr), "_internal") {
				t.Fatalf("%s --help must hide _internal:\nstdout=%s\nstderr=%s", target.name, hOut, hErr)
			}

			// Invalid --max-processes exits 2 without starting GUI/daemon.
			if badCode, _, badErr := runCLI(t, root, env, bin, "_internal", "sample-memory", "--max-processes", "0"); badCode != 2 || strings.TrimSpace(string(badErr)) == "" {
				t.Fatalf("%s bad max-processes: exit=%d stderr=%q", target.name, badCode, badErr)
			}

			if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
				return
			}
			// Real `_internal sample-memory` runs cleanly without GUI/daemon startup.
			code, out, errOut := runCLI(t, root, env, bin, "_internal", "sample-memory", "--max-processes", "4")
			if code != 0 {
				t.Fatalf("%s _internal sample-memory exit=%d stderr=%s", target.name, code, errOut)
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) < 2 {
				t.Fatalf("%s expected host + done JSONL lines, got %q", target.name, out)
			}
			var first, last []any
			if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || len(first) != 2 || first[0] != "host" {
				t.Fatalf("%s first line must be host record, got %q (err=%v)", target.name, lines[0], err)
			}
			if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || len(last) != 2 || last[0] != "done" {
				t.Fatalf("%s last line must be done record, got %q (err=%v)", target.name, lines[len(lines)-1], err)
			}
		})
	}
}
