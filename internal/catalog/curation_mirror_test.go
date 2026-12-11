package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testHFRev = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testMSRev = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mockJSONResponse(status int, body any, hdrs map[string]string) *http.Response {
	raw, _ := json.Marshal(body)
	h := make(http.Header)
	h.Set("Content-Type", "application/json")
	for k, v := range hdrs {
		h.Set(k, v)
	}
	return &http.Response{
		StatusCode: status,
		Header:     h,
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func makeEmptyModelsDir(t *testing.T) string {
	t.Helper()
	modelsDir := filepath.Join(t.TempDir(), "models")
	if err := os.MkdirAll(filepath.Join(modelsDir, "evidence"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestJSON(t, filepath.Join(modelsDir, "catalog.json"), map[string]any{
		"schema_version": 1, "definition": "model-catalog.v1", "models": []any{},
	})
	return modelsDir
}

func sampleHFGGUF(size any) map[string]any {
	return map[string]any{
		"definition": "model-resolve.v1", "platform": "huggingface",
		"repository": "unsloth/Demo-GGUF", "revision": testHFRev, "path": "Demo-Q4_K_M.gguf",
		"pinned_url":          "https://huggingface.co/unsloth/Demo-GGUF/blob/" + testHFRev + "/Demo-Q4_K_M.gguf",
		"download_url":        "https://huggingface.co/unsloth/Demo-GGUF/resolve/" + testHFRev + "/Demo-Q4_K_M.gguf",
		"filename":            "Demo-Q4_K_M.gguf",
		"bytes":               size,
		"already_pinned":      false,
		"model_requests_sent": 0,
	}
}

func sampleMSGGUF(size any) map[string]any {
	return map[string]any{
		"definition": "model-resolve.v1", "platform": "modelscope",
		"repository": "unsloth/Demo-GGUF", "revision": testMSRev, "path": "Demo-Q4_K_M.gguf",
		"pinned_url":          "https://modelscope.cn/unsloth/Demo-GGUF/blob/" + testMSRev + "/Demo-Q4_K_M.gguf",
		"download_url":        "https://modelscope.cn/api/v1/models/unsloth/Demo-GGUF/repo?Revision=" + testMSRev + "&FilePath=Demo-Q4_K_M.gguf",
		"filename":            "Demo-Q4_K_M.gguf",
		"bytes":               size,
		"already_pinned":      false,
		"model_requests_sent": 0,
	}
}

func TestCurationMirrorURLAndDirectoryProbeHTTP(t *testing.T) {
	if got := BuildModelScopeMirrorURL(map[string]any{
		"platform": "huggingface", "repository": "unsloth/Demo-GGUF", "path": "Q4_K_M/Demo.gguf",
	}); got != "https://modelscope.cn/models/unsloth/Demo-GGUF/resolve/master/Q4_K_M/Demo.gguf" {
		t.Fatalf("unexpected file mirror url: %q", got)
	}
	if got := BuildModelScopeMirrorURL(map[string]any{
		"platform": "huggingface", "repository": "mlx-community/Demo-4bit", "kind": "directory", "path": "",
	}); got != "https://modelscope.cn/models/mlx-community/Demo-4bit" {
		t.Fatalf("unexpected dir mirror url: %q", got)
	}
	if got := BuildModelScopeMirrorURL(sampleMSGGUF(int64(100))); got != "" {
		t.Fatalf("expected empty mirror url for modelscope primary, got %q", got)
	}

	hfFiles := []any{
		map[string]any{"type": "file", "path": "config.json", "size": 120},
		map[string]any{"type": "file", "path": "tokenizer.model", "size": 5000},
		map[string]any{"type": "file", "path": "__init__.py", "size": 0},
		map[string]any{"type": "file", "path": "model-00001.safetensors", "size": 10000},
	}
	msFiles := []any{
		map[string]any{"Type": "blob", "Path": "config.json", "Size": 120, "Revision": testMSRev},
		map[string]any{"Type": "blob", "Path": "tokenizer.model", "Size": 5000, "Revision": testMSRev},
		map[string]any{"Type": "blob", "Path": "__init__.py", "Size": 0, "Revision": testMSRev},
		map[string]any{"Type": "blob", "Path": "model-00001.safetensors", "Size": 10000, "Revision": testMSRev},
		map[string]any{"Type": "blob", "Path": "configuration.json", "Size": 72, "Revision": testMSRev},
	}

	hfPaginated, ms503, sawMSAuth := false, false, false
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		u := req.URL.String()
		if req.URL.Host == "modelscope.cn" && req.Header.Get("Authorization") != "" {
			sawMSAuth = true
		}
		if req.URL.Host == "huggingface.co" && strings.Contains(u, "/revision/") {
			return mockJSONResponse(200, map[string]any{"sha": testHFRev}, nil), nil
		}
		if req.URL.Host == "huggingface.co" && strings.Contains(u, "/tree/") {
			var h map[string]string
			if hfPaginated {
				h = map[string]string{"Link": `<https://huggingface.co/api/models/org/repo/tree/next>; rel="next"`}
			}
			return mockJSONResponse(200, hfFiles, h), nil
		}
		if req.URL.Host == "modelscope.cn" && strings.Contains(u, "Revision=master") {
			return mockJSONResponse(200, map[string]any{"Code": 200, "Success": true, "Data": map[string]any{"Files": msFiles}}, nil), nil
		}
		if req.URL.Host == "modelscope.cn" && strings.Contains(u, "Revision="+testMSRev) {
			if ms503 {
				return mockJSONResponse(503, map[string]any{"error": "unavailable"}, nil), nil
			}
			return mockJSONResponse(200, map[string]any{"Code": 200, "Success": true, "Data": map[string]any{"Files": msFiles}}, nil), nil
		}
		return mockJSONResponse(404, map[string]any{}, nil), nil
	})}

	// 1. Zero-byte __init__.py matches cleanly on both sides.
	t.Setenv("TEST_HF_TOK", "hf_secret_token")
	hfOK, err := ResolveModelURL(context.Background(), ModelResolveRequest{
		URL: "https://huggingface.co/org/repo", Kind: "directory", TokenEnv: "TEST_HF_TOK", HTTPClient: client,
	})
	if err != nil {
		t.Fatalf("ResolveModelURL(hf dir): %v", err)
	}
	assets, _ := hfOK["directory_assets"].(map[string]int64)
	if sz, ok := assets["__init__.py"]; !ok || sz != 0 {
		t.Fatalf("expected zero-byte __init__.py in directory_assets, got %#v", hfOK["directory_assets"])
	}
	mirror, rep, err := ProbeModelScopeMirror(context.Background(), hfOK, MirrorProbeOptions{HTTPClient: client})
	if err != nil || mirror == nil || rep["status"] != "matched" {
		t.Fatalf("expected matched mirror, got mirror=%v rep=%#v err=%v", mirror, rep, err)
	}
	if sawMSAuth {
		t.Fatal("ModelScope probe must never send Authorization header")
	}

	// 2. Paginated HF tree -> directory_assets nil -> assets_unverified.
	hfPaginated = true
	hfPaged, err := ResolveModelURL(context.Background(), ModelResolveRequest{
		URL: "https://huggingface.co/org/repo", Kind: "directory", HTTPClient: client,
	})
	if err != nil || hfPaged["directory_assets"] != nil {
		t.Fatalf("expected nil directory_assets on paginated tree, got %#v err=%v", hfPaged["directory_assets"], err)
	}
	mirror, rep, err = ProbeModelScopeMirror(context.Background(), hfPaged, MirrorProbeOptions{HTTPClient: client})
	if err != nil || mirror != nil || rep["status"] != "assets_unverified" {
		t.Fatalf("expected assets_unverified, got mirror=%v rep=%#v err=%v", mirror, rep, err)
	}

	// 3. ModelScope 503 on pinned tree -> probe_failed (not assets_unverified).
	hfPaginated, ms503 = false, true
	mirror, rep, err = ProbeModelScopeMirror(context.Background(), hfOK, MirrorProbeOptions{HTTPClient: client})
	if err != nil || mirror != nil || rep["status"] != "probe_failed" {
		t.Fatalf("expected probe_failed on 503, got mirror=%v rep=%#v err=%v", mirror, rep, err)
	}

	// 4. Context cancellation propagates cleanly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ResolveModelURL(ctx, ModelResolveRequest{URL: "https://huggingface.co/org/repo", Kind: "directory", HTTPClient: client})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
