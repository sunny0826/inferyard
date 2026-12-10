package platforms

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
	"time"
)

func mustPastTime() time.Time {
	return time.Now().Add(-time.Second)
}

func runPythonAssetsScan(t *testing.T, cliDir string, args ...string) (int, map[string]any) {
	t.Helper()
	subArgs := append([]string{"assets", "scan"}, args...)
	var cmd *exec.Cmd
	venvExe := filepath.Join(cliDir, ".venv", "bin", "inferyard")
	if runtime.GOOS == "windows" {
		venvExe = filepath.Join(cliDir, ".venv", "Scripts", "inferyard.exe")
	}
	if isFileFollow(venvExe) {
		cmd = exec.Command(venvExe, subArgs...)
	} else {
		uvPath, err := exec.LookPath("uv")
		if err != nil {
			t.Skip("neither cli/.venv/bin/inferyard nor uv found; skipping Python parity test")
		}
		uvArgs := append([]string{"run", "--frozen", "--project", cliDir, "inferyard"}, subArgs...)
		cmd = exec.Command(uvPath, uvArgs...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Skipf("python inferyard assets scan unavailable (%v); skipping parity test", err)
		}
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode python assets scan output (exit=%d): %v\nstdout=%s\nstderr=%s", exitCode, err, stdout.String(), stderr.String())
	}
	return exitCode, doc
}

func buildAssetScanParityFixture(t *testing.T) (modelsRoot, enginesRoot, missingRoot string) {
	t.Helper()
	tmp := t.TempDir()
	modelsRoot = filepath.Join(tmp, "models")
	enginesRoot = filepath.Join(tmp, "engines")
	missingRoot = filepath.Join(tmp, "missing-root")

	// Models: Prism GGUF, no-chat GGUF, corrupt GGUF, complete & partial split GGUF, PolyStrata aux, .ninfer v2/v3, directory models.
	writeTestGGUF(t, filepath.Join(modelsRoot, "prism", "bonsai.gguf"), map[string]any{
		"general.name": "Bonsai-Prism", "general.architecture": "qwen35",
		"general.file_type": uint32(141), "qwen35.context_length": uint32(32768),
		"tokenizer.chat_template": "{{ messages }}",
	}, 16)
	writeTestGGUF(t, filepath.Join(modelsRoot, "no-chat.gguf"), map[string]any{
		"general.name": "NoChat", "general.architecture": "llama", "llama.context_length": uint32(4096),
	}, 16)
	_ = os.WriteFile(filepath.Join(modelsRoot, "corrupt.gguf"), []byte("BAD"), 0o600)
	writeTestGGUF(t, filepath.Join(modelsRoot, "shards", "Split-00001-of-00002.gguf"), map[string]any{
		"general.architecture": "llama", "split.count": uint32(2), "tokenizer.chat_template": "ok",
	}, 8)
	writeTestGGUF(t, filepath.Join(modelsRoot, "shards", "Split-00002-of-00002.gguf"), map[string]any{"split.count": uint32(2)}, 8)
	writeTestGGUF(t, filepath.Join(modelsRoot, "shards", "Partial-00001-of-00003.gguf"), map[string]any{"general.architecture": "llama"}, 8)
	writeTestGGUF(t, filepath.Join(modelsRoot, "polystrata-data", "mtp", "mtp-sidecar.gguf"), map[string]any{"general.architecture": "llama"}, 4)
	writeTestNinferV2(t, filepath.Join(modelsRoot, "nf", "v2.ninfer"), true, true)
	writeTestNinferV3(t, filepath.Join(modelsRoot, "nf", "v3.ninfer"))

	mlxDir := filepath.Join(modelsRoot, "dir-mlx")
	writeTestJSON(t, filepath.Join(mlxDir, "config.json"), map[string]any{
		"model_type": "qwen3_5", "text_config": map[string]any{"max_position_embeddings": 131072},
		"quantization": map[string]any{"bits": 4, "group_size": 64},
	})
	writeTestJSON(t, filepath.Join(mlxDir, "tokenizer.json"), map[string]any{})
	_ = os.WriteFile(filepath.Join(mlxDir, "chat_template.jinja"), []byte("{{ messages }}"), 0o600)
	_ = os.WriteFile(filepath.Join(mlxDir, "model.safetensors"), []byte("MLX_WEIGHTS"), 0o600)

	ptDir := filepath.Join(modelsRoot, "dir-pt")
	writeTestJSON(t, filepath.Join(ptDir, "config.json"), map[string]any{"model_type": "qwen3", "max_position_embeddings": 8192})
	writeTestJSON(t, filepath.Join(ptDir, "tokenizer_config.json"), map[string]any{"chat_template": "{{ messages }}"})
	_ = os.WriteFile(filepath.Join(ptDir, "pytorch_model.bin"), []byte("PT_WEIGHTS"), 0o600)

	// Engines: Prism binary + prepare, runtime-receipt binary, ninfer binary, managed mlx-lm venv, vllm cpu/metal venv, coexisting binary+installation.
	writeTestExec(t, filepath.Join(enginesRoot, "llama-prism", "llama-server"), nil)
	writeTestJSON(t, filepath.Join(enginesRoot, "llama-prism", "engine-prepare.json"), map[string]any{
		"kind":       "engine_prepare.v1",
		"source_url": "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-b12232-bin-macos-arm64.tar.gz",
	})
	writeTestExec(t, filepath.Join(enginesRoot, "llama-cuda", "llama-server"), nil)
	writeTestJSON(t, filepath.Join(enginesRoot, "llama-cuda", "runtime-receipt.json"), map[string]any{
		"kind": "community_runtime_receipt.v1", "profile": "windows-x64-cuda", "mode": "cuda",
		"engine_release": "prism-b10743-adfffbe",
		"archives":       []map[string]any{{"role": "engine", "source_url": "https://example.invalid/llama-cuda.zip"}},
	})
	writeTestExec(t, filepath.Join(enginesRoot, "ninfer-rtx40", "bin", "ninfer-kvmem-server.exe"), []byte("MZ"))

	mlxEnv := filepath.Join(enginesRoot, "mlx-lm-latest")
	mlxPy := writeTestExec(t, filepath.Join(mlxEnv, "venv", "bin", "python3"), nil)
	writeTestDistMetadata(t, filepath.Join(mlxEnv, "venv"), "mlx_lm", "mlx-lm", "", "python3.15", "0.24.1")
	writeTestJSON(t, filepath.Join(mlxEnv, "installation.json"), map[string]any{"family": "mlx-lm", "version": "0.24.0", "executable": mlxPy})

	vllmCPU := filepath.Join(enginesRoot, "vllm-0.31.0-cpu")
	vllmCPUPy := writeTestExec(t, filepath.Join(vllmCPU, "venv", "bin", "python3"), nil)
	cpuSite := filepath.Join(vllmCPU, "venv", "lib", "python3.12", "site-packages")
	_ = os.MkdirAll(filepath.Join(cpuSite, "vllm"), 0o755)
	_ = os.WriteFile(filepath.Join(cpuSite, "vllm", "__init__.py"), []byte(""), 0o600)
	writeTestDistMetadata(t, filepath.Join(vllmCPU, "venv"), "vllm", "vllm", "0.31.0", "python3.12", "0.31.0")
	writeTestJSON(t, filepath.Join(vllmCPU, "installation.json"), map[string]any{"family": "vllm", "executable": vllmCPUPy})

	vllmMetal := filepath.Join(enginesRoot, "vllm-0.31.0-metal")
	vllmMetalPy := writeTestExec(t, filepath.Join(vllmMetal, "venv", "bin", "python3"), nil)
	metalSite := filepath.Join(vllmMetal, "venv", "lib", "python3.12", "site-packages")
	_ = os.MkdirAll(filepath.Join(metalSite, "vllm"), 0o755)
	_ = os.WriteFile(filepath.Join(metalSite, "vllm", "__init__.py"), []byte(""), 0o600)
	_ = os.MkdirAll(filepath.Join(metalSite, "vllm_metal-0.31.0.dist-info"), 0o755)
	writeTestDistMetadata(t, filepath.Join(vllmMetal, "venv"), "vllm", "vllm", "0.31.0", "python3.12", "0.31.0")
	writeTestJSON(t, filepath.Join(vllmMetal, "installation.json"), map[string]any{"family": "vllm", "executable": vllmMetalPy})

	coDir := filepath.Join(enginesRoot, "llama-b8508-cuda")
	coBin := writeTestExec(t, filepath.Join(coDir, "llama-server"), nil)
	writeTestJSON(t, filepath.Join(coDir, "installation.json"), map[string]any{"family": "llama-cpp", "version": "b9001", "executable": coBin})

	return modelsRoot, enginesRoot, missingRoot
}

func assertRootsParity(t *testing.T, goRoots, pyRoots []map[string]any) {
	t.Helper()
	if len(goRoots) != len(pyRoots) {
		t.Fatalf("roots length mismatch: go=%d py=%d", len(goRoots), len(pyRoots))
	}
	for i := range goRoots {
		for _, key := range []string{"path", "kind", "disk_usage_bytes"} {
			if !reflect.DeepEqual(goRoots[i][key], pyRoots[i][key]) {
				t.Errorf("roots[%d].%s mismatch:\n  go=%#v\n  py=%#v", i, key, goRoots[i][key], pyRoots[i][key])
			}
		}
		goFree, pyFree := goRoots[i]["disk_free_bytes"], pyRoots[i]["disk_free_bytes"]
		if (goFree == nil) != (pyFree == nil) {
			t.Errorf("roots[%d].disk_free_bytes nullability mismatch: go=%#v py=%#v", i, goFree, pyFree)
		} else if goFree != nil {
			gv, gok := validBytes(goFree)
			pv, pok := validBytes(pyFree)
			if !gok || !pok || gv <= 0 || pv <= 0 {
				t.Errorf("roots[%d].disk_free_bytes invalid: go=%#v py=%#v", i, goFree, pyFree)
			}
		}
	}
}

func TestAssetScanParityWithPython(t *testing.T) {
	cliDir := findRepoCLIDir(t)
	if cliDir == "" {
		t.Skip("cli/ directory not found")
	}
	modelsRoot, enginesRoot, missingRoot := buildAssetScanParityFixture(t)

	for _, includeMeta := range []bool{false, true} {
		name := "basic"
		if includeMeta {
			name = "include_engine_meta"
		}
		t.Run(name, func(t *testing.T) {
			pyArgs := []string{
				"--models-root", modelsRoot,
				"--models-root", missingRoot,
				"--engine-root", enginesRoot,
				"--engine-root", missingRoot,
			}
			if includeMeta {
				pyArgs = append(pyArgs, "--include-engine-meta")
			}
			pyCode, pyDoc := runPythonAssetsScan(t, cliDir, pyArgs...)
			goExec, err := ScanAssets(context.Background(), ScanAssetsOptions{
				ModelsRoots:       []string{modelsRoot, missingRoot},
				EngineRoots:       []string{enginesRoot, missingRoot},
				IncludeEngineMeta: includeMeta,
			})
			if err != nil {
				t.Fatalf("Go ScanAssets failed: %v", err)
			}
			if goExec.ExitCode != pyCode || goExec.Status != asString(pyDoc["status"]) || goExec.Completeness != asString(pyDoc["completeness"]) {
				t.Fatalf("envelope mismatch: go=(%d,%s,%s) py=(%d,%v,%v)", goExec.ExitCode, goExec.Status, goExec.Completeness, pyCode, pyDoc["status"], pyDoc["completeness"])
			}
			goDetails := normalizeViaJSON(t, goExec.Details).(map[string]any)
			pyDetails := pyDoc["details"].(map[string]any)
			for _, key := range []string{"definition", "models", "engines", "total_model_bytes", "model_requests_sent"} {
				if !reflect.DeepEqual(goDetails[key], pyDetails[key]) {
					t.Errorf("details.%s mismatch:\n  go=%#v\n  py=%#v", key, goDetails[key], pyDetails[key])
				}
			}
			assertRootsParity(t, asMapSlice(goDetails["roots"]), asMapSlice(pyDetails["roots"]))
		})
	}

	t.Run("non_directory_root_exit_4", func(t *testing.T) {
		fileRoot := filepath.Join(t.TempDir(), "not-a-dir.txt")
		_ = os.WriteFile(fileRoot, []byte("x"), 0o600)
		pyCode, pyDoc := runPythonAssetsScan(t, cliDir, "--models-root", fileRoot)
		goExec, err := ScanAssets(context.Background(), ScanAssetsOptions{ModelsRoots: []string{fileRoot}})
		if err != nil {
			t.Fatalf("Go ScanAssets returned unexpected err: %v", err)
		}
		if goExec.ExitCode != pyCode || goExec.ExitCode != 4 || goExec.Status != asString(pyDoc["status"]) ||
			goExec.Completeness != asString(pyDoc["completeness"]) || goExec.ErrReason != "io_error" {
			t.Fatalf("error envelope mismatch: go=%+v py=(code=%d, doc=%+v)", goExec, pyCode, pyDoc)
		}
		if !reflect.DeepEqual(goExec.Limitations, asStringSlice(pyDoc["limitations"])) {
			t.Fatalf("limitations mismatch: go=%v py=%v", goExec.Limitations, pyDoc["limitations"])
		}
	})
}
