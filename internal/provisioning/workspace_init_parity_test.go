package provisioning

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runPythonHelper(t *testing.T, script string, args ...string) ([]byte, []byte, error) {
	t.Helper()
	root := repoRootDir(t)
	cliDir := filepath.Join(root, "cli")
	var pyBin string
	for _, cand := range []string{
		filepath.Join(cliDir, ".venv", "bin", "python"),
		filepath.Join(cliDir, ".venv", "Scripts", "python.exe"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			pyBin = cand
			break
		}
	}
	var cmd *exec.Cmd
	if pyBin != "" {
		cmd = exec.Command(pyBin, append([]string{"-B", "-c", script}, args...)...)
	} else {
		cmd = exec.Command("uv", append([]string{"run", "--project", cliDir, "--frozen", "python", "-B", "-c", script}, args...)...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"), "INFERYARD_NO_DAEMON=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func mustRunPythonHelper(t *testing.T, script string, args ...string) []byte {
	t.Helper()
	out, stderr, err := runPythonHelper(t, script, args...)
	if err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, string(out), string(stderr))
	}
	return out
}

const pyInitParityScript = `
import io, json, sys
from contextlib import redirect_stdout
from inferyard.cli import main

argv = ["init", "--out", sys.argv[1]]
for b in sys.argv[2:]:
    argv += ["--bundle", b]
buf = io.StringIO()
with redirect_stdout(buf):
    code = main(argv)
if code != 0:
    sys.stderr.write(buf.getvalue())
    sys.exit(code)
sys.stdout.write(buf.getvalue())
`

func listRelativeTree(t *testing.T, root string) []string {
	t.Helper()
	var items []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, rErr := filepath.Rel(root, p)
		if rErr != nil {
			return rErr
		}
		kind := "F:"
		if d.IsDir() {
			kind = "D:"
		}
		items = append(items, kind+filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	slices.Sort(items)
	return items
}

func normalizeRootText(raw []byte, oldRoot, placeholder string) []byte {
	return bytes.ReplaceAll(raw, []byte(oldRoot), []byte(placeholder))
}

func assertInitTreeParity(t *testing.T, label, goOut, pyOut string, goDetails map[string]any, pyStdout []byte) {
	t.Helper()
	parsed, err := canonicaljson.ParseStrict(pyStdout)
	if err != nil {
		t.Fatalf("%s: parse python stdout: %v\n%s", label, err, string(pyStdout))
	}
	pyEnvelope, _ := parsed.(map[string]any)
	pyDetails, ok := pyEnvelope["details"].(map[string]any)
	if !ok {
		t.Fatalf("%s: missing python details: %#v", label, pyEnvelope)
	}
	goResolvedOut := goDetails["out"].(string)
	pyResolvedOut := pyDetails["out"].(string)

	// 1. Canonical JSON parity of returned details after root path normalization.
	goCanon, err := canonicaljson.MarshalCompact(goDetails)
	if err != nil {
		t.Fatalf("%s: marshal go details: %v", label, err)
	}
	pyCanon, err := canonicaljson.MarshalCompact(pyDetails)
	if err != nil {
		t.Fatalf("%s: marshal py details: %v", label, err)
	}
	goNorm := normalizeRootText(goCanon, goResolvedOut, "{{OUT}}")
	pyNorm := normalizeRootText(pyCanon, pyResolvedOut, "{{OUT}}")
	if !bytes.Equal(goNorm, pyNorm) {
		t.Fatalf("%s: details mismatch\nGO: %s\nPY: %s", label, string(goNorm), string(pyNorm))
	}

	// 2. Exact directory & file tree parity.
	goTree := listRelativeTree(t, goResolvedOut)
	pyTree := listRelativeTree(t, pyResolvedOut)
	if !slices.Equal(goTree, pyTree) {
		t.Fatalf("%s: file tree mismatch\nGO: %v\nPY: %v", label, goTree, pyTree)
	}

	// 3. Byte-for-byte parity for every file (normalizing workspace root path in README.md and preparation.json).
	for _, entry := range goTree {
		if !strings.HasPrefix(entry, "F:") {
			continue
		}
		rel := strings.TrimPrefix(entry, "F:")
		goRaw, err := os.ReadFile(filepath.Join(goResolvedOut, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("%s: read go %s: %v", label, rel, err)
		}
		pyRaw, err := os.ReadFile(filepath.Join(pyResolvedOut, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("%s: read py %s: %v", label, rel, err)
		}
		if rel == "README.md" || rel == "preparation.json" {
			goRaw = normalizeRootText(goRaw, goResolvedOut, "{{OUT}}")
			pyRaw = normalizeRootText(pyRaw, pyResolvedOut, "{{OUT}}")
		}
		if !bytes.Equal(goRaw, pyRaw) {
			t.Fatalf("%s: file %s byte mismatch (go %d vs py %d bytes)\n--- GO ---\n%s\n--- PY ---\n%s",
				label, rel, len(goRaw), len(pyRaw), string(goRaw), string(pyRaw))
		}
	}
}

func TestInitWorkspaceParityWithPython(t *testing.T) {
	tmp := t.TempDir()
	customPath := filepath.Join(tmp, "custom-parity.json")
	writeCustomBundleFile(t, customPath, "en-parity-v1")

	cases := []struct {
		name      string
		leaf      string
		bundles   []string
		preDirs   []string
		useDotDot bool
	}{
		{name: "default_bundles", leaf: "default-ws"},
		{name: "explicit_smoke", leaf: "smoke-ws", bundles: []string{"zh-smoke"}},
		{name: "explicit_context_speed", leaf: "speed-ws", bundles: []string{"zh-context-speed"}},
		{name: "explicit_multi", leaf: "multi-ws", bundles: []string{"zh-core", "zh-svg-pelican"}},
		{name: "custom_plus_builtin", leaf: "custom-ws", bundles: []string{"zh-smoke", customPath}},
		{name: "unicode_out_dir", leaf: "中文 workspace", bundles: []string{"zh-smoke"}},
		{name: "preexisting_managed", leaf: "pre-ws", preDirs: []string{"models", "results"}},
		{name: "symlink_dotdot", leaf: "dotdot-ws", bundles: []string{"zh-smoke"}, useDotDot: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goBase := filepath.Join(tmp, "go-"+tc.name)
			pyBase := filepath.Join(tmp, "py-"+tc.name)
			_ = os.MkdirAll(goBase, 0o755)
			_ = os.MkdirAll(pyBase, 0o755)
			goOut := filepath.Join(goBase, tc.leaf)
			pyOut := filepath.Join(pyBase, tc.leaf)

			for _, sub := range tc.preDirs {
				_ = os.MkdirAll(filepath.Join(goOut, sub), 0o755)
				_ = os.MkdirAll(filepath.Join(pyOut, sub), 0o755)
			}
			if tc.useDotDot {
				goNested := filepath.Join(goBase, "real", "nested")
				pyNested := filepath.Join(pyBase, "real", "nested")
				_ = os.MkdirAll(goNested, 0o755)
				_ = os.MkdirAll(pyNested, 0o755)
				goLink := filepath.Join(goBase, "link")
				pyLink := filepath.Join(pyBase, "link")
				symlinkOrSkip(t, goNested, goLink)
				symlinkOrSkip(t, pyNested, pyLink)
				goOut = goLink + string(os.PathSeparator) + ".." + string(os.PathSeparator) + tc.leaf
				pyOut = pyLink + string(os.PathSeparator) + ".." + string(os.PathSeparator) + tc.leaf
			}

			goDetails, err := InitWorkspace(t.Context(), InitWorkspaceOptions{OutDir: goOut, Bundles: tc.bundles})
			if err != nil {
				t.Fatalf("Go InitWorkspace(%s): %v", tc.name, err)
			}
			pyArgs := append([]string{pyOut}, tc.bundles...)
			pyStdout := mustRunPythonHelper(t, pyInitParityScript, pyArgs...)
			assertInitTreeParity(t, tc.name, goOut, pyOut, goDetails, pyStdout)
		})
	}
}

const pySyncParityScript = `
import json, sys
from pathlib import Path
from inferyard.config.community_workspace import sync_workspace_bundles, sync_workspace_bundle_path

mode, target = sys.argv[1], Path(sys.argv[2])
changed = sync_workspace_bundles(target) if mode == "ws" else sync_workspace_bundle_path(target)
print(json.dumps({"changed": changed}))
`

func TestSyncWorkspaceParityWithPython(t *testing.T) {
	tmp := t.TempDir()
	goWS, pyWS := filepath.Join(tmp, "go-ws"), filepath.Join(tmp, "py-ws")
	if _, err := InitWorkspace(t.Context(), InitWorkspaceOptions{OutDir: goWS}); err != nil {
		t.Fatal(err)
	}
	mustRunPythonHelper(t, pyInitParityScript, pyWS)

	downgradeWorkspaceBundle(t, goWS, "zh-core", false)
	downgradeWorkspaceBundle(t, pyWS, "zh-core", false)

	goChanged := SyncWorkspaceBundlePath(filepath.Join(goWS, "bundles", "zh-core.json"))
	pyOut := mustRunPythonHelper(t, pySyncParityScript, "path", filepath.Join(pyWS, "bundles", "zh-core.json"))
	var pyRes struct{ Changed bool }
	if err := json.Unmarshal(pyOut, &pyRes); err != nil {
		t.Fatal(err)
	}
	if goChanged != pyRes.Changed || !goChanged {
		t.Fatalf("sync changed mismatch: go=%v py=%v", goChanged, pyRes.Changed)
	}
	goBundle, _ := os.ReadFile(filepath.Join(goWS, "bundles", "zh-core.json"))
	pyBundle, _ := os.ReadFile(filepath.Join(pyWS, "bundles", "zh-core.json"))
	if !bytes.Equal(goBundle, pyBundle) {
		t.Fatal("synced zh-core.json bytes differ between Go and Python")
	}
	goPrepRaw, _ := os.ReadFile(filepath.Join(goWS, "preparation.json"))
	pyPrepRaw, _ := os.ReadFile(filepath.Join(pyWS, "preparation.json"))
	goPrepObj, err := canonicaljson.ParseStrict(goPrepRaw)
	if err != nil {
		t.Fatal(err)
	}
	pyPrepObj, err := canonicaljson.ParseStrict(pyPrepRaw)
	if err != nil {
		t.Fatal(err)
	}
	goPrepCanon, _ := canonicaljson.MarshalCompact(goPrepObj)
	pyPrepCanon, _ := canonicaljson.MarshalCompact(pyPrepObj)
	goNorm := normalizeRootText(goPrepCanon, goWS, "{{WS}}")
	pyNorm := normalizeRootText(pyPrepCanon, pyWS, "{{WS}}")
	if !bytes.Equal(goNorm, pyNorm) {
		// Resolve symlinks on tmpdir (e.g. /var -> /private/var on macOS).
		goResolved, _ := filepath.EvalSymlinks(goWS)
		pyResolved, _ := filepath.EvalSymlinks(pyWS)
		goNorm = normalizeRootText(goPrepCanon, goResolved, "{{WS}}")
		pyNorm = normalizeRootText(pyPrepCanon, pyResolved, "{{WS}}")
		if !bytes.Equal(goNorm, pyNorm) {
			t.Fatalf("synced preparation.json mismatch\nGO: %s\nPY: %s", string(goNorm), string(pyNorm))
		}
	}
}

const pyConfigAssetsParityScript = `
import json, platform, sys
from pathlib import Path
from types import SimpleNamespace
from inferyard.config.community_workspace import prepare_assets

platform.system = lambda: "Linux"
platform.machine = lambda: "x86_64"
req = SimpleNamespace(model_path=Path(sys.argv[1]), engine_path=Path(sys.argv[2]), out=Path(sys.argv[3]))
details = prepare_assets(req)
print(json.dumps(details, ensure_ascii=False))
`

func TestExportConfigAssetsParityWithPython(t *testing.T) {
	withPlatformHook(t, PlatformPair{System: "Linux", Arch: "x64"})
	tmp := t.TempDir()
	modelPath := filepath.Join(tmp, "models", "parity.gguf")
	writeSyntheticGGUF(t, modelPath, map[string]string{"tokenizer.chat_template": "{% for m in messages %}{{ m.content }}{% endfor %}"})
	engDir := filepath.Join(tmp, "engine")
	_ = os.MkdirAll(engDir, 0o755)
	enginePath := filepath.Join(engDir, "llama-server")
	_ = os.WriteFile(enginePath, []byte("engine-binary"), 0o755)
	_ = os.WriteFile(filepath.Join(engDir, "libggml.so"), []byte("ggml-lib"), 0o644)
	_ = os.WriteFile(filepath.Join(engDir, "libllama.so.1"), []byte("llama-lib"), 0o644)

	goOut, pyOut := filepath.Join(tmp, "go-assets"), filepath.Join(tmp, "py-assets")
	goDetails, err := ExportConfigAssets(t.Context(), ConfigAssetsOptions{
		ModelPath: modelPath, EnginePath: enginePath, OutDir: goOut,
	})
	if err != nil {
		t.Fatalf("Go ExportConfigAssets: %v", err)
	}
	pyStdout := mustRunPythonHelper(t, pyConfigAssetsParityScript, modelPath, enginePath, pyOut)
	parsed, err := canonicaljson.ParseStrict(pyStdout)
	if err != nil {
		t.Fatalf("parse python details: %v", err)
	}
	pyDetails := parsed.(map[string]any)

	goResOut, pyResOut := goDetails["out"].(string), pyDetails["out"].(string)
	goCanon, _ := canonicaljson.MarshalCompact(goDetails)
	pyCanon, _ := canonicaljson.MarshalCompact(pyDetails)
	if !bytes.Equal(normalizeRootText(goCanon, goResOut, "{{OUT}}"), normalizeRootText(pyCanon, pyResOut, "{{OUT}}")) {
		t.Fatalf("config assets details mismatch\nGO: %s\nPY: %s", string(goCanon), string(pyCanon))
	}
	for _, name := range []string{"chat-template.jinja", "engine-sha256.json", "assets.json"} {
		goRaw, err := os.ReadFile(filepath.Join(goResOut, name))
		if err != nil {
			t.Fatalf("read go %s: %v", name, err)
		}
		pyRaw, err := os.ReadFile(filepath.Join(pyResOut, name))
		if err != nil {
			t.Fatalf("read py %s: %v", name, err)
		}
		if !bytes.Equal(normalizeRootText(goRaw, goResOut, "{{OUT}}"), normalizeRootText(pyRaw, pyResOut, "{{OUT}}")) {
			t.Fatalf("config assets %s byte mismatch\n--- GO ---\n%s\n--- PY ---\n%s", name, string(goRaw), string(pyRaw))
		}
	}
}
