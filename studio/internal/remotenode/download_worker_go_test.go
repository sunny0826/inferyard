package remotenode

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPureGoModelDownloadProgressLegacyRewriteAndChecksumCleanup(t *testing.T) {
	isolatePureGoNoPythonEnv(t)
	rev := strings.Repeat("c", 40)
	ggufBody := bytes.Repeat([]byte("GGUFDATA"), 4096)
	sum := sha256.Sum256(ggufBody)
	goodSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/org/repo/revision/main":
			_, _ = fmt.Fprintf(w, `{"sha":"%s"}`, rev)
		case "/org/repo/resolve/" + rev + "/tiny.gguf":
			http.ServeContent(w, r, "tiny.gguf", time.Unix(0, 0), bytes.NewReader(ggufBody))
		case "/api/v1/models/org/repo/repo":
			http.ServeContent(w, r, "model.gguf", time.Unix(0, 0), bytes.NewReader(ggufBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	rec := newDownloadEventRecorder()
	mgr := newDownloadManager(stateDir, NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir}), nil, rec.handle, "", nil)
	mgr.httpClient = newMockProvisioningClient(t, srv)
	t.Cleanup(mgr.Close)

	// 1. Unpinned HF model download emits progress frames and completes with matching SHA-256.
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "m-ok", "kind": "model", "title": "tiny", "source": "huggingface",
		"source_url": "https://huggingface.co/org/repo/blob/main/tiny.gguf",
		"out_name":   "tiny-ok", "expected_sha256": strings.ToUpper(goodSHA),
	}); rpcErr != nil {
		t.Fatalf("Start m-ok: %+v", rpcErr)
	}
	doneRec := rec.waitFinished(t, "m-ok")
	if doneRec.State != "done" || doneRec.DownloadedBytes != int64(len(ggufBody)) || doneRec.Percent == nil || *doneRec.Percent != 100.0 {
		t.Fatalf("unexpected m-ok final record: %+v", doneRec)
	}
	events := rec.eventsFor("m-ok")
	hasDownloading, hasPreparing := false, false
	for _, ev := range events {
		if ev.State == "downloading" && ev.DownloadedBytes > 0 {
			hasDownloading = true
		}
		if ev.State == "preparing" {
			hasPreparing = true
		}
	}
	if !hasDownloading || !hasPreparing {
		t.Fatalf("expected downloading + preparing progress events, got %+v", events)
	}
	if _, err := os.Stat(filepath.Join(doneRec.OutPath, "tiny.gguf")); err != nil {
		t.Fatalf("missing downloaded gguf: %v", err)
	}

	// 2. Legacy ModelScope repo API URL is rewritten via RewriteModelScopeLegacyURL.
	legacyURL := fmt.Sprintf("https://modelscope.cn/api/v1/models/org/repo/repo?Revision=%s&FilePath=sub%%2Fmodel.gguf", rev)
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "m-ms", "kind": "model", "title": "ms-legacy", "source": "modelscope",
		"source_url": legacyURL, "out_name": "ms-legacy",
	}); rpcErr != nil {
		t.Fatalf("Start m-ms: %+v", rpcErr)
	}
	if msRec := rec.waitFinished(t, "m-ms"); msRec.State != "done" {
		t.Fatalf("expected legacy ModelScope download done, got %+v", msRec)
	}

	// 3. Checksum mismatch removes destination even when resume=true.
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "m-bad-sha", "kind": "model", "title": "bad-sha", "source": "huggingface",
		"source_url": "https://huggingface.co/org/repo/blob/" + rev + "/tiny.gguf",
		"out_name":   "tiny-bad-sha", "resume": true, "expected_sha256": strings.Repeat("f", 64),
	}); rpcErr != nil {
		t.Fatalf("Start m-bad-sha: %+v", rpcErr)
	}
	badRec := rec.waitFinished(t, "m-bad-sha")
	if badRec.State != "failed" || badRec.Error["code"] != "checksum_mismatch" {
		t.Fatalf("expected checksum_mismatch failure, got %+v", badRec)
	}
	badDest := filepath.Join(stateDir, "workspace", "models", "tiny-bad-sha")
	if _, err := os.Stat(badDest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected checksum-failed dir %q cleaned up, err=%v", badDest, err)
	}

	// 4. Upstream 404 maps PreparationError with failure_stage and failure_cause details.
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "m-404", "kind": "model", "title": "missing", "source": "huggingface",
		"source_url": "https://huggingface.co/org/repo/blob/" + rev + "/missing.gguf",
		"out_name":   "tiny-missing",
	}); rpcErr != nil {
		t.Fatalf("Start m-404: %+v", rpcErr)
	}
	missRec := rec.waitFinished(t, "m-404")
	details, _ := missRec.Error["details"].(map[string]any)
	if missRec.State != "failed" || missRec.Error["code"] != "model_acquire_incomplete" ||
		details["failure_stage"] != "download_open" || details["failure_cause"] != "not_found" {
		t.Fatalf("unexpected 404 error payload: %+v", missRec.Error)
	}
}

func TestPureGoBinaryEnginePrepareAtomicReplaceAndCleanupOnlyReuse(t *testing.T) {
	isolatePureGoNoPythonEnv(t)
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName = "llama-server.exe"
	}
	tarBytes := makeTestEngineTarGz(t, binName, []byte("#!/bin/sh\necho llama\n"))
	sum := sha256.Sum256(tarBytes)
	tarSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ggml-org/llama.cpp/releases/download/b300/llama-b300.tar.gz" {
			http.ServeContent(w, r, "llama-b300.tar.gz", time.Unix(0, 0), bytes.NewReader(tarBytes))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	rec := newDownloadEventRecorder()
	mgr := newDownloadManager(stateDir, NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir}), nil, rec.handle, "", nil)
	mgr.httpClient = newMockProvisioningClient(t, srv)
	t.Cleanup(mgr.Close)

	enginesDir := filepath.Join(stateDir, "workspace", "engines")
	oldEng := filepath.Join(enginesDir, "llama-cpp-b200")
	if err := os.MkdirAll(oldEng, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldEng, "engine-prepare.json"), []byte(`{"family":"llama-cpp"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	const srcURL = "https://github.com/ggml-org/llama.cpp/releases/download/b300/llama-b300.tar.gz"
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "eng-upg", "kind": "engine", "title": "llama-b300", "source": "github",
		"source_url": srcURL, "expected_sha256": tarSHA,
		"family": "llama-cpp", "release_id": "b300", "upgrade": true, "replace_path": oldEng,
	}); rpcErr != nil {
		t.Fatalf("Start eng-upg: %+v", rpcErr)
	}
	upgRec := rec.waitFinished(t, "eng-upg")
	if upgRec.State != "done" || upgRec.DownloadedBytes != int64(len(tarBytes)) {
		t.Fatalf("unexpected eng-upg record: %+v", upgRec)
	}
	if _, err := os.Stat(oldEng); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected old engine %q removed after atomic replace, err=%v", oldEng, err)
	}
	newEng := filepath.Join(enginesDir, "llama-cpp-b300")
	if _, err := os.Stat(filepath.Join(newEng, "engine-prepare.json")); err != nil {
		t.Fatalf("expected prepared engine-prepare.json in %q: %v", newEng, err)
	}

	// Binary engine checksum mismatch with resume=true must fail and clean up destination.
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "eng-bad-sha", "kind": "engine", "title": "llama-bad", "source": "github",
		"source_url": srcURL, "expected_sha256": strings.Repeat("0", 64),
		"family": "llama-cpp", "release_id": "b301", "resume": true,
	}); rpcErr != nil {
		t.Fatalf("Start eng-bad-sha: %+v", rpcErr)
	}
	engBadRec := rec.waitFinished(t, "eng-bad-sha")
	if engBadRec.State != "failed" || engBadRec.Error["code"] != "engine_checksum_mismatch" {
		t.Fatalf("expected engine_checksum_mismatch failure, got %+v", engBadRec)
	}
	if _, err := os.Stat(filepath.Join(enginesDir, "llama-cpp-b301")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected checksum-failed engine dir removed, err=%v", err)
	}

	// Reusing prepared upgrade dest (cleanupOnly=true) requires zero network calls and deletes replace_path.
	oldEng2 := filepath.Join(enginesDir, "llama-cpp-b250")
	if err := os.MkdirAll(oldEng2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldEng2, "engine-prepare.json"), []byte(`{"family":"llama-cpp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "eng-reuse", "kind": "engine", "title": "llama-b300", "source": "github",
		"source_url": srcURL, "expected_sha256": tarSHA,
		"family": "llama-cpp", "release_id": "b300", "upgrade": true, "replace_path": oldEng2,
	}); rpcErr != nil {
		t.Fatalf("Start eng-reuse: %+v", rpcErr)
	}
	if reuseRec := rec.waitFinished(t, "eng-reuse"); reuseRec.State != "done" {
		t.Fatalf("expected cleanupOnly reuse done, got %+v", reuseRec)
	}
	if _, err := os.Stat(oldEng2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected oldEng2 %q removed by cleanupOnly reuse, err=%v", oldEng2, err)
	}
	if _, err := os.Stat(filepath.Join(newEng, "engine-prepare.json")); err != nil {
		t.Fatalf("reused destination must remain intact: %v", err)
	}
}

func TestPureGoManagedVenvInstallAndUpgradeFailurePreservesDestination(t *testing.T) {
	isolatePureGoNoPythonEnv(t)
	t.Setenv(fakeUVHelperEnv, "1")
	t.Setenv(fakeUVModeEnv, "ok")

	stateDir := t.TempDir()
	rec := newDownloadEventRecorder()
	mgr := newDownloadManager(stateDir, NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir}), nil, rec.handle, os.Args[0], nil)
	t.Cleanup(mgr.Close)

	// 1. Fresh managed_venv install with PATH="" and no Python, using configured UVPath.
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "venv-new", "kind": "engine", "title": "vLLM", "source": "",
		"install_mode": "managed_venv", "family": "vllm", "release_id": "latest",
		"packages": []any{"vllm==0.31.0"},
	}); rpcErr != nil {
		t.Fatalf("Start venv-new: %+v", rpcErr)
	}
	if freshRec := rec.waitFinished(t, "venv-new"); freshRec.State != "done" {
		t.Fatalf("expected managed_venv fresh install done, got %+v", freshRec)
	}
	dest := filepath.Join(stateDir, "workspace", "engines", "vllm-latest")
	instDoc, err := readExistingJSONMap(filepath.Join(dest, "installation.json"))
	if err != nil || instDoc["version"] != "0.31.0" {
		t.Fatalf("unexpected fresh installation.json: %+v err=%v", instDoc, err)
	}

	// 2. Successful in-place --upgrade updates installation version to 0.32.0.
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "venv-upg-ok", "kind": "engine", "title": "vLLM", "source": "",
		"install_mode": "managed_venv", "family": "vllm", "release_id": "latest",
		"packages": []any{"vllm"}, "upgrade": true, "replace_path": dest,
	}); rpcErr != nil {
		t.Fatalf("Start venv-upg-ok: %+v", rpcErr)
	}
	if upgOK := rec.waitFinished(t, "venv-upg-ok"); upgOK.State != "done" {
		t.Fatalf("expected managed_venv upgrade done, got %+v", upgOK)
	}
	instDoc, err = readExistingJSONMap(filepath.Join(dest, "installation.json"))
	if err != nil || instDoc["version"] != "0.32.0" {
		t.Fatalf("expected upgraded installation version 0.32.0, got %+v err=%v", instDoc, err)
	}

	// 3. Failing in-place --upgrade reports uv stderr cause AND preserves destination (preserveDestination=true).
	marker := filepath.Join(dest, "keep-marker.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeUVModeEnv, "fail")
	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "venv-upg-fail", "kind": "engine", "title": "vLLM", "source": "",
		"install_mode": "managed_venv", "family": "vllm", "release_id": "latest",
		"packages": []any{"vllm==99.0.0"}, "upgrade": true, "replace_path": dest,
	}); rpcErr != nil {
		t.Fatalf("Start venv-upg-fail: %+v", rpcErr)
	}
	failRec := rec.waitFinished(t, "venv-upg-fail")
	msg, _ := failRec.Error["message"].(string)
	if failRec.State != "failed" || failRec.Error["code"] != "engine_install_failed" || !strings.Contains(msg, "No solution found for vllm==99.0.0") {
		t.Fatalf("unexpected failed venv upgrade record: %+v", failRec)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("preserveDestination violated on failed managed_venv upgrade: %v", err)
	}
}

func TestPureGoCancelMidDownloadCleansUpAndEmitsFinalEvent(t *testing.T) {
	isolatePureGoNoPythonEnv(t)
	rev := strings.Repeat("d", 40)
	streamActive := make(chan struct{}, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "2097152")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("A"), 16384))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case streamActive <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	rec := newDownloadEventRecorder()
	mgr := newDownloadManager(stateDir, NewReceiptStore(ReceiptStoreOptions{StateDir: stateDir}), nil, rec.handle, "", nil)
	mgr.httpClient = newMockProvisioningClient(t, srv)
	t.Cleanup(mgr.Close)

	if _, rpcErr := mgr.Start(map[string]any{
		"task_id": "dl-cancel-mid", "kind": "model", "title": "cancel-mid", "source": "huggingface",
		"source_url": "https://huggingface.co/org/repo/blob/" + rev + "/big.gguf",
		"out_name":   "big-cancel", "resume": false,
	}); rpcErr != nil {
		t.Fatalf("Start dl-cancel-mid: %+v", rpcErr)
	}
	select {
	case <-streamActive:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for mid-download stream")
	}

	cancelled, rpcErr := mgr.Cancel("dl-cancel-mid")
	if rpcErr != nil {
		t.Fatalf("Cancel: %+v", rpcErr)
	}
	if cancelled.State != "cancelled" || cancelled.FinishedAt == nil || cancelled.Error != nil {
		t.Fatalf("unexpected cancelled record: %+v", cancelled)
	}
	dest := filepath.Join(stateDir, "workspace", "models", "big-cancel")
	if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cancelled download dir %q removed, err=%v", dest, err)
	}
	events := rec.eventsFor("dl-cancel-mid")
	if len(events) == 0 || events[len(events)-1].State != "cancelled" || events[len(events)-1].FinishedAt == nil {
		t.Fatalf("expected final EventDownloadUpdated with state=cancelled, got %+v", events)
	}
}
