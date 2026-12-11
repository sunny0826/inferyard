package reporting

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

type engineV2Fixtures struct {
	EligiblePlan  string
	EligibleBatch string
	BlockedPlan   string
	BlockedBatch  string
}

type engineV2SideMeta struct {
	runtime map[string]any
	exePath string
	exeID   config.FileIdentity
	rtID    config.FileIdentity
}

func buildEngineV2Case(t *testing.T, root, name string, eligible bool) (string, string) {
	t.Helper()
	tmp := filepath.Join(root, name)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	smokeRaw, err := bundles.BundleBytes("zh-smoke")
	if err != nil {
		t.Fatal(err)
	}
	bnd, err := bundles.ValidateBundleBytes(smokeRaw)
	if err != nil {
		t.Fatal(err)
	}
	cases := bnd["cases"].([]any)
	bnd["cases"] = cases[:1]
	firstCase := cases[0].(map[string]any)
	cid := asString(firstCase["case_id"])
	delete(bnd, "review_records")
	cHash, err := bundles.ContentHash(bnd)
	if err != nil {
		t.Fatal(err)
	}
	bnd["review_records"] = []any{
		map[string]any{"reviewer": "fixture", "reviewed_at": "2026-12-08", "content_sha256": cHash, "conclusion": "approved"},
	}
	bndPath := filepath.Join(tmp, "bundle.json")
	writeCanonicalFile(t, bndPath, bnd)

	modelDir := filepath.Join(tmp, "model-dir")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(modelDir, "config.json"), []byte("{}"), 0o600)
	_ = os.WriteFile(filepath.Join(modelDir, "weights.safetensors"), []byte("weights"), 0o600)
	tmplPath := filepath.Join(modelDir, "chat_template.jinja")
	_ = os.WriteFile(tmplPath, []byte("{{ messages }}"), 0o600)
	tmplID, err := config.HashFile(context.Background(), tmplPath, "")
	if err != nil {
		t.Fatal(err)
	}

	sideMeta := map[string]engineV2SideMeta{}
	writeCfg := func(sideName, family string) string {
		rtDir := filepath.Join(tmp, "rt-"+family)
		_ = os.MkdirAll(rtDir, 0o755)
		exePath := filepath.Join(rtDir, "server")
		_ = os.WriteFile(exePath, []byte("exe-"+family), 0o755)
		exeID, err := config.HashFile(context.Background(), exePath, "")
		if err != nil {
			t.Fatal(err)
		}
		cfg, _ := loadValidReportingConfig(t, bndPath, asString(bnd["version"]))
		cfg["definition"] = config.LocalConfigDefinition
		cfg["bundle"] = map[string]any{"path": bndPath, "version": bnd["version"]}
		served := filepath.Base(modelDir)
		var args []string
		if family == "mlx-lm" {
			args = []string{"-m", "mlx_lm.server", "--model", modelDir, "--host", "127.0.0.1", "--port", "8080", "--max-model-len", fmt.Sprint(asMap(cfg["conditions"])["context_size"])}
		} else {
			args = []string{"serve", "--model-dir", modelDir, "--host", "127.0.0.1", "--port", "8080"}
		}
		decl := map[string]any{
			"schema_version": evidence.SchemaVersion, "definition": "local-engine-installation.v1",
			"family": family, "executable": exePath, "working_directory": tmp,
			"runtime_roots": []any{rtDir}, "environment": map[string]any{"PYTHONDONTWRITEBYTECODE": "1"},
		}
		rtDoc := map[string]any{
			"schema_version": evidence.SchemaVersion, "definition": "local-engine-runtime.v1",
			"installation": decl, "python": nil,
			"roots": []any{map[string]any{
				"path":    exePath,
				"entries": []any{map[string]any{"path": filepath.Base(exePath), "sha256": exeID.SHA256, "size": exeID.Size, "symlink": nil}},
			}},
			"unresolved_libraries": []any{},
		}
		rtPath := filepath.Join(tmp, "runtime-"+family+".json")
		writeCanonicalFile(t, rtPath, rtDoc)
		rtID, err := config.HashFile(context.Background(), rtPath, "")
		if err != nil {
			t.Fatal(err)
		}
		cfg["model"] = map[string]any{
			"display_name": "Local model", "repo": "local", "revision": "frozen",
			"kind": "directory", "local_path": modelDir, "packing": "4bit",
			"template_path": tmplPath, "template_sha256": tmplID.SHA256,
		}
		cfg["engine"] = map[string]any{
			"adapter": "local_openai_v1", "family": family, "backend": "metal",
			"installation_path": rtPath, "installation_sha256": rtID.SHA256,
			"startup_args": args, "working_directory": tmp,
			"environment": map[string]any{"PYTHONDONTWRITEBYTECODE": "1"}, "served_model": served,
		}
		cfg["generation"] = map[string]any{"temperature": int64(0), "max_tokens": int64(16)}
		cond := asMap(cfg["conditions"])
		delete(cond, "threads")
		delete(cond, "threads_batch")
		delete(cond, "slots")
		cond["cache_policy"] = "unknown"
		cond["ac_online"] = true
		cond["model_loaded"] = true
		execMap := asMap(cfg["execution"])
		execMap["require_fresh_process"] = true
		execMap["warmup_count"] = int64(0)
		cfg["safety"] = map[string]any{"interval_seconds": 0.5, "check_environment": true}
		sideMeta[family] = engineV2SideMeta{runtime: rtDoc, exePath: exePath, exeID: exeID, rtID: rtID}
		rendered, err := config.RenderTOML(cfg)
		if err != nil {
			t.Fatalf("RenderTOML(%s): %v", sideName, err)
		}
		out := filepath.Join(tmp, sideName+".toml")
		if err := os.WriteFile(out, []byte(rendered), 0o600); err != nil {
			t.Fatal(err)
		}
		return out
	}

	leftCfg := writeCfg("left", "mlx-lm")
	rightCfg := writeCfg("right", "omlx")
	planDir := filepath.Join(tmp, "plan")
	plan, err := config.FreezeComparisonPlan(config.ComparisonPlanOptions{
		LeftConfigs:     []string{leftCfg},
		RightConfigs:    []string{rightCfg},
		Bundles:         []string{bndPath},
		ExperimentID:    "exp-v2-" + name,
		HasExperimentID: true,
		Destination:     planDir,
	})
	if err != nil {
		t.Fatalf("FreezeComparisonPlan: %v", err)
	}
	batch := filepath.Join(tmp, "batch")
	runsDir := filepath.Join(batch, "runs")
	_ = os.MkdirAll(runsDir, 0o755)
	writeCanonicalFile(t, filepath.Join(batch, "batch.json"), map[string]any{
		"schema_version": evidence.SchemaVersion, "plan_sha256": plan["plan_sha256"],
		"diagnostic": false, "tool_source_sha256": strings.Repeat("9", 64),
	})
	emitEngineV2Trials(t, tmp, plan, planDir, runsDir, firstCase, cid, modelDir, tmplID, sideMeta, eligible)
	return filepath.Join(planDir, "plan.json"), batch
}

func buildEngineV2Fixtures(t *testing.T) engineV2Fixtures {
	t.Helper()
	root, err := evidence.ResolvePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ep, eb := buildEngineV2Case(t, root, "eligible", true)
	bp, bb := buildEngineV2Case(t, root, "blocked", false)
	return engineV2Fixtures{
		EligiblePlan:  ep,
		EligibleBatch: eb,
		BlockedPlan:   bp,
		BlockedBatch:  bb,
	}
}
