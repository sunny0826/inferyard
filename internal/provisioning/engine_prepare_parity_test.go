package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func runPythonJSONScript(t *testing.T, cliDir, script string, stdinPayload any, args ...string) any {
	t.Helper()
	var cmd *exec.Cmd
	venvPy := filepath.Join(cliDir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		venvPy = filepath.Join(cliDir, ".venv", "Scripts", "python.exe")
	}
	cmdArgs := append([]string{"-c", script}, args...)
	if info, err := os.Stat(venvPy); err == nil && !info.IsDir() {
		cmd = exec.Command(venvPy, cmdArgs...)
	} else {
		uvPath, err := exec.LookPath("uv")
		if err != nil {
			t.Skip("neither cli/.venv python nor uv found; skipping parity test")
		}
		cmd = exec.Command(uvPath, append([]string{"run", "--frozen", "--project", cliDir, "python"}, cmdArgs...)...)
	}
	cmd.Env = append(os.Environ(), "INFERYARD_NO_SYSTEM_PROXY=1")
	if stdinPayload != nil {
		raw, err := json.Marshal(stdinPayload)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdin = bytes.NewReader(raw)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed (%v): stderr=%s", err, stderr.String())
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode python output (%v): %s", err, stdout.String())
	}
	return out
}

func TestEnginePrepareAndAcquireOfflineErrorParityWithPython(t *testing.T) {
	cliDir := findCLIDir(t)
	existingDir := filepath.Join(t.TempDir(), "already-exists")
	_ = os.MkdirAll(existingDir, 0o755)
	dummyFile := filepath.Join(t.TempDir(), "dummy.zip")
	_ = os.WriteFile(dummyFile, []byte("zip"), 0o600)

	cases := []struct {
		name string
		run  func() error
		args []string
	}{
		{
			"acquire/http-rejected",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "http://example.test/e.tar.gz", OutDir: filepath.Join(t.TempDir(), "o")})
				return err
			},
			[]string{"engine", "acquire", "--source", "http://example.test/e.tar.gz", "--out", filepath.Join(t.TempDir(), "p")},
		},
		{
			"acquire/query-rejected",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "https://example.test/e.tar.gz?token=SECRET", OutDir: filepath.Join(t.TempDir(), "o")})
				return err
			},
			[]string{"engine", "acquire", "--source", "https://example.test/e.tar.gz?token=SECRET", "--out", filepath.Join(t.TempDir(), "p")},
		},
		{
			"acquire/bad-proxy",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "https://example.test/e.tar.gz", OutDir: filepath.Join(t.TempDir(), "o"), ProxyOrigin: "socks5://127.0.0.1:1080"})
				return err
			},
			[]string{"engine", "acquire", "--source", "https://example.test/e.tar.gz", "--out", filepath.Join(t.TempDir(), "p"), "--proxy-origin", "socks5://127.0.0.1:1080"},
		},
		{
			"acquire/output-exists",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "https://example.test/e.tar.gz", OutDir: existingDir})
				return err
			},
			[]string{"engine", "acquire", "--source", "https://example.test/e.tar.gz", "--out", existingDir},
		},
		{
			"prepare/not-engine-ext",
			func() error {
				_, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: "https://example.test/foo.bin", OutDir: filepath.Join(t.TempDir(), "o")})
				return err
			},
			[]string{"engine", "prepare", "--source", "https://example.test/foo.bin", "--out", filepath.Join(t.TempDir(), "p")},
		},
		{
			"prepare/bad-sha",
			func() error {
				_, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: "https://example.test/e.tar.gz", OutDir: filepath.Join(t.TempDir(), "o"), ExpectedSHA256: "NOTHEX"})
				return err
			},
			[]string{"engine", "prepare", "--source", "https://example.test/e.tar.gz", "--out", filepath.Join(t.TempDir(), "p"), "--expected-sha256", "NOTHEX"},
		},
		{
			"prepare/output-exists",
			func() error {
				_, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: "https://example.test/e.tar.gz", OutDir: existingDir})
				return err
			},
			[]string{"engine", "prepare", "--source", "https://example.test/e.tar.gz", "--out", existingDir},
		},
		{
			"venv/missing-pkgs",
			func() error {
				_, err := PrepareManagedVenv(context.Background(), ManagedVenvOptions{OutDir: filepath.Join(t.TempDir(), "v"), Family: "mlx-lm"})
				return err
			},
			[]string{"engine", "prepare-venv", "--family", "mlx-lm", "--out", filepath.Join(t.TempDir(), "vp")},
		},
		{
			"venv/dash-pkg",
			func() error {
				_, err := PrepareManagedVenv(context.Background(), ManagedVenvOptions{OutDir: filepath.Join(t.TempDir(), "v"), Family: "mlx-lm", Packages: []string{"--index-url=http://evil"}})
				return err
			},
			[]string{"engine", "prepare-venv", "--family", "mlx-lm", "--out", filepath.Join(t.TempDir(), "vp"), "--package=--index-url=http://evil"},
		},
	}
	if runtime.GOOS != "windows" {
		cases = append(cases, struct {
			name string
			run  func() error
			args []string
		}{
			"runtime-prepare/non-windows",
			func() error {
				_, err := PrepareRuntime(context.Background(), RuntimePrepareOptions{
					Profile: pinnedWinRelease + "-win-cpu-x64", Archive: dummyFile, OutDir: filepath.Join(t.TempDir(), "rt"),
				})
				return err
			},
			[]string{"runtime", "prepare", "--profile", pinnedWinRelease + "-win-cpu-x64", "--archive", dummyFile, "--out", filepath.Join(t.TempDir(), "rtp")},
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pyCode, pyDoc, pyStderr := runPythonCLI(t, cliDir, nil, tc.args...)
			goErr := tc.run()
			var prep *PreparationError
			if !errors.As(goErr, &prep) {
				t.Fatalf("expected PreparationError, got %v", goErr)
			}
			lims, _ := pyDoc["limitations"].([]any)
			if pyCode != prep.Code || len(lims) != 1 || lims[0] != prep.Reason {
				t.Fatalf("parity mismatch: go=(code=%d reason=%q) py=(code=%d lims=%v stderr=%s)", prep.Code, prep.Reason, pyCode, lims, pyStderr)
			}
			pyDetails, _ := pyDoc["details"].(map[string]any)
			for _, k := range []string{"failure_stage", "failure_cause"} {
				if prep.Details[k] != pyDetails[k] {
					t.Fatalf("details[%s] mismatch: go=%v py=%v", k, prep.Details, pyDetails)
				}
			}
		})
	}
}

func TestRuntimeSpecsAndPartNamesParityWithPython(t *testing.T) {
	cliDir := findCLIDir(t)
	script := `import json, sys
from inferyard.provisioning.linux_cuda_runtime import engine_part_names_from_params, normalize_runtime_specs
from inferyard.provisioning.preparation_io import PreparationError
p = json.load(sys.stdin)
try:
    specs = normalize_runtime_specs(
        p.get("source_url") or "", runtime_profile=p.get("runtime_profile"),
        runtime_url=p.get("runtime_source_url"),
        runtime_expected_sha256=p.get("runtime_expected_sha256"),
        runtime_sources=p.get("runtime_sources"),
    )
    out_specs = [{"url": s.source.url, "expected_sha256": s.expected_sha256 or ""} for s in specs]
    spec_err = None
except PreparationError as exc:
    out_specs, spec_err = None, exc.reason
parts = sorted(engine_part_names_from_params(p))
print(json.dumps({"specs": out_specs, "spec_err": spec_err, "parts": parts}))`

	shaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	paramSets := []struct {
		name   string
		params map[string]any
	}{
		{"prism-cuda-default", map[string]any{"source_url": PrismLinuxCUDA128URL}},
		{"upstream-cuda-default", map[string]any{"source_url": UpstreamB12973LinuxCUDA128URL}},
		{"single-collision", map[string]any{"source_url": "https://example.test/a/e.zip", "runtime_source_url": "https://example.test/b/e.zip"}},
		{"multi-collision", map[string]any{
			"source_url":      "https://example.test/a/e.zip",
			"runtime_sources": []any{map[string]any{"source_url": "https://example.test/b/e.zip", "expected_sha256": shaA}, "https://example.test/c/e.zip"},
		}},
		{"profile-too-many", map[string]any{
			"source_url": "https://example.test/e.zip", "runtime_profile": "p",
			"runtime_sources": []any{"https://example.test/r1.zip", "https://example.test/r2.zip"},
		}},
		{"bad-sha", map[string]any{"source_url": "https://example.test/e.zip", "runtime_source_url": "https://example.test/r.zip", "runtime_expected_sha256": "BAD"}},
	}
	for _, tc := range paramSets {
		t.Run(tc.name, func(t *testing.T) {
			pyRes := runPythonJSONScript(t, cliDir, script, tc.params).(map[string]any)
			goSpecs, goSpecErr := NormalizeRuntimeSpecs(tc.params)
			goParts, goPartsErr := ExpectedEnginePartNames(tc.params)

			if pyErr, _ := pyRes["spec_err"].(string); pyErr != "" {
				assertPrepReason(t, goSpecErr, pyErr)
				if goPartsErr == nil {
					t.Fatalf("expected ExpectedEnginePartNames error for %s, got %v", tc.name, goParts)
				}
				return
			}
			if goSpecErr != nil || goPartsErr != nil {
				t.Fatalf("unexpected go error: specErr=%v partsErr=%v", goSpecErr, goPartsErr)
			}
			var wantSpecs []RuntimeSourceSpec
			for _, raw := range pyRes["specs"].([]any) {
				m := raw.(map[string]any)
				wantSpecs = append(wantSpecs, RuntimeSourceSpec{URL: m["url"].(string), ExpectedSHA256: m["expected_sha256"].(string)})
			}
			if !reflect.DeepEqual(goSpecs, wantSpecs) {
				t.Fatalf("specs mismatch:\n go=%+v\n py=%+v", goSpecs, wantSpecs)
			}
			var wantParts []string
			for _, raw := range pyRes["parts"].([]any) {
				wantParts = append(wantParts, raw.(string))
			}
			if !reflect.DeepEqual(goParts, wantParts) {
				t.Fatalf("parts mismatch:\n go=%v\n py=%v", goParts, wantParts)
			}
		})
	}
}

func TestEngineAcquireAndPrepareLocalTLSParityWithPython(t *testing.T) {
	cliDir := findCLIDir(t)
	llamaTar := makeTestTarGz(t, []tarSpec{
		{name: "llama-b12232/llama-server", data: []byte("#!/bin/sh\nexit 0\n"), mode: 0o755},
		{name: "llama-b12232/libggml.so", data: []byte("GGML_SO"), mode: 0o755},
	})
	cudartWhl := makeTestZip(t, []zipSpec{
		{name: "nvidia/cuda_runtime/lib/libcudart.so.12", data: []byte("CUDART_SO"), attr: (zipModeReg | 0o755) << 16},
	})
	ninferTar := makeTestTarGz(t, []tarSpec{
		{name: "ninfer-serve", data: []byte("#!/bin/sh\nexit 0\n"), mode: 0o755},
		{name: "runtime/cuda/libcudart.so.12", data: []byte("NINFER_SO"), mode: 0o755},
	})
	srv, goClient := newLocalTLSClient(t, map[string][]byte{
		"/releases/download/prism-b12232-f702476/llama-bin.tar.gz": llamaTar,
		"/wheels/cudart.whl":                      cudartWhl,
		"/releases/download/v0.4.2/ninfer.tar.gz": ninferTar,
	})
	certPath := writeCertPEM(t, srv)

	pyLiveScript := `import json, sys, httpx
from pathlib import Path
from inferyard.provisioning.engine_source import acquire
from inferyard.provisioning.engine_prepare import prepare
cert, base_url, op, src, out_dir, rt_json = sys.argv[1:7]
class RewriteTransport(httpx.HTTPTransport):
    def handle_request(self, request):
        target = httpx.URL(base_url)
        request.url = request.url.copy_with(scheme=target.scheme, host=target.host, port=target.port)
        return super().handle_request(request)
rt_sources = json.loads(rt_json) if rt_json else None
with httpx.Client(transport=RewriteTransport(verify=cert), trust_env=False, follow_redirects=True) as client:
    res = acquire(src, Path(out_dir), client=client) if op == "acquire" else prepare(src, Path(out_dir), runtime_sources=rt_sources, client=client)
print(json.dumps(res))`

	tmp := t.TempDir()
	// 1) Local TLS engine acquire parity.
	acqURL := "https://example.test/releases/download/prism-b12232-f702476/llama-bin.tar.gz"
	goAcqOut, pyAcqOut := filepath.Join(tmp, "go-acq"), filepath.Join(tmp, "py-acq")
	goAcq, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: acqURL, OutDir: goAcqOut, Client: goClient})
	if err != nil {
		t.Fatalf("go AcquireEngine failed: %v", err)
	}
	pyAcq := runPythonJSONScript(t, cliDir, pyLiveScript, nil, certPath, srv.URL, "acquire", acqURL, pyAcqOut, "").(map[string]any)
	pyAcqBytes, _ := pyAcq["bytes"].(json.Number).Int64()
	if goAcq["sha256"] != pyAcq["sha256"] || goAcq["bytes"].(int64) != pyAcqBytes ||
		filepath.Base(goAcq["source_record"].(string)) != filepath.Base(pyAcq["source_record"].(string)) {
		t.Fatalf("acquire parity mismatch:\n go=%v\n py=%v", goAcq, pyAcq)
	}

	// 2) Local TLS engine prepare + Linux CUDA wheel flattening parity.
	rtURL := "https://example.test/wheels/cudart.whl"
	goPrepOut, pyPrepOut := filepath.Join(tmp, "go-prep"), filepath.Join(tmp, "py-prep")
	goPrep, err := PrepareEngine(context.Background(), EnginePrepareOptions{
		Source: acqURL, OutDir: goPrepOut, Client: goClient,
		RuntimeSources: []RuntimeSourceSpec{{URL: rtURL, ExpectedSHA256: sha256HexBytes(cudartWhl)}},
	})
	if err != nil {
		t.Fatalf("go PrepareEngine failed: %v", err)
	}
	rtJSON, _ := json.Marshal([]map[string]any{{"url": rtURL, "expected_sha256": sha256HexBytes(cudartWhl)}})
	pyPrep := runPythonJSONScript(t, cliDir, pyLiveScript, nil, certPath, srv.URL, "prepare", acqURL, pyPrepOut, string(rtJSON)).(map[string]any)
	pyPrepBytes, _ := pyPrep["bytes"].(json.Number).Int64()
	if goPrep["sha256"] != pyPrep["sha256"] || goPrep["bytes"].(int64) != pyPrepBytes {
		t.Fatalf("prepare parity mismatch:\n go=%v\n py=%v", goPrep, pyPrep)
	}
	for _, rel := range []string{"llama-b12232/llama-server", "llama-b12232/libcudart.so.12"} {
		gB, gErr := os.ReadFile(filepath.Join(goPrepOut, rel))
		pB, pErr := os.ReadFile(filepath.Join(pyPrepOut, rel))
		if gErr != nil || pErr != nil || !bytes.Equal(gB, pB) {
			t.Fatalf("extracted %s mismatch: goErr=%v pyErr=%v", rel, gErr, pErr)
		}
	}
	goRcpt, pyRcpt := ReadManagedEngineReceipt(goPrepOut), ReadManagedEngineReceipt(pyPrepOut)
	for _, k := range []string{"definition", "family", "version", "install_mode", "source_url"} {
		if goRcpt[k] != pyRcpt[k] {
			t.Fatalf("managed receipt[%s] mismatch: go=%v py=%v", k, goRcpt[k], pyRcpt[k])
		}
	}

	// 3) Local TLS engine prepare NInfer parity (installation.json + flattened CUDA lib).
	ninferURL := "https://example.test/releases/download/v0.4.2/ninfer.tar.gz"
	goNOut, pyNOut := filepath.Join(tmp, "go-ninfer"), filepath.Join(tmp, "py-ninfer")
	if _, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: ninferURL, OutDir: goNOut, Client: goClient}); err != nil {
		t.Fatalf("go PrepareEngine ninfer failed: %v", err)
	}
	_ = runPythonJSONScript(t, cliDir, pyLiveScript, nil, certPath, srv.URL, "prepare", ninferURL, pyNOut, "")
	var goInst, pyInst map[string]any
	gRaw, _ := os.ReadFile(filepath.Join(goNOut, "installation.json"))
	pRaw, _ := os.ReadFile(filepath.Join(pyNOut, "installation.json"))
	_ = json.Unmarshal(gRaw, &goInst)
	_ = json.Unmarshal(pRaw, &pyInst)
	if goInst["family"] != pyInst["family"] || goInst["definition"] != pyInst["definition"] ||
		filepath.Base(goInst["executable"].(string)) != filepath.Base(pyInst["executable"].(string)) {
		t.Fatalf("ninfer installation parity mismatch:\n go=%v\n py=%v", goInst, pyInst)
	}
}
