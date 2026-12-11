package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"inferyard/internal/catalog"
	"inferyard/internal/evidence"
)

func TestModelResolveAndAcquireOfflineErrors(t *testing.T) {
	rev := strings.Repeat("a", 40)

	resolveCases := []struct {
		name       string
		opts       ModelResolveOptions
		wantCode   int
		wantReason string
	}{
		{"http-rejected", ModelResolveOptions{URL: "http://huggingface.co/org/repo/blob/main/m.gguf"}, 2, "invalid_model_source"},
		{"unknown-host", ModelResolveOptions{URL: "https://example.com/org/repo/blob/main/m.gguf"}, 2, "invalid_model_source"},
		{"bad-ext", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.bin", Kind: "gguf"}, 2, "invalid_model_source"},
		{"bad-token-env", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.gguf", TokenEnv: "123BAD"}, 2, "invalid_model_source"},
		{"missing-token-val", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.gguf", TokenEnv: "INFERYARD_PARITY_MISSING_TOK"}, 2, "model_resolve_failed"},
		{"bad-proxy", ModelResolveOptions{URL: "https://huggingface.co/org/repo/blob/main/m.gguf", ProxyOrigin: "socks5://127.0.0.1:1080"}, 2, "invalid_proxy_origin"},
	}
	for _, tc := range resolveCases {
		t.Run("resolve/"+tc.name, func(t *testing.T) {
			_, goErr := ResolveModelURL(context.Background(), tc.opts)
			var prep *PreparationError
			if !errors.As(goErr, &prep) {
				t.Fatalf("expected PreparationError, got %v", goErr)
			}
			if prep.Code != tc.wantCode || prep.Reason != tc.wantReason {
				t.Fatalf("got (code=%d reason=%q), want (code=%d reason=%q)", prep.Code, prep.Reason, tc.wantCode, tc.wantReason)
			}
		})
	}

	// Acquire offline errors: unpinned (strict CLI mode), kind mismatch, output_exists.
	existingDir := filepath.Join(t.TempDir(), "already-there")
	_ = os.MkdirAll(existingDir, 0o755)
	pinnedGGUF := fmt.Sprintf("https://huggingface.co/org/repo/blob/%s/model.gguf", rev)
	acquireCases := []struct {
		name       string
		opts       ModelAcquireOptions
		wantCode   int
		wantReason string
	}{
		{"unpinned-strict", ModelAcquireOptions{Source: "https://huggingface.co/org/repo/blob/main/model.gguf", OutDir: filepath.Join(t.TempDir(), "u"), RequirePinned: true}, 2, "invalid_model_source"},
		{"kind-mismatch", ModelAcquireOptions{Source: pinnedGGUF, OutDir: filepath.Join(t.TempDir(), "k"), Kind: "ninfer", RequirePinned: true}, 2, "invalid_model_source"},
		{"output-exists", ModelAcquireOptions{Source: pinnedGGUF, OutDir: existingDir, RequirePinned: true}, 2, "output_exists"},
	}
	for _, tc := range acquireCases {
		t.Run("acquire/"+tc.name, func(t *testing.T) {
			_, goErr := AcquireModel(context.Background(), tc.opts)
			var prep *PreparationError
			if !errors.As(goErr, &prep) {
				t.Fatalf("expected PreparationError, got %v", goErr)
			}
			if prep.Code != tc.wantCode || prep.Reason != tc.wantReason {
				t.Fatalf("got (code=%d reason=%q), want (code=%d reason=%q)", prep.Code, prep.Reason, tc.wantCode, tc.wantReason)
			}
		})
	}
}

func TestModelResolveAndAcquireLiveHTTPS(t *testing.T) {
	rev := strings.Repeat("e", 40)
	ggufPayload := distinctPayload(96 * 1024)
	dirFiles := map[string][]byte{
		"config.json":       []byte(`{"model_type":"llama"}` + "\n"),
		"tokenizer.json":    []byte(`{"version":"1.0"}` + "\n"),
		"model.safetensors": append([]byte("ST_"), distinctPayload(16*1024)...),
	}

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/org/repo/revision/main":
			_, _ = fmt.Fprintf(w, `{"sha":"%s"}`, rev)
		case "/org/repo/resolve/" + rev + "/tiny.gguf":
			w.Header().Set("Content-Length", strconv.Itoa(len(ggufPayload)))
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = w.Write(ggufPayload)
			}
		case "/api/models/org/dirrepo/tree/" + rev:
			var list []map[string]any
			for rel, body := range dirFiles {
				list = append(list, map[string]any{
					"type": "file", "path": rel, "size": len(body),
					"lfs": map[string]any{"oid": testSHA256(body), "size": len(body)},
				})
			}
			_ = json.NewEncoder(w).Encode(list)
		default:
			if strings.HasPrefix(r.URL.Path, "/org/dirrepo/resolve/"+rev+"/") {
				rel := strings.TrimPrefix(r.URL.Path, "/org/dirrepo/resolve/"+rev+"/")
				if body, ok := dirFiles[rel]; ok {
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					w.WriteHeader(http.StatusOK)
					if r.Method != http.MethodHead {
						_, _ = w.Write(body)
					}
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	t.Setenv("HF_ENDPOINT", srv.URL)
	goClient, err := NewHTTPClientWithTransport("", 15*time.Second, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live `model resolve`.
	rawURL := "https://huggingface.co/org/repo/blob/main/tiny.gguf"
	goResolve, err := ResolveModelURL(context.Background(), ModelResolveOptions{URL: rawURL, Client: goClient})
	if err != nil {
		t.Fatalf("go ResolveModelURL failed: %v", err)
	}
	if goResolve["platform"] != "huggingface" || goResolve["repository"] != "org/repo" ||
		goResolve["revision"] != rev || goResolve["path"] != "tiny.gguf" ||
		goResolve["filename"] != "tiny.gguf" || goResolve["already_pinned"] != false ||
		goResolve["bytes"].(int64) != int64(len(ggufPayload)) {
		t.Fatalf("unexpected resolve result: %#v", goResolve)
	}

	// 2. Live `model acquire` single GGUF.
	pinnedGGUF := goResolve["pinned_url"].(string)
	goOut := filepath.Join(t.TempDir(), "go-gguf")
	goAcq, err := AcquireModel(context.Background(), ModelAcquireOptions{Source: pinnedGGUF, OutDir: goOut, Client: goClient})
	if err != nil {
		t.Fatalf("go AcquireModel GGUF failed: %v", err)
	}
	if goAcq["sha256"] != testSHA256(ggufPayload) || goAcq["bytes"].(int64) != int64(len(ggufPayload)) {
		t.Fatalf("single acquire mismatch: got=%#v", goAcq)
	}

	// 3. Live `model acquire` directory Safetensors (canonical manifest sha256 + model-assets.json + source.json).
	treeURL := fmt.Sprintf("https://huggingface.co/org/dirrepo/tree/%s", rev)
	goDirOut := filepath.Join(t.TempDir(), "go-dir")
	goDirAcq, err := AcquireModel(context.Background(), ModelAcquireOptions{Source: treeURL, OutDir: goDirOut, Client: goClient})
	if err != nil {
		t.Fatalf("go AcquireModel dir failed: %v", err)
	}
	if goDirAcq["kind"] != "directory" || goDirAcq["sha256"] == "" {
		t.Fatalf("unexpected dir acquire result: %#v", goDirAcq)
	}
	goManifest, err := os.ReadFile(filepath.Join(goDirOut, "model-assets.json"))
	if err != nil {
		t.Fatalf("read model-assets.json failed: %v", err)
	}
	var goM map[string]any
	if err := json.Unmarshal(goManifest, &goM); err != nil {
		t.Fatalf("unmarshal model-assets.json: %v", err)
	}
	wantGoDir, _ := filepath.EvalSymlinks(goDirOut)
	if goM["path"] != wantGoDir {
		t.Fatalf("manifest path = %v, want %s", goM["path"], wantGoDir)
	}
	if filesList, ok := goM["files"].([]any); !ok || len(filesList) != len(dirFiles) {
		t.Fatalf("expected %d files in model-assets.json, got %#v", len(dirFiles), goM["files"])
	}
	for _, outDir := range []string{goOut, goDirOut} {
		var goSrc map[string]any
		b, err := os.ReadFile(filepath.Join(outDir, "source.json"))
		if err != nil {
			t.Fatalf("read source.json in %s: %v", outDir, err)
		}
		if err := json.Unmarshal(b, &goSrc); err != nil {
			t.Fatalf("unmarshal source.json in %s: %v", outDir, err)
		}
		if goSrc["platform"] != "huggingface" || goSrc["revision"] != rev || goSrc["retrieved_at"] == "" {
			t.Fatalf("unexpected source.json in %s: %#v", outDir, goSrc)
		}
	}

	// 4. PolyStrata catalog artifact rejection.
	doc, _, _, err := catalog.LoadBestCatalog()
	if err == nil && doc != nil {
		for _, m := range doc.Models {
			for _, a := range m.Artifacts {
				hf, _, ms, _ := catalog.ArtifactURLs(a)
				if hf == "" && ms == "" && a.Sources.Polystrata != nil && a.Sources.Polystrata.Family != "" {
					_, goErr := AcquireModel(context.Background(), ModelAcquireOptions{Source: a.ID, OutDir: filepath.Join(t.TempDir(), "ps-go")})
					var ce *evidence.ContractError
					if !errors.As(goErr, &ce) || !strings.Contains(ce.Reason, "acquire-polystrata") {
						t.Fatalf("PolyStrata rejection mismatch for %s: go=%v", a.ID, goErr)
					}
					return
				}
			}
		}
	}
}
