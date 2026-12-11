package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"inferyard/internal/evidence"
)

func TestCatalogAddEndToEndAndEndpointOverrides(t *testing.T) {
	modelsDir := makeEmptyModelsDir(t)
	hfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/api/models/unsloth/Demo-GGUF/revision/main") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sha":"` + testHFRev + `"}`))
			return
		}
		if r.Method == http.MethodHead && strings.Contains(r.URL.Path, "/resolve/"+testHFRev+"/Demo-Q4_K_M.gguf") {
			w.Header().Set("Content-Length", "2500000000")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hfSrv.Close()

	msSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/repo/files") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Code":200,"Success":true,"Data":{"Files":[{"Path":"Demo-Q4_K_M.gguf","Revision":"` + testMSRev + `"}]}}`))
			return
		}
		if r.Method == http.MethodHead && strings.Contains(r.URL.Path, "/repo") {
			w.Header().Set("Content-Length", "2500000000")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer msSrv.Close()

	hfURL := "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"
	res, err := AddCatalogEntry(context.Background(), hfURL, "demo-7b", modelsDir, CatalogAddOptions{
		ArtifactID:         "model-demo-7b-q4km",
		Quantization:       "Q4_K_M",
		HFEndpoint:         hfSrv.URL,
		ModelScopeEndpoint: msSrv.URL,
	})
	if err != nil {
		t.Fatalf("AddCatalogEntry(auto-probe): %v", err)
	}
	if res.Status != "added" || res.MirrorProbe["status"] != "matched" || res.PreferredSource.Platform != "modelscope" {
		t.Fatalf("unexpected AddCatalogEntry result: %+v", res)
	}

	// Second entry with vllm-metal normalizes engine="vllm" and platform="darwin/arm64".
	_, err = AddCatalogEntry(context.Background(), hfURL, "demo-vllm-mac", modelsDir, CatalogAddOptions{
		ArtifactID:    "model-demo-vllm-mac",
		Engine:        "vllm-metal",
		NoMirrorProbe: true,
		HFEndpoint:    hfSrv.URL,
	})
	if err != nil {
		t.Fatalf("AddCatalogEntry(vllm-metal): %v", err)
	}

	ver, err := VerifyModelsDir(modelsDir)
	if err != nil || len(ver.Errors) != 0 {
		t.Fatalf("VerifyModelsDir after catalog add failed: err=%v errors=%v", err, ver.Errors)
	}
	cat, _, err := LoadFromDir(modelsDir)
	if err != nil || len(cat.Models) != 2 {
		t.Fatalf("reload catalog: err=%v models=%d", err, len(cat.Models))
	}
	art0 := cat.Models[0].Artifacts[0]
	if art0.Sources.HF == nil || art0.Sources.ModelScope == nil {
		t.Fatalf("expected both hf and modelscope sources, got %+v", art0.Sources)
	}
	art1 := cat.Models[1].Artifacts[0]
	if art1.Platform != "darwin/arm64" || art1.Profiles[0].Engine != "vllm" || !reflect.DeepEqual(art1.Profiles[0].Platforms, map[string][]string{"Darwin": {"metal"}}) {
		t.Fatalf("unexpected vllm-metal normalized artifact: %+v", art1)
	}

	// Duplicate artifact ID rejected without mutating catalog.
	_, err = AddCatalogEntry(context.Background(), hfURL, "demo-7b", modelsDir, CatalogAddOptions{
		ArtifactID: "model-demo-7b-q4km", NoMirrorProbe: true, HFEndpoint: hfSrv.URL,
	})
	var ce *evidence.ContractError
	if !errors.As(err, &ce) || ce.Field != "catalog_add" || !strings.Contains(ce.Reason, "already exists") {
		t.Fatalf("expected ContractError(catalog_add, already exists), got %v", err)
	}

	// Explicit mirror 404 returns CurationPreparationError with failure_cause=not_found.
	_, err = AddCatalogEntry(context.Background(), hfURL, "demo-404", modelsDir, CatalogAddOptions{
		MirrorSourceURL: "https://modelscope.cn/models/other/Missing/resolve/master/Missing.gguf",
		Resolver: func(_ context.Context, req ModelResolveRequest) (map[string]any, error) {
			if strings.Contains(req.URL, "modelscope.cn") {
				return nil, curationResolveErr("resolve", "not_found")
			}
			return sampleHFGGUF(int64(2500000000)), nil
		},
	})
	var pe *CurationPreparationError
	if !errors.As(err, &pe) || pe.Reason != "model_resolve_failed" || pe.Details["failure_cause"] != "not_found" {
		t.Fatalf("expected CurationPreparationError(not_found), got %v", err)
	}

	// Explicit mirror with missing bytes rejected as size_unverified without mutating catalog.
	_, err = AddCatalogEntry(context.Background(), hfURL, "demo-unverified", modelsDir, CatalogAddOptions{
		MirrorSourceURL: "https://modelscope.cn/models/unsloth/Demo-GGUF/resolve/master/Demo-Q4_K_M.gguf",
		Resolver: func(_ context.Context, req ModelResolveRequest) (map[string]any, error) {
			if strings.Contains(req.URL, "modelscope.cn") {
				return sampleMSGGUF(nil), nil
			}
			return sampleHFGGUF(int64(2500000000)), nil
		},
	})
	if !errors.As(err, &ce) || ce.Field != "catalog_add" || !strings.Contains(ce.Reason, "size_unverified") {
		t.Fatalf("expected ContractError(catalog_add, size_unverified), got %v", err)
	}
}

const pyCatalogAddParityDriver = `
import json, sys
from pathlib import Path
from inferyard.catalog.curation import CatalogAddOptions, add_catalog_entry
from inferyard.provisioning import model_resolve

req = json.loads(sys.stdin.read())
hf_payload, ms_payload = req["hf_payload"], req["ms_payload"]
model_resolve.resolve_model_url = lambda url, **_kw: ms_payload if "modelscope.cn" in url else hf_payload
res = add_catalog_entry(
    source_url=req["source_url"],
    model_id=req["model_id"],
    models_dir=Path(req["models_dir"]),
    options=CatalogAddOptions(
        artifact_id=req.get("artifact_id") or None,
        title=req.get("title") or None,
        engine=req.get("engine") or "llama-cpp",
        quantization=req.get("quantization") or "",
        probe_modelscope_mirror=not bool(req.get("no_mirror_probe", False)),
    ),
)
cat_doc = json.loads((Path(req["models_dir"]) / "catalog.json").read_text(encoding="utf-8"))
sys.stdout.write(json.dumps({"result": res, "catalog": cat_doc}))
`

func TestCatalogAddCrossLanguageParity(t *testing.T) {
	modelsDir := FindRepoModelsDir()
	if modelsDir == "" {
		t.Skip("repo models/ directory not found")
	}
	repoRoot := filepath.Dir(modelsDir)
	goDir := makeEmptyModelsDir(t)
	pyDir := makeEmptyModelsDir(t)

	hfPayload := sampleHFGGUF(int64(2500000000))
	msPayload := sampleMSGGUF(int64(2500000000))
	sourceURL := "https://huggingface.co/unsloth/Demo-GGUF/blob/main/Demo-Q4_K_M.gguf"

	goRes, err := AddCatalogEntry(context.Background(), sourceURL, "demo-7b", goDir, CatalogAddOptions{
		ArtifactID:   "model-demo-7b-q4km",
		Quantization: "Q4_K_M",
		Engine:       "llama-cpp",
		Resolver: func(_ context.Context, req ModelResolveRequest) (map[string]any, error) {
			if strings.Contains(req.URL, "modelscope.cn") {
				return msPayload, nil
			}
			return hfPayload, nil
		},
	})
	if err != nil {
		t.Fatalf("Go AddCatalogEntry: %v", err)
	}

	pyReq, _ := json.Marshal(map[string]any{
		"source_url": sourceURL, "model_id": "demo-7b", "models_dir": pyDir,
		"artifact_id": "model-demo-7b-q4km", "quantization": "Q4_K_M", "engine": "llama-cpp",
		"hf_payload": hfPayload, "ms_payload": msPayload,
	})
	pyOut := runPythonCLI(t, repoRoot, pyReq, "-c", pyCatalogAddParityDriver)
	var pyPayload struct {
		Result  CatalogAddResult `json:"result"`
		Catalog map[string]any   `json:"catalog"`
	}
	if err := json.Unmarshal(pyOut, &pyPayload); err != nil {
		t.Fatalf("decode python catalog add: %v", err)
	}

	goResJSON, _ := json.Marshal(goRes)
	var goResNorm, pyResNorm any
	_ = json.Unmarshal(goResJSON, &goResNorm)
	pyResJSON, _ := json.Marshal(pyPayload.Result)
	_ = json.Unmarshal(pyResJSON, &pyResNorm)
	if !reflect.DeepEqual(goResNorm, pyResNorm) {
		t.Fatalf("AddCatalogEntry result mismatch:\n got=%#v\nwant=%#v", goResNorm, pyResNorm)
	}

	goCatRaw, _ := os.ReadFile(filepath.Join(goDir, "catalog.json"))
	pyCatRaw, _ := os.ReadFile(filepath.Join(pyDir, "catalog.json"))
	var goCat, pyCat any
	_ = json.Unmarshal(goCatRaw, &goCat)
	_ = json.Unmarshal(pyCatRaw, &pyCat)
	if !reflect.DeepEqual(goCat, pyCat) {
		t.Fatalf("catalog.json mismatch:\n got=%#v\nwant=%#v", goCat, pyCat)
	}
}
