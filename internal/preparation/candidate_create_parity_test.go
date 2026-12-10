package preparation

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"inferyard/internal/evidence"
)

func TestCandidateCreateParityLocalAllFamiliesAndBatch(t *testing.T) {
	tmp := t.TempDir()
	results := filepath.Join(tmp, "results")
	gguf := candTestGGUFWithTemplate(t, filepath.Join(tmp, "models", "qwen3.gguf"), "Qwen3-Parity", 32768)
	gemmaGGUF := writeTestGGUF(t, filepath.Join(tmp, "models", "gemma4.gguf"), 12,
		ggufKV{"general.name", "Gemma4-Parity"},
		ggufKV{"general.architecture", "gemma4"},
		ggufKV{"gemma4.context_length", uint32(32768)},
		ggufKV{"gemma4.block_count", uint32(8)},
		ggufKV{"tokenizer.chat_template", "{% for m in messages %}{{ m.content }}{% endfor %}"},
	)
	mlxDir := writeTestDirModel(t, filepath.Join(tmp, "models", "mlx-4bit"), map[string]any{
		"model_type": "qwen3", "max_position_embeddings": 32768,
		"quantization": map[string]any{"bits": 4, "group_size": 64},
	}, nil)

	// 1. GGUF llama-cpp single + prompt-cache disabled
	llamaDir := filepath.Join(tmp, "engines", "llama-bin")
	llamaExe := candTestLlamaBin(t, llamaDir)
	llamaInst := writeTestInstallation(t, filepath.Join(llamaDir, "installation.json"), "llama-cpp", llamaExe, llamaDir, []string{llamaDir}, "", nil)
	candCompareCreateParity(t, "local-llama-single", CreateCandidateOptions{
		Installation: llamaInst, Model: gguf, Results: results,
		Bundle: "zh-smoke", Out: filepath.Join(tmp, "out-llama-single"),
		PromptCache: "disabled", Port: IntPtr(48921),
	}, false)

	// 2. GGUF llama-cpp batch (zh-smoke + zh-svg-pelican)
	candCompareCreateParity(t, "local-llama-batch", CreateCandidateOptions{
		Installation: llamaInst, Model: gguf, Results: results,
		Bundles: []string{"zh-smoke", "zh-svg-pelican"},
		Outs:    []string{filepath.Join(tmp, "out-batch-1"), filepath.Join(tmp, "out-batch-2")},
		Port:    IntPtr(48922),
	}, false)

	// 3. Darwin/arm64 directory mlx-lm and omlx
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		mlxVenv := filepath.Join(tmp, "engines", "mlx-venv")
		mlxPy := writeBytes(t, filepath.Join(mlxVenv, "bin", "python3"), []byte("#!/bin/sh\n"), 0o755)
		mlxInst := writeTestInstallation(t, filepath.Join(mlxVenv, "installation.json"), "mlx-lm", mlxPy, mlxVenv, []string{mlxVenv}, "", nil)
		candCompareCreateParity(t, "local-mlx-lm", CreateCandidateOptions{
			Installation: mlxInst, Model: mlxDir, Results: results,
			Bundle: "zh-smoke", Out: filepath.Join(tmp, "out-mlx"),
			MLXStateDir: filepath.Join(tmp, "mlx-state"), Port: IntPtr(48923),
		}, true)

		omlxDir := filepath.Join(tmp, "engines", "omlx-bin")
		omlxExe := writeBytes(t, filepath.Join(omlxDir, "omlx"), []byte("#!/bin/sh\n"), 0o755)
		omlxInst := writeTestInstallation(t, filepath.Join(omlxDir, "installation.json"), "omlx", omlxExe, omlxDir, []string{omlxDir}, "", nil)
		candCompareCreateParity(t, "local-omlx", CreateCandidateOptions{
			Installation: omlxInst, Model: mlxDir, Results: results,
			Bundle: "zh-smoke", Out: filepath.Join(tmp, "out-omlx"),
			Port: IntPtr(48924),
		}, false)
	}

	// 4. PolyStrata direct GGUF + Strata versioned terminal pack
	polyRoot := filepath.Join(tmp, "engines", "polystrata-main")
	polyPy, _, _ := makePolystrataLayout(t, polyRoot, false)
	polyRootReal, _ := evidence.ResolvePathStrict(polyRoot)
	polyInst := writeTestInstallation(
		t, filepath.Join(polyRoot, "installation.json"), "polystrata", polyPy, polyRootReal,
		[]string{filepath.Join(polyRootReal, "terminal", "engine-poly"), filepath.Join(polyRootReal, "terminal", "serve")},
		"", nil,
	)
	candCompareCreateParity(t, "local-polystrata", CreateCandidateOptions{
		Installation: polyInst, Model: gemmaGGUF, Results: results,
		Bundle: "zh-smoke", Out: filepath.Join(tmp, "out-poly"),
		Port: IntPtr(48925),
	}, false)

	strataRoot := filepath.Join(tmp, "engines", "strata-v0.2.26")
	strataPy, strataExe, termDir := makeStrataVersionedLayout(t, strataRoot)
	strataRootReal, _ := evidence.ResolvePathStrict(strataRoot)
	strataExeReal, _ := evidence.ResolvePathStrict(strataExe)
	termDirReal, _ := evidence.ResolvePathStrict(termDir)
	strataInst := writeTestInstallation(
		t, filepath.Join(strataRoot, "installation.json"), "strata", strataPy, strataRootReal,
		[]string{filepath.Join(strataRootReal, "terminal", "engine"), filepath.Join(termDirReal, "serve")},
		"", nil,
	)
	packDir := filepath.Join(tmp, "models", "strata-pack")
	writeJSONFixture(t, filepath.Join(packDir, "config.json"), map[string]any{"max_position_embeddings": 16384})
	writeJSONFixture(t, filepath.Join(packDir, "tokenizer_config.json"), map[string]any{"chat_template": "ok"})
	strataCfg := writeJSONFixture(t, filepath.Join(packDir, "strata-pack.json"), map[string]any{
		"exe": strataExeReal, "cwd": strataRootReal, "model_name": "Strata-Parity",
		"args": []string{"--pack", packDir, "--max-context", "8192"},
	})
	candCompareCreateParity(t, "local-strata", CreateCandidateOptions{
		Installation: strataInst, Model: strataCfg, Results: results,
		Bundle: "zh-smoke", Out: filepath.Join(tmp, "out-strata"),
		Port: IntPtr(48926),
	}, false)
}

func TestCandidateCreateParityLiveAdoptionAndCommunityContextSpeed(t *testing.T) {
	tmp := t.TempDir()
	results := filepath.Join(tmp, "results")
	gguf := candTestGGUFWithTemplate(t, filepath.Join(tmp, "models", "qwen3-128k.gguf"), "Qwen3-CS", 131072)
	ggufReal, _ := evidence.ResolvePathStrict(gguf)

	// 1. Live --service-pid adoption parity against a real running OS process.
	pyExe, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found for live process adoption parity")
	}
	pyResolved, _ := evidence.ResolvePathStrict(pyExe)
	pyParent := filepath.Dir(pyResolved)
	sleepScript := writeBytes(t, filepath.Join(tmp, "sleep_srv.py"), []byte("import time\ntime.sleep(60)\n"), 0o644)
	srvCWD := filepath.Join(tmp, "live-cwd")
	_ = os.MkdirAll(srvCWD, 0o755)
	cmd := exec.Command(pyResolved, sleepScript, "-m", ggufReal, "-ngl", "0", "-c", "4096", "--alias", "adopted-parity", "--host", "127.0.0.1", "--port", "48927")
	cmd.Dir = srvCWD
	if err := cmd.Start(); err != nil {
		t.Fatalf("start live child: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	time.Sleep(150 * time.Millisecond)

	liveInst := writeTestInstallation(t, filepath.Join(tmp, "live-inst.json"), "llama-cpp", pyResolved, pyParent, []string{pyParent}, "", nil)
	pid := cmd.Process.Pid
	candCompareCreateParity(t, "local-live-adopt", CreateCandidateOptions{
		Installation: liveInst, Model: gguf, Results: results,
		Bundle: "zh-smoke", Out: filepath.Join(tmp, "out-live-adopt"),
		ServicePID: &pid, Port: IntPtr(48927),
	}, false)

	// 2. Community context-speed parity on Darwin arm64.
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		llamaExe := candTestLlamaBin(t, filepath.Join(tmp, "engines", "comm-llama"))
		candCompareCreateParity(t, "community-context-speed", CreateCandidateOptions{
			Profile: "context-speed", ContextSize: IntPtr(65536),
			Model: gguf, Engine: llamaExe, Bundle: "zh-context-speed",
			Results: results, Out: filepath.Join(tmp, "out-comm-cs"),
			Port: IntPtr(48928),
		}, false)
	}
}
