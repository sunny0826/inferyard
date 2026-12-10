package preparation

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

func TestBindServiceHelperProcess(t *testing.T) {
	mode := os.Getenv("GO_BIND_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "sleep":
		fmt.Printf("READY %d\n", os.Getpid())
		_, _ = io.ReadAll(os.Stdin)
	case "listen", "listen-worker":
		portStr := bindTestFindArgValue(os.Args[1:], "--port")
		if portStr == "" {
			portStr = "0"
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:"+portStr)
		if err != nil {
			os.Exit(2)
		}
		defer ln.Close()
		var childCmd *exec.Cmd
		var childIn io.WriteCloser
		childPID := 0
		if mode == "listen-worker" {
			childCmd = exec.Command(os.Args[0], "-test.run=^TestBindServiceHelperProcess$")
			childCmd.Env = append(os.Environ(), "GO_BIND_HELPER_MODE=sleep")
			childIn, _ = childCmd.StdinPipe()
			childOut, _ := childCmd.StdoutPipe()
			if err := childCmd.Start(); err != nil {
				os.Exit(3)
			}
			if _, err := bufio.NewReader(childOut).ReadString('\n'); err != nil {
				_ = childCmd.Process.Kill()
				os.Exit(4)
			}
			childPID = childCmd.Process.Pid
		}
		fmt.Printf("READY %d %d %d\n", os.Getpid(), ln.Addr().(*net.TCPAddr).Port, childPID)
		_, _ = io.ReadAll(os.Stdin)
		if childIn != nil {
			_ = childIn.Close()
		}
		if childCmd != nil {
			_ = childCmd.Wait()
		}
	}
	os.Exit(0)
}

func bindTestAssertPrepErr(t *testing.T, err error, wantReason string) {
	t.Helper()
	var pe *provisioning.PreparationError
	if !errors.As(err, &pe) || pe.Reason != wantReason {
		t.Fatalf("got err %T (%v), want PreparationError(%q)", err, err, wantReason)
	}
}

func bindTestAssertPreflightErr(t *testing.T, err error, wantCode string) {
	t.Helper()
	var pf *evidence.PreflightError
	if !errors.As(err, &pf) || pf.Code != wantCode {
		t.Fatalf("got err %T (%v), want PreflightError(%q)", err, err, wantCode)
	}
}

func TestBindServiceLocalLlamaCppRealListenerAndWorkers(t *testing.T) {
	tmp := t.TempDir()
	exeResolved, err := evidence.ResolvePathStrict(os.Args[0])
	if err != nil {
		t.Fatalf("resolve test binary: %v", err)
	}
	port := bindTestFreePort(t)
	startupTemplate := []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", "$MODEL", "-c", "4096", "-ngl", "99",
		"--host", "127.0.0.1", "--port", "$PORT",
	}
	fix := bindTestBuildLlamaLocalFixture(t, tmp, exeResolved, port, startupTemplate)
	liveArgs := []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", fix.modelPath, "-c", "4096", "-ngl", "99",
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
	}
	cmd, _, ready := bindTestStartHelper(t, "listen-worker", fix.workDir, liveArgs...)
	parts := strings.Fields(ready)
	if len(parts) != 4 {
		t.Fatalf("unexpected ready line: %q", ready)
	}
	childPID, _ := strconv.Atoi(parts[3])
	if childPID <= 0 {
		t.Fatalf("expected spawned worker child PID, got %q", ready)
	}

	outDir := filepath.Join(tmp, "bound-local")
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	res, err := BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath,
		PID:           cmd.Process.Pid,
		Endpoint:      endpoint,
		OutDir:        outDir,
	})
	if err != nil {
		t.Fatalf("BindService(local): %v", err)
	}
	wantOut, _ := evidence.ResolvePathStrict(outDir)
	if res["out"] != wantOut || res["pid"] != int64(cmd.Process.Pid) || res["endpoint"] != endpoint {
		t.Fatalf("unexpected result details: %#v", res)
	}

	bindingBytes, err := os.ReadFile(filepath.Join(wantOut, "binding.json"))
	if err != nil {
		t.Fatalf("read binding.json: %v", err)
	}
	parsed, pErr := canonicaljson.ParseStrict(bindingBytes)
	if pErr != nil {
		t.Fatalf("parse binding.json: %v", pErr)
	}
	bindingDoc := parsed.(map[string]any)
	canonBinding, _ := canonicaljson.MarshalCompact(bindingDoc)
	if string(canonBinding) != string(bindingBytes) {
		t.Fatalf("binding.json is not canonical compact JSON")
	}

	cfgPath := filepath.Join(wantOut, "config.toml")
	cfgRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	if !strings.HasPrefix(string(cfgRaw), "# "+config.BoundTOMLComment+"\n") {
		t.Fatalf("config.toml missing BoundTOMLComment header: %q", strings.SplitN(string(cfgRaw), "\n", 2)[0])
	}
	reloaded, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("reload config.toml: %v", err)
	}
	ep := reloaded["endpoint"].(map[string]any)
	if ep["binding_sha256"] != evidence.SHA256Bytes(bindingBytes) || ep["binding_path"] != filepath.Join(wantOut, "binding.json") {
		t.Fatalf("endpoint binding metadata mismatch: %#v", ep)
	}
	svc, err := evidence.ValidateLocalBinding(bindingDoc, reloaded)
	if err != nil {
		t.Fatalf("ValidateLocalBinding: %v", err)
	}
	workers := svc["workers"].([]any)
	if len(workers) != 1 || fmt.Sprint(workers[0].(map[string]any)["pid"]) != strconv.Itoa(childPID) {
		t.Fatalf("expected worker child %d, got %#v", childPID, workers)
	}
	mb := svc["model_binding"].(map[string]any)
	if mb["source"] != "verified_startup_file_identity" || mb["path"] != fix.modelPath {
		t.Fatalf("unexpected model_binding: %#v", mb)
	}

	var prepDoc map[string]any
	prepBytes, err := os.ReadFile(filepath.Join(wantOut, "preparation.json"))
	if err != nil {
		t.Fatalf("read preparation.json: %v", err)
	}
	if err := json.Unmarshal(prepBytes, &prepDoc); err != nil {
		t.Fatalf("parse preparation.json: %v", err)
	}
	if prepDoc["kind"] != bindLocalOutputKind || prepDoc["schema_version"] != float64(3) {
		t.Fatalf("unexpected preparation.json header: %#v", prepDoc)
	}

	outLocalhost := filepath.Join(tmp, "bound-localhost")
	resLH, err := BindLocalService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath,
		PID:           cmd.Process.Pid,
		Endpoint:      fmt.Sprintf("http://localhost:%d", port),
		OutDir:        outLocalhost,
	})
	if err != nil {
		t.Fatalf("BindLocalService(localhost): %v", err)
	}
	if resLH["endpoint"] != fmt.Sprintf("http://localhost:%d", port) {
		t.Fatalf("unexpected localhost endpoint: %#v", resLH)
	}
}

func TestBindServiceCommunityRealProcessAndRouter(t *testing.T) {
	tmp := t.TempDir()
	port := bindTestFreePort(t)
	candArgs := []string{"-test.run=^TestBindServiceHelperProcess$", "--", "--host", "127.0.0.1", "--port", "8080"}
	fix := bindTestBuildCommunityFixture(t, tmp, candArgs, 8080)

	liveArgs := []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"--api-key", "super-secret-value",
	}
	cmd, _, _ := bindTestStartHelper(t, "sleep", fix.workDir, liveArgs...)

	outDir := filepath.Join(tmp, "bound-comm")
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	res, err := BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath,
		PID:           cmd.Process.Pid,
		Endpoint:      endpoint,
		OutDir:        outDir,
	})
	if err != nil {
		t.Fatalf("BindService(community): %v", err)
	}
	wantOut, _ := evidence.ResolvePathStrict(outDir)
	if _, statErr := os.Stat(filepath.Join(wantOut, "binding.json")); !os.IsNotExist(statErr) {
		t.Fatalf("community binding must not create binding.json")
	}
	if res["preparation"] != filepath.Join(wantOut, "preparation.json") {
		t.Fatalf("missing preparation path in community result: %#v", res)
	}
	cfgRaw, err := os.ReadFile(filepath.Join(wantOut, "config.toml"))
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	if !strings.HasPrefix(string(cfgRaw), "# "+config.BoundTOMLComment+"\n") {
		t.Fatalf("community config.toml missing BoundTOMLComment")
	}
	if strings.Contains(string(cfgRaw), "super-secret-value") {
		t.Fatalf("secret leaked into bound config.toml")
	}
	reloaded, err := config.LoadConfig(filepath.Join(wantOut, "config.toml"))
	if err != nil {
		t.Fatalf("reload community config.toml: %v", err)
	}
	ep := reloaded["endpoint"].(map[string]any)
	if ep["url"] != endpoint || ep["server_pid"] != int64(cmd.Process.Pid) {
		t.Fatalf("unexpected bound community endpoint: %#v", ep)
	}
	args, _ := bindMapToStrings(reloaded["engine"].(map[string]any)["startup_args"])
	if bindTestFindArgValue(args, "--port") != strconv.Itoa(port) {
		t.Fatalf("startup_args --port not updated: %#v", args)
	}
	prepRaw, _ := os.ReadFile(filepath.Join(wantOut, "preparation.json"))
	var prepDoc map[string]any
	_ = json.Unmarshal(prepRaw, &prepDoc)
	if prepDoc["kind"] != bindCommunityOutputKind || prepDoc["schema_version"] != float64(3) {
		t.Fatalf("unexpected community preparation.json: %#v", prepDoc)
	}
}
