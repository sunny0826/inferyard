package preparation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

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

func TestBindServiceLocalLlamaCpp(t *testing.T) {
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
	wantCfgPath := filepath.Join(outDir, "config.toml")
	wantBindPath := filepath.Join(outDir, "binding.json")
	if goRes["config"] != wantCfgPath {
		t.Fatalf("config path = %v, want %q", goRes["config"], wantCfgPath)
	}
	if goRes["binding"] != wantBindPath {
		t.Fatalf("binding path = %v, want %q", goRes["binding"], wantBindPath)
	}

	bindingDoc := bindReadJSONStrict(t, wantBindPath)
	if bindingDoc["definition"] != bindLocalBindingDef {
		t.Fatalf("binding definition = %v, want %q", bindingDoc["definition"], bindLocalBindingDef)
	}
	svcDoc, _ := bindingDoc["service"].(map[string]any)
	if fmt.Sprint(svcDoc["pid"]) != strconv.Itoa(cmd.Process.Pid) {
		t.Fatalf("binding service.pid = %#v, want %d", svcDoc["pid"], cmd.Process.Pid)
	}
	goCfg, err := config.LoadConfig(wantCfgPath)
	if err != nil {
		t.Fatalf("load go config.toml: %v", err)
	}
	if _, err := evidence.ValidateLocalBinding(bindingDoc, goCfg); err != nil {
		t.Fatalf("ValidateLocalBinding failed: %v", err)
	}
	goPrep := bindReadJSONStrict(t, filepath.Join(outDir, "preparation.json"))
	if goPrep["kind"] != bindLocalOutputKind {
		t.Fatalf("preparation kind = %v, want %q", goPrep["kind"], bindLocalOutputKind)
	}

	// Verify Go's live VerifyBoundLocalService accepts the bound config + binding.json.
	svc, err := adapters.VerifyBoundLocalService(context.Background(), goCfg, nil)
	if err != nil {
		t.Fatalf("VerifyBoundLocalService rejected Go binding: %v", err)
	}
	if pid, _ := svc["pid"].(int64); int(pid) != cmd.Process.Pid {
		t.Fatalf("VerifyBoundLocalService pid = %#v, want %d", svc["pid"], cmd.Process.Pid)
	}
}

func TestBindServiceCommunity(t *testing.T) {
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
	wantCfgPath := filepath.Join(outDir, "config.toml")
	wantPrepPath := filepath.Join(outDir, "preparation.json")
	if goRes["config"] != wantCfgPath {
		t.Fatalf("config = %v, want %q", goRes["config"], wantCfgPath)
	}
	if goRes["preparation"] != wantPrepPath {
		t.Fatalf("preparation = %v, want %q", goRes["preparation"], wantPrepPath)
	}
	goCfg, err := config.LoadConfig(wantCfgPath)
	if err != nil {
		t.Fatalf("load go community config.toml: %v", err)
	}
	epMap, _ := goCfg["endpoint"].(map[string]any)
	if epMap["url"] != endpoint {
		t.Fatalf("bound endpoint.url = %v, want %q", epMap["url"], endpoint)
	}
	goPrep := bindReadJSONStrict(t, wantPrepPath)
	if goPrep["kind"] != bindCommunityOutputKind {
		t.Fatalf("preparation kind = %v, want %q", goPrep["kind"], bindCommunityOutputKind)
	}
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
		return "contract", ce.Field
	}
	return "other", fmt.Sprint(err)
}

func TestBindServiceErrorCodes(t *testing.T) {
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
		wantKind  string
		wantCode  string
	}{
		{"local_non_loopback", localFix.candidatePath, os.Getpid(), "http://example.com:8080", filepath.Join(resTmp, "e1"), "contract", "config.endpoint.url"},
		{"local_bad_pid", localFix.candidatePath, 0, fmt.Sprintf("http://127.0.0.1:%d", port), filepath.Join(resTmp, "e2"), "preparation", "invalid_input"},
		{"local_out_exists", localFix.candidatePath, os.Getpid(), fmt.Sprintf("http://127.0.0.1:%d", port), existingOut, "preparation", "output_exists"},
		{"local_startup_mismatch", localFix.candidatePath, cmd.Process.Pid, fmt.Sprintf("http://127.0.0.1:%d", port), filepath.Join(resTmp, "e3"), "preflight", "local_engine_startup_mismatch"},
		{"local_missing_pid", localFix.candidatePath, 99999999, fmt.Sprintf("http://127.0.0.1:%d", port), filepath.Join(resTmp, "e4"), "preflight", "service_process_unavailable"},
		{"comm_non_loopback", commFix.candidatePath, os.Getpid(), "http://192.168.0.2:8080", filepath.Join(resTmp, "e5"), "contract", "config.endpoint.url"},
		{"comm_bad_pid", commFix.candidatePath, -5, "http://127.0.0.1:8080", filepath.Join(resTmp, "e6"), "preparation", "invalid_input"},
		{"comm_out_exists", commFix.candidatePath, os.Getpid(), "http://127.0.0.1:8080", existingOut, "preparation", "output_exists"},
		{"comm_args_mismatch", commFix.candidatePath, cmd.Process.Pid, "http://127.0.0.1:8080", filepath.Join(resTmp, "e7"), "preparation", "startup_arguments_mismatch"},
		{"comm_missing_pid", commFix.candidatePath, 99999999, "http://127.0.0.1:8080", filepath.Join(resTmp, "e8"), "preparation", "service_process_unavailable"},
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
			if goKind != tc.wantKind || goCode != tc.wantCode {
				t.Fatalf("%s error = (%s, %q), want (%s, %q); raw=%v", tc.name, goKind, goCode, tc.wantKind, tc.wantCode, goErr)
			}
		})
	}
}
