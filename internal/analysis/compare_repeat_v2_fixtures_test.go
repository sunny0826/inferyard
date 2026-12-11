package analysis

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/scoring"
)

type v2SideMeta struct {
	runtime map[string]any
	exePath string
	exeID   config.FileIdentity
	rtID    config.FileIdentity
}

func buildV2BatchFixture(t *testing.T, eligible bool) (string, string) {
	t.Helper()
	tmp, err := evidence.ResolvePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	smokeRaw, err := bundles.BundleBytes("zh-smoke")
	if err != nil {
		t.Fatal(err)
	}
	bundleDoc, err := bundles.ValidateBundleBytes(smokeRaw)
	if err != nil {
		t.Fatal(err)
	}
	cases := bundleDoc["cases"].([]any)
	bundleDoc["cases"] = cases[:1]
	firstCase := cases[0].(map[string]any)
	cid := firstCase["case_id"].(string)
	delete(bundleDoc, "review_records")
	cHash, err := bundles.ContentHash(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundleDoc["review_records"] = []any{
		map[string]any{"reviewer": "fixture", "reviewed_at": "2026-12-08", "content_sha256": cHash, "conclusion": "approved"},
	}
	bundleBytes, err := canonicaljson.MarshalCompact(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(tmp, "bundle.json")
	if err := os.WriteFile(bundlePath, bundleBytes, 0o600); err != nil {
		t.Fatal(err)
	}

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

	sideMeta := map[string]v2SideMeta{}
	writeCfg := func(name, family string) string {
		rtDir := filepath.Join(tmp, "rt-"+family)
		_ = os.MkdirAll(rtDir, 0o755)
		exePath := filepath.Join(rtDir, "server")
		_ = os.WriteFile(exePath, []byte("exe-"+family), 0o755)
		exeID, err := config.HashFile(context.Background(), exePath, "")
		if err != nil {
			t.Fatal(err)
		}
		cfg := loadValidAnalysisConfig(t, bundlePath, bundleDoc["version"].(string))
		cfg["definition"] = config.LocalConfigDefinition
		cfg["bundle"] = map[string]any{"path": bundlePath, "version": bundleDoc["version"]}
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
		rtBytes, _ := canonicaljson.MarshalCompact(rtDoc)
		rtPath := filepath.Join(tmp, "runtime-"+family+".json")
		_ = os.WriteFile(rtPath, rtBytes, 0o600)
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
		sideMeta[family] = v2SideMeta{runtime: rtDoc, exePath: exePath, exeID: exeID, rtID: rtID}
		rendered, err := config.RenderTOML(cfg)
		if err != nil {
			t.Fatalf("RenderTOML(%s): %v", name, err)
		}
		out := filepath.Join(tmp, name+".toml")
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
		Bundles:         []string{bundlePath},
		ExperimentID:    "exp-v2-test",
		HasExperimentID: true,
		Destination:     planDir,
	})
	if err != nil {
		t.Fatalf("FreezeComparisonPlan: %v", err)
	}
	batch := filepath.Join(tmp, "batch")
	runsDir := filepath.Join(batch, "runs")
	_ = os.MkdirAll(runsDir, 0o755)
	batchMetaBytes, _ := canonicaljson.MarshalCompact(map[string]any{
		"schema_version": evidence.SchemaVersion, "plan_sha256": plan["plan_sha256"],
		"diagnostic": false, "tool_source_sha256": strings.Repeat("9", 64),
	})
	_ = os.WriteFile(filepath.Join(batch, "batch.json"), batchMetaBytes, 0o600)

	planPath := filepath.Join(planDir, "plan.json")
	frozen, err := config.ReadFrozenPlan(planPath)
	if err != nil {
		t.Fatalf("ReadFrozenPlan: %v", err)
	}
	if _, err := os.Stat(modelDir); err != nil {
		t.Fatal(err)
	}
	var devID, inoID int64
	if dev, ino, ok := platforms.FileDeviceInode(modelDir); ok {
		devID, inoID = int64(dev), int64(ino)
	}

	allTrials := asMapSlice(plan["trials"])
	trialsToWrite := allTrials
	if !eligible && len(allTrials) > 4 {
		trialsToWrite = allTrials[:4]
	}
	var prevRunID any
	expMap := asMap(plan["experiment"])
	for idx, trial := range trialsToWrite {
		wid := asString(trial["workload_id"])
		tid := asString(trial["trial_id"])
		rid := fmt.Sprintf("run-%02d", idx+1)
		lc := frozen.Workloads[wid]
		cfg := cloneAnyTest(lc.Config).(map[string]any)
		bnd := cloneAnyTest(lc.Bundle).(map[string]any)
		eng := asMap(cfg["engine"])
		family := asString(eng["family"])
		served := asString(eng["served_model"])
		meta := sideMeta[family]
		pid, ticks := int64(5000+idx), int64(9000+idx)

		rawArgvParts := []string{meta.exePath}
		for _, a := range asStringSlice(eng["startup_args"]) {
			rawArgvParts = append(rawArgvParts, a)
		}
		argvHash := sha256.Sum256([]byte(strings.Join(rawArgvParts, "\x00") + "\x00"))
		cwdHash := sha256.Sum256([]byte(tmp))
		epMap := asMap(cfg["endpoint"])
		svc := map[string]any{
			"pid": pid, "start_ticks": ticks, "origin": epMap["url"], "address": "127.0.0.1", "port": int64(8080),
			"executable_sha256": meta.exeID.SHA256, "argv_sha256": hex.EncodeToString(argvHash[:]),
			"cwd_sha256": hex.EncodeToString(cwdHash[:]),
			"listener_inode": nil, "listener_identity": fmt.Sprintf("127.0.0.1:8080:%d", pid),
			"listener_source": "lsof:TCP:LISTEN:pid", "workers": []any{},
			"model_binding": map[string]any{
				"engine": family, "path": modelDir, "device": devID, "inode": inoID,
				"source": "verified_startup_directory_identity",
			},
		}
		binding := map[string]any{
			"schema_version": evidence.SchemaVersion, "definition": "local-engine-binding.v1",
			"installation_sha256": meta.rtID.SHA256, "service": svc,
		}
		bp := filepath.Join(tmp, fmt.Sprintf("binding-%d.json", idx))
		bpBytes, _ := canonicaljson.MarshalCompact(binding)
		_ = os.WriteFile(bp, bpBytes, 0o600)
		bpID, err := config.HashFile(context.Background(), bp, "")
		if err != nil {
			t.Fatal(err)
		}
		epMap["server_pid"] = pid
		epMap["process_start_ticks"] = ticks
		epMap["binding_path"] = bp
		epMap["binding_sha256"] = bpID.SHA256

		cfgBytes, _ := canonicaljson.MarshalCompact(cfg)
		runMeta := map[string]any{
			"kind": "run", "execution_mode": "experiment", "origin": "measured",
			"schema_version": evidence.SchemaVersion, "run_id": rid,
			"experiment_id": expMap["experiment_id"], "trial_id": tid, "plan_sha256": plan["plan_sha256"],
			"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0",
			"tool_source_sha256":  strings.Repeat("c", 64),
			"definition_versions": expMap["definition_versions"],
			"resumed_case_ids":    []any{}, "diagnostic": false,
		}
		selection := map[string]any{
			"schema_version": evidence.SchemaVersion, "run_id": rid, "trial_id": tid,
			"case_ids": []any{cid}, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
			"parent_events_sha256": nil,
		}
		j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
			OutputRoot: runsDir, RunID: rid, RunMeta: runMeta, Plan: plan,
			Selection: selection, Config: cfg, Bundle: bnd,
			ConfigSourceBytes: cfgBytes, ConfigSourceMediaType: "application/json",
		})
		if err != nil {
			t.Fatalf("OpenTrialJournal(%s): %v", rid, err)
		}
		emitV2TrialBody(t, j, cfg, bnd, firstCase, cid, rid, idx, family, served, pid, modelDir, meta, tmplID, bpID, binding, svc, prevRunID, eligible)
		_ = j.Close()
		prevRunID = rid
	}
	return planPath, batch
}
