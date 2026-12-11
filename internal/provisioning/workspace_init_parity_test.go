package provisioning

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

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

func TestInitWorkspaceMatrix(t *testing.T) {
	tmp := t.TempDir()
	customPath := filepath.Join(tmp, "custom-parity.json")
	writeCustomBundleFile(t, customPath, "en-parity-v1")

	cases := []struct {
		name            string
		leaf            string
		bundles         []string
		preDirs         []string
		useDotDot       bool
		wantBundleFiles []string
	}{
		{name: "default_bundles", leaf: "default-ws", wantBundleFiles: []string{"F:bundles/zh-core.json"}},
		{name: "explicit_smoke", leaf: "smoke-ws", bundles: []string{"zh-smoke"}, wantBundleFiles: []string{"F:bundles/zh-smoke.json"}},
		{name: "explicit_context_speed", leaf: "speed-ws", bundles: []string{"zh-context-speed"}, wantBundleFiles: []string{"F:bundles/zh-context-speed.json"}},
		{name: "explicit_multi", leaf: "multi-ws", bundles: []string{"zh-core", "zh-svg-pelican"}, wantBundleFiles: []string{"F:bundles/zh-core.json", "F:bundles/zh-svg-pelican.json"}},
		{name: "custom_plus_builtin", leaf: "custom-ws", bundles: []string{"zh-smoke", customPath}, wantBundleFiles: []string{"F:bundles/zh-smoke.json"}},
		{name: "unicode_out_dir", leaf: "中文 workspace", bundles: []string{"zh-smoke"}, wantBundleFiles: []string{"F:bundles/zh-smoke.json"}},
		{name: "preexisting_managed", leaf: "pre-ws", preDirs: []string{"models", "results"}, wantBundleFiles: []string{"F:bundles/zh-core.json"}},
		{name: "symlink_dotdot", leaf: "dotdot-ws", bundles: []string{"zh-smoke"}, useDotDot: true, wantBundleFiles: []string{"F:bundles/zh-smoke.json"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			goBase := filepath.Join(tmp, "go-"+tc.name)
			_ = os.MkdirAll(goBase, 0o755)
			goOut := filepath.Join(goBase, tc.leaf)

			for _, sub := range tc.preDirs {
				_ = os.MkdirAll(filepath.Join(goOut, sub), 0o755)
			}
			if tc.useDotDot {
				goNested := filepath.Join(goBase, "real", "nested")
				_ = os.MkdirAll(goNested, 0o755)
				goLink := filepath.Join(goBase, "link")
				symlinkOrSkip(t, goNested, goLink)
				goOut = goLink + string(os.PathSeparator) + ".." + string(os.PathSeparator) + tc.leaf
			}

			goDetails, err := InitWorkspace(t.Context(), InitWorkspaceOptions{OutDir: goOut, Bundles: tc.bundles})
			if err != nil {
				t.Fatalf("Go InitWorkspace(%s): %v", tc.name, err)
			}
			resolvedOut, ok := goDetails["out"].(string)
			if !ok || resolvedOut == "" {
				t.Fatalf("%s: missing resolved out in details: %#v", tc.name, goDetails)
			}
			tree := listRelativeTree(t, resolvedOut)
			for _, req := range []string{"F:README.md", "F:preparation.json", "D:bundles", "D:candidates", "D:bound", "D:results", "D:reports"} {
				if !slices.Contains(tree, req) {
					t.Fatalf("%s: missing %s in tree %v", tc.name, req, tree)
				}
			}
			for _, bf := range tc.wantBundleFiles {
				if !slices.Contains(tree, bf) {
					t.Fatalf("%s: missing bundle file %s in tree %v", tc.name, bf, tree)
				}
			}
			prepRaw, err := os.ReadFile(filepath.Join(resolvedOut, "preparation.json"))
			if err != nil {
				t.Fatalf("%s: read preparation.json: %v", tc.name, err)
			}
			prepObj, err := canonicaljson.ParseStrict(prepRaw)
			if err != nil {
				t.Fatalf("%s: parse preparation.json: %v", tc.name, err)
			}
			prepMap := prepObj.(map[string]any)
			if prepMap["kind"] != "community_init.v1" {
				t.Fatalf("%s: unexpected preparation kind %v", tc.name, prepMap["kind"])
			}
			readmeRaw, err := os.ReadFile(filepath.Join(resolvedOut, "README.md"))
			if err != nil || !strings.Contains(string(readmeRaw), "inferyard") {
				t.Fatalf("%s: unexpected README.md err=%v", tc.name, err)
			}
		})
	}
}

func TestSyncWorkspaceBundlePathRestoresBuiltinAndPreparation(t *testing.T) {
	tmp := t.TempDir()
	goWS := filepath.Join(tmp, "go-ws")
	if _, err := InitWorkspace(t.Context(), InitWorkspaceOptions{OutDir: goWS}); err != nil {
		t.Fatal(err)
	}
	downgradeWorkspaceBundle(t, goWS, "zh-core", false)

	goChanged := SyncWorkspaceBundlePath(filepath.Join(goWS, "bundles", "zh-core.json"))
	if !goChanged {
		t.Fatal("expected SyncWorkspaceBundlePath to report changed=true")
	}
	// Second sync is idempotent.
	if SyncWorkspaceBundlePath(filepath.Join(goWS, "bundles", "zh-core.json")) {
		t.Fatal("expected second SyncWorkspaceBundlePath to report changed=false")
	}

	goBundle, err := os.ReadFile(filepath.Join(goWS, "bundles", "zh-core.json"))
	if err != nil {
		t.Fatal(err)
	}
	builtinCore, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(goBundle, builtinCore) {
		t.Fatal("synced zh-core.json bytes do not match builtin bundle")
	}
	goPrepRaw, err := os.ReadFile(filepath.Join(goWS, "preparation.json"))
	if err != nil {
		t.Fatal(err)
	}
	goPrepObj, err := canonicaljson.ParseStrict(goPrepRaw)
	if err != nil {
		t.Fatal(err)
	}
	prepMap := goPrepObj.(map[string]any)
	wantSHA := evidence.SHA256Bytes(builtinCore)
	if prepMap["bundle_sha256"] != wantSHA {
		t.Fatalf("preparation.json bundle_sha256 = %v, want %s", prepMap["bundle_sha256"], wantSHA)
	}
}

func TestExportConfigAssetsContract(t *testing.T) {
	withPlatformHook(t, PlatformPair{System: "Linux", Arch: "x64"})
	tmp := t.TempDir()
	modelPath := filepath.Join(tmp, "models", "parity.gguf")
	const wantTpl = "{% for m in messages %}{{ m.content }}{% endfor %}"
	writeSyntheticGGUF(t, modelPath, map[string]string{"tokenizer.chat_template": wantTpl})
	engDir := filepath.Join(tmp, "engine")
	_ = os.MkdirAll(engDir, 0o755)
	enginePath := filepath.Join(engDir, "llama-server")
	_ = os.WriteFile(enginePath, []byte("engine-binary"), 0o755)
	_ = os.WriteFile(filepath.Join(engDir, "libggml.so"), []byte("ggml-lib"), 0o644)
	_ = os.WriteFile(filepath.Join(engDir, "libllama.so.1"), []byte("llama-lib"), 0o644)

	goOut := filepath.Join(tmp, "go-assets")
	goDetails, err := ExportConfigAssets(t.Context(), ConfigAssetsOptions{
		ModelPath: modelPath, EnginePath: enginePath, OutDir: goOut,
	})
	if err != nil {
		t.Fatalf("Go ExportConfigAssets: %v", err)
	}
	goResOut := goDetails["out"].(string)
	tplRaw, err := os.ReadFile(filepath.Join(goResOut, "chat-template.jinja"))
	if err != nil || string(tplRaw) != wantTpl {
		t.Fatalf("chat-template.jinja = (%q, %v), want %q", string(tplRaw), err, wantTpl)
	}
	for _, name := range []string{"engine-sha256.json", "assets.json"} {
		raw, err := os.ReadFile(filepath.Join(goResOut, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := canonicaljson.ParseStrict(raw); err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
	}
	assetsRaw, _ := os.ReadFile(filepath.Join(goResOut, "assets.json"))
	assetsObj, _ := canonicaljson.ParseStrict(assetsRaw)
	assetsMap := assetsObj.(map[string]any)
	tplMap, _ := assetsMap["template"].(map[string]any)
	if tplMap["sha256"] != evidence.SHA256Bytes([]byte(wantTpl)) {
		t.Fatalf("template.sha256 = %v, want %s", tplMap["sha256"], evidence.SHA256Bytes([]byte(wantTpl)))
	}
}
