package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
)

func w3bWriteBindCommunityCandidate(t *testing.T, root, dir string, port int) (candPath, workDir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundlePath := writeConfigParityBundle(t, root, dir)
	modelPath := filepath.Join(dir, "model.gguf")
	_ = os.WriteFile(modelPath, []byte("GGUF-fake"), 0o600)
	tplBytes := []byte("{{ messages[0].content }}")
	tplPath := filepath.Join(dir, "chat.jinja")
	_ = os.WriteFile(tplPath, tplBytes, 0o600)
	exeBytes := []byte("#!/bin/sh\n")
	exePath := filepath.Join(dir, "llama-server")
	_ = os.WriteFile(exePath, exeBytes, 0o755)
	libPath := filepath.Join(dir, "libs.json")
	_ = os.WriteFile(libPath, []byte("{}\n"), 0o600)
	startupArgs := []string{"-test.run=^TestW3bBindHelperProcess$", "--", "--host", "127.0.0.1", "--port", "8080"}
	quoted := make([]string, len(startupArgs))
	for i, a := range startupArgs {
		quoted[i] = quoteConfigTOML(a)
	}
	tomlText := fmt.Sprintf(`schema_version = 3
[device]
id = "LAB-W3B-COMM"
client_position = "same_host_native"
[model]
display_name = "W3b Comm Bind"
repo = "fixture/comm"
revision = "v1"
local_path = %s
packing = "Q4_K_M"
template_path = %s
template_sha256 = %s
[engine]
adapter = "prism_llama_server_v1"
release = "fixture"
binary_path = %s
binary_sha256 = %s
runtime_library_manifest = %s
startup_args = [%s]
backend = "cpu"
[endpoint]
url = "http://127.0.0.1:%d"
server_pid = 1
process_start_ticks = 1
api_key_env = "W3B_BIND_TOKEN"
[bundle]
path = %s
version = "fixture-v1"
[generation]
temperature = 0.7
top_p = 0.8
top_k = 20
min_p = 0.0
presence_penalty = 1.5
repeat_penalty = 1.0
seed = 42
seed_support = "unknown"
max_tokens = 256
reasoning_mode = "off"
stop = []
[conditions]
context_size = 4096
threads = 4
threads_batch = 4
slots = 1
cache_policy = "unknown"
ac_online = true
profile = "balanced"
governor = "unknown"
epp = "unknown"
model_loaded = false
background_load = "idle"
[output]
root = "results"
`,
		quoteConfigTOML(modelPath), quoteConfigTOML(tplPath), quoteConfigTOML(evidence.SHA256Bytes(tplBytes)),
		quoteConfigTOML(exePath), quoteConfigTOML(evidence.SHA256Bytes(exeBytes)), quoteConfigTOML(libPath),
		strings.Join(quoted, ", "), port, quoteConfigTOML(bundlePath),
	)
	candPath = filepath.Join(dir, "candidate.toml")
	if err := os.WriteFile(candPath, []byte(tomlText), 0o600); err != nil {
		t.Fatal(err)
	}
	return candPath, dir
}

func TestW3bConfigBindCLI(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	tmp := canonicalTempDir(t)
	env := w2bEnvWithOverrides(map[string]string{"INFERYARD_NO_DAEMON": "1"})

	exeResolved, err := evidence.ResolvePathStrict(os.Args[0])
	if err != nil {
		t.Fatalf("resolve test exe: %v", err)
	}

	// 1. Local candidate bound to live loopback TCP listener subprocess.
	localPort := w3bFreePort(t)
	localCand, localWorkDir, localModel := w3bWriteBindLocalCandidate(t, root, filepath.Join(tmp, "loc"), exeResolved, localPort)
	localCmd := w3bStartBindHelper(t, "listen", localWorkDir,
		"-test.run=^TestW3bBindHelperProcess$", "--",
		"-m", localModel, "-c", "4096", "-ngl", "99",
		"--host", "127.0.0.1", "--port", strconv.Itoa(localPort),
	)
	localEndpoint := fmt.Sprintf("http://127.0.0.1:%d", localPort)
	outLocal := filepath.Join(tmp, "bound-local")
	doc, gFiles := w3bRunAndSnapshot(t, "bind-local", root, goBin, env, []string{
		"config", "bind", "--candidate", localCand,
		"--pid", strconv.Itoa(localCmd.Process.Pid),
		"--endpoint", localEndpoint, "--out", outLocal,
	}, outLocal)
	if doc["command"] != "config bind" || doc["status"] != "prepared" {
		t.Fatalf("unexpected bind-local envelope: %+v", doc)
	}
	bindDoc := decodeJSONMap(t, "binding.json", gFiles[outLocal+"/binding.json"])
	if bindDoc["definition"] != "local-engine-binding.v1" {
		t.Errorf("binding.json definition=%v want local-engine-binding.v1", bindDoc["definition"])
	}
	prepDoc := decodeJSONMap(t, "preparation.json", gFiles[outLocal+"/preparation.json"])
	if prepDoc["kind"] != "local-engine-binding-output.v1" || prepDoc["endpoint"] != localEndpoint {
		t.Errorf("preparation.json kind=%v endpoint=%v want local-engine-binding-output.v1/%q", prepDoc["kind"], prepDoc["endpoint"], localEndpoint)
	}
	if dCode, dOut, dErr := runCLI(t, root, env, goBin, "config", "describe", "--candidate", filepath.Join(outLocal, "config.toml")); dCode != 0 {
		t.Fatalf("describe bound local config failed (%d): %s\n%s", dCode, dErr, dOut)
	}

	// 2. Community candidate bound to live subprocess.
	commPort := w3bFreePort(t)
	commCand, commWorkDir := w3bWriteBindCommunityCandidate(t, root, filepath.Join(tmp, "comm"), 8080)
	commCmd := w3bStartBindHelper(t, "sleep", commWorkDir,
		"-test.run=^TestW3bBindHelperProcess$", "--",
		"--host", "127.0.0.1", "--port", strconv.Itoa(commPort),
	)
	commEndpoint := fmt.Sprintf("http://127.0.0.1:%d", commPort)
	outComm := filepath.Join(tmp, "bound-comm")
	_, gFiles = w3bRunAndSnapshot(t, "bind-comm", root, goBin, env, []string{
		"config", "bind", "--candidate", commCand,
		"--pid", strconv.Itoa(commCmd.Process.Pid),
		"--endpoint", commEndpoint, "--out", outComm,
	}, outComm)
	commPrep := decodeJSONMap(t, "comm preparation.json", gFiles[outComm+"/preparation.json"])
	if commPrep["kind"] != "config_binding.v1" {
		t.Errorf("comm preparation.json kind=%v want config_binding.v1", commPrep["kind"])
	}

	// 3. Error cases: non-loopback endpoint, existing out, startup mismatch, missing PID.
	badCmd := w3bStartBindHelper(t, "sleep", localWorkDir,
		"-test.run=^TestW3bBindHelperProcess$", "--", "--wrong-flag", "1",
	)
	existingOut := filepath.Join(tmp, "existing-out")
	_ = os.MkdirAll(existingOut, 0o755)
	errCases := [][]string{
		{"config", "bind", "--candidate", localCand, "--pid", strconv.Itoa(localCmd.Process.Pid), "--endpoint", "http://example.com:8080", "--out", filepath.Join(tmp, "e1")},
		{"config", "bind", "--candidate", localCand, "--pid", strconv.Itoa(localCmd.Process.Pid), "--endpoint", localEndpoint, "--out", existingOut},
		{"config", "bind", "--candidate", commCand, "--pid", strconv.Itoa(badCmd.Process.Pid), "--endpoint", commEndpoint, "--out", filepath.Join(tmp, "e2")},
		{"config", "bind", "--candidate", localCand, "--pid", strconv.Itoa(badCmd.Process.Pid), "--endpoint", localEndpoint, "--out", filepath.Join(tmp, "e3")},
		{"config", "bind", "--candidate", commCand, "--pid", "99999999", "--endpoint", commEndpoint, "--out", filepath.Join(tmp, "e4")},
		{"config", "bind", "--candidate", localCand, "--pid", "99999999", "--endpoint", localEndpoint, "--out", filepath.Join(tmp, "e5")},
	}
	for _, args := range errCases {
		canon, _ := assertGoCLIExpect(t, root, goBin, env, args, 2, true)
		if !strings.Contains(canon, `"status":"blocked"`) {
			t.Errorf("%v expected status=blocked: %s", args, canon)
		}
	}

	// 4. POSIX symlink/.. + trailing-space path preservation on --candidate and --out.
	if runtime.GOOS != "windows" {
		symParent := filepath.Join(tmp, "bind-sym-parent")
		symSub := filepath.Join(symParent, "sub")
		_ = os.MkdirAll(symSub, 0o755)
		link := filepath.Join(tmp, "bind-link")
		if err := os.Symlink(symSub, link); err != nil {
			t.Fatal(err)
		}
		commSub := filepath.Join(commWorkDir, "sub")
		_ = os.MkdirAll(commSub, 0o755)
		candLink := filepath.Join(tmp, "cand-link")
		if err := os.Symlink(commSub, candLink); err != nil {
			t.Fatal(err)
		}
		realOut := filepath.Join(symParent, "bound-sym ")
		w3bRunAndSnapshot(t, "bind-symlink-space", root, goBin, env, []string{
			"config", "bind", "--candidate", candLink + "/../candidate.toml",
			"--pid", strconv.Itoa(commCmd.Process.Pid),
			"--endpoint", commEndpoint,
			"--out", link + "/../bound-sym ",
		}, realOut)
		if _, err := os.Stat(filepath.Join(realOut, "config.toml")); err != nil {
			t.Errorf("expected bound config.toml under %q: %v", realOut, err)
		}
	}
}

func TestW3bPreparationErrorHandling(t *testing.T) {
	cfg := provisionedRunConfig{label: "preparation failed", successStatus: "prepared"}
	cases := []struct {
		name           string
		err            error
		wantCode       int
		wantStatus     string
		wantLimitation string
		wantStderr     string
	}{
		{"config_prep_blocked", &config.PreparationError{Code: 2, Reason: "startup_arguments_mismatch"}, 2, "blocked", "startup_arguments_mismatch", "preparation failed: startup_arguments_mismatch\n"},
		{"config_prep_error", &config.PreparationError{Code: 4, Reason: "serialization_mismatch"}, 4, "error", "serialization_mismatch", "preparation failed: serialization_mismatch\n"},
		{"config_prep_interrupted", &config.PreparationError{Code: 130, Reason: "cancelled"}, 130, "interrupted", "cancelled", "preparation failed: cancelled\n"},
		{"prov_prep", provisioning.NewPrepError("output_exists", 2, nil), 2, "blocked", "output_exists", "preparation failed: output_exists\n"},
		{"contract_err", &evidence.ContractError{Field: "config.endpoint.url", Reason: "requires a loopback origin without credentials"}, 2, "blocked", "invalid_input", "config.endpoint.url: requires a loopback origin without credentials\n"},
		{"bundle_contract_err", &bundles.ContractError{Field: "bundle", Reason: "invalid"}, 2, "blocked", "invalid_input", "bundle: invalid\n"},
		{"preflight_err", &evidence.PreflightError{Code: "local_engine_startup_mismatch"}, 2, "blocked", "local_engine_startup_mismatch", "preflight blocked; verify configuration, identity and service readiness\n"},
		{"ctx_canceled", context.Canceled, 130, "interrupted", "cancelled", "cancelled\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := captureStdoutStderr(t, func() int {
				return handleProvisioningError("config bind", cfg, context.Background(), tc.err)
			})
			if code != tc.wantCode {
				t.Fatalf("code=%d want %d (out=%s)", code, tc.wantCode, out)
			}
			if string(errOut) != tc.wantStderr {
				t.Errorf("stderr=%q want %q", string(errOut), tc.wantStderr)
			}
			var doc struct {
				Status      string   `json:"status"`
				Limitations []string `json:"limitations"`
			}
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatalf("invalid json: %v\n%s", err, out)
			}
			if doc.Status != tc.wantStatus || len(doc.Limitations) != 1 || doc.Limitations[0] != tc.wantLimitation {
				t.Errorf("unexpected envelope: %s", out)
			}
		})
	}
}
