package preparation

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
)

const candPyCreateScript = `
import json, sys
from pathlib import Path
from inferyard.application.preparation import execute_community
from inferyard.application.types import CommandRequest
from inferyard.contracts.validation import json_bytes

payload = json.loads(sys.argv[1])
def opt_path(k):
    v = payload.get(k)
    return Path(v) if v else None

bundles = tuple(Path(p) for p in payload.get("bundles") or [])
outs = tuple(Path(p) for p in payload.get("outs") or [])
req = CommandRequest(
    command="config create",
    workspace=opt_path("workspace"),
    preflight=opt_path("preflight"),
    model_path=opt_path("model"),
    engine_path=opt_path("engine"),
    runtime_receipt=opt_path("runtime_receipt"),
    installation=opt_path("installation"),
    benchmark_profile=payload.get("profile") or None,
    bundle_path=bundles[0] if bundles else None,
    bundle_paths=bundles,
    out=outs[0] if outs else None,
    out_paths=outs,
    output_root=opt_path("results"),
    served_model=payload.get("served_model") or None,
    port=payload.get("port") if payload.get("port") is not None else 48857,
    context_size=payload.get("context_size"),
    max_tokens=payload.get("max_tokens"),
    timeout_seconds=payload.get("timeout_seconds"),
    reasoning_mode=payload.get("reasoning_mode") or None,
    prompt_cache=payload.get("prompt_cache") or None,
    server_pid=payload.get("service_pid"),
    model_repo=payload.get("model_repo") or None,
    model_revision=payload.get("model_revision") or None,
    model_source_record=opt_path("model_source_record"),
)
code, res = execute_community(req)
if code != 0:
    sys.stderr.write(f"python config create failed code={code} limitations={res.limitations} details={res.details}\n")
    sys.exit(1)
sys.stdout.buffer.write(json_bytes(res.details))
`

type candDirSnapshot struct {
	files   map[string][]byte
	hasOMLX bool
}

func candSnapshotDir(t *testing.T, dir string) candDirSnapshot {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir %s: %v", dir, err)
	}
	snap := candDirSnapshot{files: map[string][]byte{}}
	for _, ent := range entries {
		name := ent.Name()
		full := filepath.Join(dir, name)
		if ent.IsDir() {
			if name == "omlx-base" {
				snap.hasOMLX = true
			}
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			t.Fatalf("read %s: %v", full, err)
		}
		snap.files[name] = raw
	}
	return snap
}

func candNormalizeMLXPath(raw []byte, goScript, pyScript string) []byte {
	if goScript == "" || pyScript == "" {
		return raw
	}
	return bytes.ReplaceAll(raw, []byte(goScript), []byte(pyScript))
}

func candExtractMLXScriptArg(tomlBytes []byte) string {
	for _, line := range strings.Split(string(tomlBytes), "\n") {
		if !strings.HasPrefix(line, "startup_args = ") {
			continue
		}
		if idx := strings.Index(line, `mlx_server.py"`); idx > 0 {
			start := strings.LastIndex(line[:idx], `"`)
			if start >= 0 {
				return line[start+1 : idx+len("mlx_server.py")]
			}
		}
	}
	return ""
}

func candNormalizeLiveMemReserve(t *testing.T, label string, goDoc, pyDoc map[string]any) {
	t.Helper()
	goOut, ok1 := goDoc["output"].(map[string]any)
	pyOut, ok2 := pyDoc["output"].(map[string]any)
	if !ok1 || !ok2 {
		return
	}
	gMem, okG := strictInt(goOut["min_available_memory_bytes"])
	pMem, okP := strictInt(pyOut["min_available_memory_bytes"])
	if !okG || !okP {
		return
	}
	const gib = int64(1 << 30)
	if gMem < gib || gMem > 8*gib || pMem < gib || pMem > 8*gib {
		t.Fatalf("%s: min_available_memory_bytes out of [1GiB,8GiB]: go=%d py=%d", label, gMem, pMem)
	}
	diff := gMem - pMem
	if diff < 0 {
		diff = -diff
	}
	if diff > gib {
		t.Fatalf("%s: live min_available_memory_bytes diverged too far: go=%d py=%d", label, gMem, pMem)
	}
	goOut["min_available_memory_bytes"] = pMem
}

func candCompareCreateParity(t *testing.T, label string, opts CreateCandidateOptions, isMLX bool) {
	t.Helper()
	outs := opts.Outs
	if len(outs) == 0 && opts.Out != "" {
		outs = []string{opts.Out}
	}
	bundlesList := opts.Bundles
	if len(bundlesList) == 0 && opts.Bundle != "" {
		bundlesList = []string{opts.Bundle}
	}

	goRes, err := CreateCandidate(context.Background(), opts)
	if err != nil {
		t.Fatalf("%s: Go CreateCandidate failed: %v", label, err)
	}
	goSnaps := make([]candDirSnapshot, len(outs))
	for i, dir := range outs {
		goSnaps[i] = candSnapshotDir(t, dir)
		if err := os.RemoveAll(dir); err != nil {
			t.Fatalf("%s: cleanup %s: %v", label, dir, err)
		}
	}

	reqMap := map[string]any{
		"workspace": opts.Workspace, "preflight": opts.Preflight, "model": opts.Model,
		"engine": opts.Engine, "runtime_receipt": opts.RuntimeReceipt, "installation": opts.Installation,
		"profile": opts.Profile, "bundles": bundlesList, "outs": outs, "results": opts.Results,
		"served_model": opts.ServedModel, "port": opts.Port, "context_size": opts.ContextSize,
		"max_tokens": opts.MaxTokens, "timeout_seconds": opts.TimeoutSeconds,
		"reasoning_mode": opts.ReasoningMode, "prompt_cache": opts.PromptCache,
		"service_pid": opts.ServicePID, "model_repo": opts.ModelRepo,
		"model_revision": opts.ModelRevision, "model_source_record": opts.ModelSourceRecord,
	}
	reqBytes, _ := json.Marshal(reqMap)
	pyOut := runPythonParity(t, candPyCreateScript, nil, string(reqBytes))

	pySnaps := make([]candDirSnapshot, len(outs))
	for i, dir := range outs {
		pySnaps[i] = candSnapshotDir(t, dir)
	}

	var goMLXPath, pyMLXPath string
	if isMLX && len(outs) > 0 {
		goMLXPath = candExtractMLXScriptArg(goSnaps[0].files["candidate.toml"])
		pyMLXPath = candExtractMLXScriptArg(pySnaps[0].files["candidate.toml"])
		if goMLXPath == "" || pyMLXPath == "" {
			t.Fatalf("%s: expected mlx_server.py in both Go (%q) and Python (%q)", label, goMLXPath, pyMLXPath)
		}
		if _, err := os.Stat(goMLXPath); err != nil {
			t.Fatalf("%s: Go materialized MLX script missing: %v", label, err)
		}
	}

	goResBytes, err := canonicaljson.MarshalCompact(goRes)
	if err != nil {
		t.Fatalf("%s: marshal Go result: %v", label, err)
	}
	goResNorm := candNormalizeMLXPath(goResBytes, goMLXPath, pyMLXPath)
	if !bytes.Equal(goResNorm, pyOut) {
		var gp, pp bytes.Buffer
		_ = json.Indent(&gp, goResNorm, "", "  ")
		_ = json.Indent(&pp, pyOut, "", "  ")
		t.Fatalf("%s: return JSON mismatch\n--- GO ---\n%s\n--- PY ---\n%s", label, gp.String(), pp.String())
	}

	for i, dir := range outs {
		gs, ps := goSnaps[i], pySnaps[i]
		if gs.hasOMLX != ps.hasOMLX {
			t.Fatalf("%s[%d]: omlx-base dir mismatch go=%v py=%v", label, i, gs.hasOMLX, ps.hasOMLX)
		}
		if len(gs.files) != len(ps.files) {
			t.Fatalf("%s[%d]: file count mismatch in %s: go=%d py=%d", label, i, dir, len(gs.files), len(ps.files))
		}
		for name, pyRaw := range ps.files {
			goRaw, ok := gs.files[name]
			if !ok {
				t.Fatalf("%s[%d]: missing file %s in Go output", label, i, name)
			}
			goRaw = candNormalizeMLXPath(goRaw, goMLXPath, pyMLXPath)
			switch name {
			case "candidate.toml":
				goLine, _, _ := strings.Cut(string(goRaw), "\n")
				pyLine, _, _ := strings.Cut(string(pyRaw), "\n")
				if goLine != pyLine {
					t.Fatalf("%s[%d] candidate.toml header mismatch: go=%q py=%q", label, i, goLine, pyLine)
				}
				goParsed, err1 := config.ParseTOML(goRaw, "config", "invalid")
				pyParsed, err2 := config.ParseTOML(pyRaw, "config", "invalid")
				if err1 != nil || err2 != nil {
					t.Fatalf("%s[%d] candidate.toml parse err: go=%v py=%v", label, i, err1, err2)
				}
				if _, isLocal := goParsed["definition"]; !isLocal {
					candNormalizeLiveMemReserve(t, label+"/candidate.toml", goParsed, pyParsed)
				}
				pyCanon, _ := canonicaljson.MarshalCompact(pyParsed)
				assertCanonicalParity(t, label+"/candidate.toml", goParsed, pyCanon)
			case "preparation.json", "engine-sha256.json":
				goParsed, err1 := canonicaljson.ParseStrict(goRaw)
				pyParsed, err2 := canonicaljson.ParseStrict(pyRaw)
				if err1 != nil || err2 != nil {
					t.Fatalf("%s[%d] %s parse err: go=%v py=%v", label, i, name, err1, err2)
				}
				pyCanon, _ := canonicaljson.MarshalCompact(pyParsed)
				assertCanonicalParity(t, label+"/"+name, goParsed, pyCanon)
			default:
				if !bytes.Equal(goRaw, pyRaw) {
					t.Fatalf("%s[%d] %s byte mismatch\n--- GO ---\n%s\n--- PY ---\n%s", label, i, name, string(goRaw), string(pyRaw))
				}
			}
		}
	}
}
