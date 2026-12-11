package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func TestEnginePrepareAndAcquireOfflineErrors(t *testing.T) {
	existingDir := filepath.Join(t.TempDir(), "already-exists")
	_ = os.MkdirAll(existingDir, 0o755)
	dummyFile := filepath.Join(t.TempDir(), "dummy.zip")
	_ = os.WriteFile(dummyFile, []byte("zip"), 0o600)

	cases := []struct {
		name       string
		run        func() error
		wantCode   int
		wantReason string
	}{
		{
			"acquire/http-rejected",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "http://example.test/e.tar.gz", OutDir: filepath.Join(t.TempDir(), "o")})
				return err
			},
			2, "invalid_engine_source",
		},
		{
			"acquire/query-rejected",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "https://example.test/e.tar.gz?token=SECRET", OutDir: filepath.Join(t.TempDir(), "o")})
				return err
			},
			2, "invalid_engine_source",
		},
		{
			"acquire/bad-proxy",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "https://example.test/e.tar.gz", OutDir: filepath.Join(t.TempDir(), "o"), ProxyOrigin: "socks5://127.0.0.1:1080"})
				return err
			},
			2, "invalid_proxy_origin",
		},
		{
			"acquire/output-exists",
			func() error {
				_, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: "https://example.test/e.tar.gz", OutDir: existingDir})
				return err
			},
			2, "output_exists",
		},
		{
			"prepare/not-engine-ext",
			func() error {
				_, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: "https://example.test/foo.bin", OutDir: filepath.Join(t.TempDir(), "o")})
				return err
			},
			2, "engine_binary_missing",
		},
		{
			"prepare/bad-sha",
			func() error {
				_, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: "https://example.test/e.tar.gz", OutDir: filepath.Join(t.TempDir(), "o"), ExpectedSHA256: "NOTHEX"})
				return err
			},
			2, "invalid_input",
		},
		{
			"prepare/output-exists",
			func() error {
				_, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: "https://example.test/e.tar.gz", OutDir: existingDir})
				return err
			},
			2, "output_exists",
		},
		{
			"venv/missing-pkgs",
			func() error {
				_, err := PrepareManagedVenv(context.Background(), ManagedVenvOptions{OutDir: filepath.Join(t.TempDir(), "v"), Family: "mlx-lm"})
				return err
			},
			2, "invalid_input",
		},
		{
			"venv/dash-pkg",
			func() error {
				_, err := PrepareManagedVenv(context.Background(), ManagedVenvOptions{OutDir: filepath.Join(t.TempDir(), "v"), Family: "mlx-lm", Packages: []string{"--index-url=http://evil"}})
				return err
			},
			2, "invalid_input",
		},
	}
	if runtime.GOOS != "windows" {
		cases = append(cases, struct {
			name       string
			run        func() error
			wantCode   int
			wantReason string
		}{
			"runtime-prepare/non-windows",
			func() error {
				_, err := PrepareRuntime(context.Background(), RuntimePrepareOptions{
					Profile: pinnedWinRelease + "-win-cpu-x64", Archive: dummyFile, OutDir: filepath.Join(t.TempDir(), "rt"),
				})
				return err
			},
			2, "unsupported_platform",
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goErr := tc.run()
			var prep *PreparationError
			if !errors.As(goErr, &prep) {
				t.Fatalf("expected PreparationError, got %v", goErr)
			}
			if prep.Code != tc.wantCode || prep.Reason != tc.wantReason {
				t.Fatalf("got (code=%d reason=%q), want (code=%d reason=%q)", prep.Code, prep.Reason, tc.wantCode, tc.wantReason)
			}
		})
	}
}

func TestRuntimeSpecsAndPartNames(t *testing.T) {
	shaA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("prism-cuda-default", func(t *testing.T) {
		params := map[string]any{"source_url": PrismLinuxCUDA128URL}
		specs, err := NormalizeRuntimeSpecs(params)
		if err != nil {
			t.Fatalf("NormalizeRuntimeSpecs: %v", err)
		}
		if len(specs) == 0 {
			t.Fatal("expected default CUDA runtime specs for prism CUDA128 URL")
		}
		parts, err := ExpectedEnginePartNames(params)
		if err != nil || len(parts) != 1+len(specs) {
			t.Fatalf("ExpectedEnginePartNames = (%v, %v), want %d parts", parts, err, 1+len(specs))
		}
	})

	t.Run("upstream-cuda-default", func(t *testing.T) {
		params := map[string]any{"source_url": UpstreamB12973LinuxCUDA128URL}
		specs, err := NormalizeRuntimeSpecs(params)
		if err != nil {
			t.Fatalf("NormalizeRuntimeSpecs: %v", err)
		}
		if len(specs) == 0 {
			t.Fatal("expected default CUDA runtime specs for upstream b12973 URL")
		}
		parts, err := ExpectedEnginePartNames(params)
		if err != nil || len(parts) != 1+len(specs) {
			t.Fatalf("ExpectedEnginePartNames = (%v, %v), want %d parts", parts, err, 1+len(specs))
		}
	})

	t.Run("single-collision", func(t *testing.T) {
		params := map[string]any{
			"source_url":         "https://example.test/a/e.zip",
			"runtime_source_url": "https://example.test/b/e.zip",
		}
		specs, err := NormalizeRuntimeSpecs(params)
		if err != nil {
			t.Fatalf("NormalizeRuntimeSpecs: %v", err)
		}
		wantSpecs := []RuntimeSourceSpec{{URL: "https://example.test/b/e.zip"}}
		if !reflect.DeepEqual(specs, wantSpecs) {
			t.Fatalf("specs = %+v, want %+v", specs, wantSpecs)
		}
		parts, err := ExpectedEnginePartNames(params)
		if err != nil {
			t.Fatalf("ExpectedEnginePartNames: %v", err)
		}
		wantParts := []string{"e.zip.part", "e.zip.runtime.part"}
		if !reflect.DeepEqual(parts, wantParts) {
			t.Fatalf("parts = %v, want %v", parts, wantParts)
		}
	})

	t.Run("multi-collision", func(t *testing.T) {
		params := map[string]any{
			"source_url": "https://example.test/a/e.zip",
			"runtime_sources": []any{
				map[string]any{"source_url": "https://example.test/b/e.zip", "expected_sha256": shaA},
				"https://example.test/c/e.zip",
			},
		}
		specs, err := NormalizeRuntimeSpecs(params)
		if err != nil {
			t.Fatalf("NormalizeRuntimeSpecs: %v", err)
		}
		wantSpecs := []RuntimeSourceSpec{
			{URL: "https://example.test/b/e.zip", ExpectedSHA256: shaA},
			{URL: "https://example.test/c/e.zip"},
		}
		if !reflect.DeepEqual(specs, wantSpecs) {
			t.Fatalf("specs = %+v, want %+v", specs, wantSpecs)
		}
		parts, err := ExpectedEnginePartNames(params)
		if err != nil {
			t.Fatalf("ExpectedEnginePartNames: %v", err)
		}
		wantParts := []string{"e.zip.part", "runtime_00_e.zip.part", "runtime_01_e.zip.part"}
		if !reflect.DeepEqual(parts, wantParts) {
			t.Fatalf("parts = %v, want %v", parts, wantParts)
		}
	})

	t.Run("profile-too-many", func(t *testing.T) {
		params := map[string]any{
			"source_url":      "https://example.test/e.zip",
			"runtime_profile": "p",
			"runtime_sources": []any{"https://example.test/r1.zip", "https://example.test/r2.zip"},
		}
		_, err := NormalizeRuntimeSpecs(params)
		assertPrepReason(t, err, "invalid_input")
		if _, pErr := ExpectedEnginePartNames(params); pErr == nil {
			t.Fatal("expected ExpectedEnginePartNames error for profile-too-many")
		}
	})

	t.Run("bad-sha", func(t *testing.T) {
		params := map[string]any{
			"source_url":              "https://example.test/e.zip",
			"runtime_source_url":      "https://example.test/r.zip",
			"runtime_expected_sha256": "BAD",
		}
		_, err := NormalizeRuntimeSpecs(params)
		assertPrepReason(t, err, "invalid_input")
		if _, pErr := ExpectedEnginePartNames(params); pErr == nil {
			t.Fatal("expected ExpectedEnginePartNames error for bad-sha")
		}
	})
}

func TestEngineAcquireAndPrepareLocalTLS(t *testing.T) {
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
	_, goClient := newLocalTLSClient(t, map[string][]byte{
		"/releases/download/prism-b12232-f702476/llama-bin.tar.gz": llamaTar,
		"/wheels/cudart.whl":                      cudartWhl,
		"/releases/download/v0.4.2/ninfer.tar.gz": ninferTar,
	})

	tmp := t.TempDir()
	// 1) Local TLS engine acquire.
	acqURL := "https://example.test/releases/download/prism-b12232-f702476/llama-bin.tar.gz"
	goAcqOut := filepath.Join(tmp, "go-acq")
	goAcq, err := AcquireEngine(context.Background(), EngineAcquireOptions{Source: acqURL, OutDir: goAcqOut, Client: goClient})
	if err != nil {
		t.Fatalf("go AcquireEngine failed: %v", err)
	}
	if goAcq["sha256"] != sha256HexBytes(llamaTar) || goAcq["bytes"].(int64) != int64(len(llamaTar)) {
		t.Fatalf("acquire sha/bytes mismatch: got=%v want sha=%s len=%d", goAcq, sha256HexBytes(llamaTar), len(llamaTar))
	}
	if filepath.Base(goAcq["source_record"].(string)) != "engine-source.json" {
		t.Fatalf("unexpected source_record: %v", goAcq["source_record"])
	}

	// 2) Local TLS engine prepare + Linux CUDA wheel flattening.
	rtURL := "https://example.test/wheels/cudart.whl"
	goPrepOut := filepath.Join(tmp, "go-prep")
	goPrep, err := PrepareEngine(context.Background(), EnginePrepareOptions{
		Source: acqURL, OutDir: goPrepOut, Client: goClient,
		RuntimeSources: []RuntimeSourceSpec{{URL: rtURL, ExpectedSHA256: sha256HexBytes(cudartWhl)}},
	})
	if err != nil {
		t.Fatalf("go PrepareEngine failed: %v", err)
	}
	if goPrep["sha256"] != sha256HexBytes(llamaTar) || goPrep["bytes"].(int64) != int64(len(llamaTar)) {
		t.Fatalf("prepare sha/bytes mismatch: %v", goPrep)
	}
	wantFiles := map[string][]byte{
		"llama-b12232/llama-server":   []byte("#!/bin/sh\nexit 0\n"),
		"llama-b12232/libcudart.so.12": []byte("CUDART_SO"),
	}
	for rel, want := range wantFiles {
		got, gErr := os.ReadFile(filepath.Join(goPrepOut, rel))
		if gErr != nil || !bytes.Equal(got, want) {
			t.Fatalf("extracted %s mismatch: err=%v got=%q want=%q", rel, gErr, string(got), string(want))
		}
	}
	rcpt := ReadManagedEngineReceipt(goPrepOut)
	if rcpt["family"] != "llama-cpp" || rcpt["source_url"] != acqURL || rcpt["definition"] == "" || rcpt["install_mode"] == "" {
		t.Fatalf("unexpected managed receipt: %#v", rcpt)
	}

	// 3) Local TLS engine prepare NInfer (installation.json + flattened CUDA lib).
	ninferURL := "https://example.test/releases/download/v0.4.2/ninfer.tar.gz"
	goNOut := filepath.Join(tmp, "go-ninfer")
	if _, err := PrepareEngine(context.Background(), EnginePrepareOptions{Source: ninferURL, OutDir: goNOut, Client: goClient}); err != nil {
		t.Fatalf("go PrepareEngine ninfer failed: %v", err)
	}
	var goInst map[string]any
	gRaw, err := os.ReadFile(filepath.Join(goNOut, "installation.json"))
	if err != nil {
		t.Fatalf("read ninfer installation.json: %v", err)
	}
	if err := json.Unmarshal(gRaw, &goInst); err != nil {
		t.Fatalf("unmarshal ninfer installation.json: %v", err)
	}
	if goInst["family"] != "ninfer" || goInst["definition"] == "" || filepath.Base(goInst["executable"].(string)) != "ninfer-serve" {
		t.Fatalf("unexpected ninfer installation: %#v", goInst)
	}
}
