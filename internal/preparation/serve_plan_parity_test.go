package preparation

import (
	"bytes"
	"context"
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

func runPythonParity(t *testing.T, script string, envOverrides map[string]string, args ...string) []byte {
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
		cmd = exec.Command(pyExe, append([]string{"-B", "-c", script}, args...)...)
	} else if uvPath, err := exec.LookPath("uv"); err == nil {
		cmd = exec.Command(uvPath, append([]string{"run", "--frozen", "--project", cliDir, "python", "-B", "-c", script}, args...)...)
	} else {
		t.Skip("neither cli/.venv nor uv available for Python parity check")
	}
	cmd.Dir = root
	env := make([]string, 0, len(os.Environ())+len(envOverrides)+1)
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, overridden := envOverrides[k]; overridden {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "PYTHONPATH="+filepath.Join(cliDir, "src"))
	for k, v := range envOverrides {
		if v != "" {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python parity helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

func assertCanonicalParity(t *testing.T, label string, goVal any, pyBytes []byte) {
	t.Helper()
	goBytes, err := canonicaljson.MarshalCompact(goVal)
	if err != nil {
		t.Fatalf("%s: marshal go: %v", label, err)
	}
	if bytes.Equal(goBytes, pyBytes) {
		return
	}
	var gp, pp bytes.Buffer
	_ = json.Indent(&gp, goBytes, "", "  ")
	_ = json.Indent(&pp, pyBytes, "", "  ")
	t.Fatalf("%s: canonical JSON mismatch\n--- GO ---\n%s\n--- PY ---\n%s", label, gp.String(), pp.String())
}

const pyServePrepareScript = `
import json, sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.config import serve_plan
from inferyard.contracts.validation import json_bytes

payload = json.loads(sys.argv[1])
req = SimpleNamespace(
    model_path=Path(payload["model_path"]),
    context_size=payload["context_size"],
    port=payload["port"],
    out=Path(payload["out"]),
    installation=Path(payload["installation"]) if payload.get("installation") else None,
    engine_path=Path(payload["engine_path"]) if payload.get("engine_path") else None,
    runtime_receipt=Path(payload["runtime_receipt"]) if payload.get("runtime_receipt") else None,
)
res = serve_plan.prepare(req)
sys.stdout.buffer.write(json_bytes(res))
`

func compareServePrepareParity(t *testing.T, label string, opts ServePrepareOptions, extraEnv map[string]string) {
	t.Helper()
	outDir := opts.OutDir
	goRes, err := PrepareServePlan(context.Background(), opts)
	if err != nil {
		t.Fatalf("%s: Go PrepareServePlan failed: %v", label, err)
	}
	var goDerivedName string
	var goDerivedDoc map[string]any
	if entries, err := os.ReadDir(outDir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "strata-serve-") && strings.HasSuffix(e.Name(), ".json") {
				goDerivedName = e.Name()
				raw, _ := os.ReadFile(filepath.Join(outDir, e.Name()))
				if parsed, pErr := canonicaljson.ParseStrict(raw); pErr == nil {
					goDerivedDoc, _ = parsed.(map[string]any)
				}
			}
		}
	}
	if err := os.RemoveAll(outDir); err != nil {
		t.Fatalf("%s: cleanup outDir: %v", label, err)
	}

	reqMap := map[string]any{
		"model_path":      opts.ModelPath,
		"context_size":    opts.ContextSize,
		"port":            opts.Port,
		"out":             outDir,
		"installation":    opts.InstallationPath,
		"engine_path":     opts.EnginePath,
		"runtime_receipt": opts.RuntimeReceiptPath,
	}
	reqBytes, _ := json.Marshal(reqMap)
	pyOut := runPythonParity(t, pyServePrepareScript, extraEnv, string(reqBytes))
	assertCanonicalParity(t, label, goRes, pyOut)

	if goDerivedName != "" {
		pyDerivedPath := filepath.Join(outDir, goDerivedName)
		rawPy, err := os.ReadFile(pyDerivedPath)
		if err != nil {
			t.Fatalf("%s: expected identical derived config %s from Python: %v", label, goDerivedName, err)
		}
		parsedPy, err := canonicaljson.ParseStrict(rawPy)
		if err != nil {
			t.Fatalf("%s: parse py derived: %v", label, err)
		}
		pyDerivedCanon, _ := canonicaljson.MarshalCompact(parsedPy)
		assertCanonicalParity(t, label+" (derived config)", goDerivedDoc, pyDerivedCanon)
	}
}

func TestParityServePlanAllFamilies(t *testing.T) {
	tmp := t.TempDir()
	emptyHome := filepath.Join(tmp, "empty-home")
	_ = os.MkdirAll(emptyHome, 0o755)
	t.Setenv("HOME", emptyHome)
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("HF_HOME", "")
	envOverride := map[string]string{"HOME": emptyHome, "HF_HUB_CACHE": "", "HF_HOME": ""}

	gguf := writeTestGGUF(t, filepath.Join(tmp, "models", "qwen3.gguf"), 12,
		ggufKV{"general.name", "Qwen3-Parity"},
		ggufKV{"general.architecture", "qwen3"},
		ggufKV{"qwen3.context_length", uint32(16384)},
		ggufKV{"qwen3.block_count", uint32(8)},
	)
	gemmaGGUF := writeTestGGUF(t, filepath.Join(tmp, "models", "gemma4.gguf"), 12,
		ggufKV{"general.name", "Gemma4-Parity"},
		ggufKV{"general.architecture", "gemma4"},
		ggufKV{"gemma4.context_length", uint32(16384)},
		ggufKV{"gemma4.block_count", uint32(8)},
	)
	nfMTP := writeTestNinfer(t, filepath.Join(tmp, "models", "qwen.ninfer"), "Qwen-Ninfer", 16384, true)
	mlxDir := writeTestDirModel(t, filepath.Join(tmp, "models", "mlx-4bit"), map[string]any{
		"model_type": "qwen3", "max_position_embeddings": 32768,
		"quantization": map[string]any{"bits": 4, "group_size": 64},
	}, nil)
	hfDir := writeTestDirModel(t, filepath.Join(tmp, "models", "hf-bf16"), map[string]any{
		"model_type": "qwen3", "max_position_embeddings": 32768,
	}, nil)

	// Community GGUF, NInfer, and Windows Runtime Receipt
	llamaDir := filepath.Join(tmp, "engines", "llama-bin")
	llamaExe := writeBytes(t, filepath.Join(llamaDir, "llama-server"), []byte("bin"), 0o755)
	if runtime.GOOS == "darwin" {
		writeBytes(t, filepath.Join(llamaDir, "libggml-base.dylib"), []byte("d"), 0o644)
		writeBytes(t, filepath.Join(llamaDir, "libggml-metal.dylib"), []byte("d"), 0o644)
	}
	compareServePrepareParity(t, "community-gguf", ServePrepareOptions{
		ModelPath: gguf, EnginePath: llamaExe, ContextSize: 4096, Port: IntPtr(48901),
		OutDir: filepath.Join(tmp, "out-comm-gguf"),
	}, envOverride)

	ninferExe := writeBytes(t, filepath.Join(tmp, "engines", "ninfer", "ninfer-serve"), []byte("bin"), 0o755)
	compareServePrepareParity(t, "community-ninfer", ServePrepareOptions{
		ModelPath: nfMTP, EnginePath: ninferExe, ContextSize: 4096, Port: IntPtr(48902),
		OutDir: filepath.Join(tmp, "out-comm-ninfer"),
	}, envOverride)

	recPath := makeTestRuntimeReceipt(t, filepath.Join(tmp, "engines", "win-receipt"), "prism-b10743-adfffbe-win-cpu-x64")
	compareServePrepareParity(t, "community-receipt", ServePrepareOptions{
		ModelPath: gguf, RuntimeReceiptPath: recPath, ContextSize: 4096, Port: IntPtr(48903),
		OutDir: filepath.Join(tmp, "out-comm-receipt"),
	}, envOverride)

	// Local llama-cpp, ninfer, mlx-lm, omlx, vllm
	llamaInst := writeTestInstallation(t, filepath.Join(llamaDir, "installation.json"), "llama-cpp", llamaExe, llamaDir, []string{llamaDir}, "", nil)
	compareServePrepareParity(t, "local-llama-cpp", ServePrepareOptions{
		ModelPath: gguf, InstallationPath: llamaInst, ContextSize: 4096, Port: IntPtr(48904),
		OutDir: filepath.Join(tmp, "out-local-llama"),
	}, envOverride)

	ninferDir := filepath.Dir(ninferExe)
	ninferInst := writeTestInstallation(t, filepath.Join(ninferDir, "installation.json"), "ninfer", ninferExe, ninferDir, []string{ninferDir}, "", nil)
	compareServePrepareParity(t, "local-ninfer", ServePrepareOptions{
		ModelPath: nfMTP, InstallationPath: ninferInst, ContextSize: 4096, Port: IntPtr(48905),
		OutDir: filepath.Join(tmp, "out-local-ninfer"),
	}, envOverride)

	mlxVenv := filepath.Join(tmp, "engines", "mlx-venv")
	mlxPy := writeBytes(t, filepath.Join(mlxVenv, "bin", "python3"), []byte("py"), 0o755)
	mlxInst := writeTestInstallation(t, filepath.Join(mlxVenv, "installation.json"), "mlx-lm", mlxPy, mlxVenv, []string{mlxVenv}, "", nil)
	compareServePrepareParity(t, "local-mlx-lm", ServePrepareOptions{
		ModelPath: mlxDir, InstallationPath: mlxInst, ContextSize: 4096, Port: IntPtr(48906),
		OutDir: filepath.Join(tmp, "out-local-mlx"),
	}, envOverride)

	omlxDir := filepath.Join(tmp, "engines", "omlx-bin")
	omlxExe := writeBytes(t, filepath.Join(omlxDir, "omlx"), []byte("bin"), 0o755)
	omlxInst := writeTestInstallation(t, filepath.Join(omlxDir, "installation.json"), "omlx", omlxExe, omlxDir, []string{omlxDir}, "", nil)
	compareServePrepareParity(t, "local-omlx", ServePrepareOptions{
		ModelPath: mlxDir, InstallationPath: omlxInst, ContextSize: 4096, Port: IntPtr(48907),
		OutDir: filepath.Join(tmp, "out-local-omlx"),
	}, envOverride)

	vllmVenv := filepath.Join(tmp, "engines", "vllm-venv")
	vllmPy := writeBytes(t, filepath.Join(vllmVenv, "bin", "python3"), []byte("py"), 0o755)
	vllmSite := filepath.Join(vllmVenv, "lib", "python3.12", "site-packages")
	writeBytes(t, filepath.Join(vllmSite, "vllm", "__init__.py"), []byte(""), 0o644)
	_ = os.MkdirAll(filepath.Join(vllmSite, "vllm_metal-0.31.0.dist-info"), 0o755)
	vllmInst := writeTestInstallation(t, filepath.Join(vllmVenv, "installation.json"), "vllm", vllmPy, vllmVenv, []string{vllmVenv}, "", nil)
	vllmModel := hfDir
	if runtime.GOOS == "darwin" {
		vllmModel = mlxDir
	}
	compareServePrepareParity(t, "local-vllm", ServePrepareOptions{
		ModelPath: vllmModel, InstallationPath: vllmInst, ContextSize: 4096, Port: IntPtr(48908),
		OutDir: filepath.Join(tmp, "out-local-vllm"),
	}, envOverride)

	// Local polystrata (direct GGUF) and strata (versioned terminal + pack)
	polyRoot := filepath.Join(tmp, "engines", "polystrata-main")
	polyPy, _, _ := makePolystrataLayout(t, polyRoot, true)
	polyRootReal, _ := evidence.ResolvePathStrict(polyRoot)
	polyInst := writeTestInstallation(
		t, filepath.Join(polyRoot, "installation.json"), "polystrata", polyPy, polyRootReal,
		[]string{filepath.Join(polyRootReal, "terminal", "engine-poly"), filepath.Join(polyRootReal, "terminal", "serve")},
		"", nil,
	)
	compareServePrepareParity(t, "local-polystrata", ServePrepareOptions{
		ModelPath: gemmaGGUF, InstallationPath: polyInst, ContextSize: 4096, Port: IntPtr(48909),
		OutDir: filepath.Join(tmp, "out-local-poly"),
	}, envOverride)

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
	compareServePrepareParity(t, "local-strata", ServePrepareOptions{
		ModelPath: strataCfg, InstallationPath: strataInst, ContextSize: 4096, Port: IntPtr(48910),
		OutDir: filepath.Join(tmp, "out-local-strata"),
	}, envOverride)
}
