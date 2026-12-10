package core

import (
	"bufio"
	"context"
	"encoding/json"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/provisioning"
	"inferyard/studio/internal/inferyard"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newNoCLIW3aService(t *testing.T, ws string) *Service {
	t.Helper()
	missingCLI := filepath.Join(t.TempDir(), "missing-inferyard")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := New(ctx, Options{
		SettingsPath:  filepath.Join(t.TempDir(), "settings.json"),
		HostStatePath: filepath.Join(t.TempDir(), "host.json"),
		Execute: func(_ context.Context, bin string, _ ...string) (inferyard.Execution, error) {
			panic("unexpected CLI execution in pure-Go W3a path: " + bin)
		},
		ExecStream: func(_ context.Context, _ func(string), bin string, _ ...string) (inferyard.Execution, error) {
			panic("unexpected CLI stream execution in pure-Go W3a path: " + bin)
		},
	})
	must(t, err)
	t.Cleanup(func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = s.ShutdownWithOptions(shutCtx, true)
	})
	s.mu.Lock()
	s.settings.InferyardPath = ptr(missingCLI)
	if ws != "" {
		s.settings.WorkspaceRoot = ptr(ws)
	}
	s.mu.Unlock()
	if p := s.probe(s.userSettings()); p.Status != "not_found" {
		t.Fatalf("expected not_found CLI probe, got %+v", p)
	}
	return s
}

func TestW3aResolveModelURLAndDownloadFlowsWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	s := newNoCLIW3aService(t, ws)
	rev := strings.Repeat("a", 40)
	sha := strings.Repeat("b", 64)

	var seenResolve provisioning.ModelResolveOptions
	t.Cleanup(SetTestResolveModelURL(func(_ context.Context, opts provisioning.ModelResolveOptions) (map[string]any, error) {
		seenResolve = opts
		if opts.Kind == "directory" {
			return map[string]any{
				"definition": inferyard.ModelResolveDefinition, "kind": "directory", "platform": "huggingface",
				"repository": "org/repo", "revision": rev, "path": "",
				"pinned_url": "https://huggingface.co/org/repo/tree/" + rev, "download_url": "https://huggingface.co/org/repo/tree/" + rev,
				"filename": "repo", "bytes": int64(2048), "directory_assets": map[string]int64{"model.safetensors": 2048},
				"already_pinned": false, "model_requests_sent": 0,
			}, nil
		}
		pinned := "https://huggingface.co/org/repo/blob/" + rev + "/tiny.gguf"
		return map[string]any{
			"definition": inferyard.ModelResolveDefinition, "platform": "huggingface",
			"repository": "org/repo", "revision": rev, "path": "tiny.gguf",
			"pinned_url": pinned, "download_url": "https://huggingface.co/org/repo/resolve/" + rev + "/tiny.gguf",
			"filename": "tiny.gguf", "bytes": int64(1024), "already_pinned": false, "model_requests_sent": 0,
		}, nil
	}))

	resolved, apiErr := s.ResolveModelURL(context.Background(), "https://huggingface.co/org/repo/blob/main/tiny.gguf", "HF_TOKEN")
	mustAPI(t, apiErr)
	if resolved.Revision != rev || seenResolve.TokenEnv != "HF_TOKEN" || seenResolve.Kind != "" {
		t.Fatalf("unexpected resolve result=%+v opts=%+v", resolved, seenResolve)
	}
	dirResolved, apiErr := s.ResolveModelURL(context.Background(), "https://huggingface.co/org/repo/tree/main", "")
	mustAPI(t, apiErr)
	if dirResolved.Kind != "directory" || seenResolve.Kind != "directory" {
		t.Fatalf("unexpected directory resolve: %+v opts=%+v", dirResolved, seenResolve)
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if _, err := s.ResolveModelURL(cCtx, "https://huggingface.co/org/repo/blob/main/tiny.gguf", ""); err == nil || err.Code != "cancelled" {
		t.Fatalf("expected cancelled on pre-cancelled context, got %+v", err)
	}

	// Error mapping: PreparationError & ContractError.
	restorePrepErr := SetTestResolveModelURL(func(_ context.Context, _ provisioning.ModelResolveOptions) (map[string]any, error) {
		return nil, provisioning.NewPrepError("model_resolve_failed", 2, provisioning.FailureDetails("resolve", "auth_required"))
	})
	if _, err := s.ResolveModelURL(context.Background(), "https://huggingface.co/org/repo/blob/main/tiny.gguf", ""); err == nil ||
		err.Code != "cli_blocked" || !slices.Equal(err.Limitations, []string{"model_resolve_failed"}) || err.Details["failure_cause"] != "auth_required" {
		t.Fatalf("unexpected PreparationError mapping: %+v", err)
	}
	restorePrepErr()

	restoreContractErr := SetTestResolveModelURL(func(_ context.Context, _ provisioning.ModelResolveOptions) (map[string]any, error) {
		return nil, &evidence.ContractError{Field: "model_source", Reason: "polystrata only"}
	})
	if _, err := s.ResolveModelURL(context.Background(), "https://huggingface.co/org/repo/blob/main/tiny.gguf", ""); err == nil ||
		err.Code != "cli_blocked" || !slices.Equal(err.Limitations, []string{"invalid_input"}) || err.Details["field"] != "model_source" {
		t.Fatalf("unexpected ContractError mapping: %+v", err)
	}
	restoreContractErr()

	// CreateOrResolveModelDownload with progress callback, source.json fallback, cancel & resume retry.
	var acquireCalls atomic.Int32
	var sawResume atomic.Bool
	blockCancel := make(chan struct{})
	t.Cleanup(SetTestAcquireModel(func(ctx context.Context, opts provisioning.ModelAcquireOptions) (map[string]any, error) {
		n := acquireCalls.Add(1)
		if opts.Resume {
			sawResume.Store(true)
		}
		if n == 1 {
			if opts.OnProgress != nil {
				opts.OnProgress(provisioning.TransferProgress{
					Event: "transfer.progress", Stage: "downloading", DownloadedBytes: 512,
					TotalBytes: ptr(int64(1024)), BytesPerSecond: ptr(256.0),
				})
			}
			mustWriteFile(t, filepath.Join(opts.OutDir, "source.json"), []byte(`{"bytes":1024,"sha256":"`+sha+`"}`), 0o600)
			return map[string]any{}, nil
		}
		if n == 2 {
			mustWriteFile(t, filepath.Join(opts.OutDir, "tiny.gguf.part"), []byte("partial"), 0o600)
			close(blockCancel)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return map[string]any{"bytes": int64(1024), "sha256": sha}, nil
	}))

	_, unsub, cursor := s.Bus.Subscribe()
	defer unsub()
	task1, apiErr := s.CreateOrResolveModelDownload(context.Background(), CreateDownloadRequest{
		SourceUrl: "https://huggingface.co/org/repo/blob/main/tiny.gguf",
	}, "HF_TOKEN")
	mustAPI(t, apiErr)
	done1 := waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == task1.TaskId && d.State == "done" })
	if done1.Result == nil || done1.Result.Bytes != 1024 || done1.Result.Sha256 != sha {
		t.Fatalf("expected source.json fallback result, got %+v", done1)
	}
	evs, _, _ := s.Bus.After(cursor)
	if !slices.ContainsFunc(evs, func(ev Event) bool { return ev.Type == "download.progress" }) {
		t.Fatalf("expected download.progress event from ProgressCallback")
	}

	task2, apiErr := s.CreateModelDownload(CreateDownloadRequest{
		SourceUrl: "https://huggingface.co/org/repo/blob/" + rev + "/tiny.gguf", OutName: "cancel-me",
	}, "")
	mustAPI(t, apiErr)
	<-blockCancel
	_, apiErr = s.CancelDownload(task2.TaskId)
	mustAPI(t, apiErr)
	waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == task2.TaskId && d.State == "cancelled" })

	retried, apiErr := s.RetryDownload(task2.TaskId)
	mustAPI(t, apiErr)
	waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == retried.TaskId && d.State == "done" })
	if !sawResume.Load() {
		t.Fatal("expected RetryDownload with existing .part file to pass Resume=true")
	}
}

func TestW3aEnginePrepareAndManagedInstallWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	s := newNoCLIW3aService(t, ws)
	sha := strings.Repeat("c", 64)
	t.Cleanup(SetTestCheckEngine(func(_ context.Context, _ engines.CheckOptions) (*engines.CheckExecution, error) {
		return mockEngineCheckExecution("llama-cpp", nil), nil
	}))

	var attempts atomic.Int32
	t.Cleanup(SetTestPrepareEngine(func(_ context.Context, opts provisioning.EnginePrepareOptions) (map[string]any, error) {
		if opts.OnProgress != nil {
			opts.OnProgress(provisioning.TransferProgress{
				Event: "transfer.progress", Stage: "downloading", DownloadedBytes: 256, TotalBytes: ptr(int64(512)),
			})
		}
		if attempts.Add(1) == 1 {
			return nil, provisioning.NewPrepError("engine_checksum_mismatch", 2, provisioning.FailureDetails("verify", "engine_checksum_mismatch"))
		}
		bin := filepath.Join(opts.OutDir, "llama-server")
		mustWriteFile(t, bin, []byte("#!/bin/sh\n"), 0o755)
		return map[string]any{"engine": bin, "bytes": int64(512), "sha256": sha}, nil
	}))

	const engURL = "https://github.com/ggml-org/llama.cpp/releases/download/b12973/llama-b12973-bin-macos-arm64.tar.gz"
	t1, apiErr := s.CreateEngineDownload(engURL, "eng-test")
	mustAPI(t, apiErr)
	failed := waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == t1.TaskId && d.State == "failed" })
	if failed.Error == nil || failed.Error.Code != "cli_blocked" || !slices.Equal(failed.Error.Limitations, []string{"engine_checksum_mismatch"}) {
		t.Fatalf("unexpected engine prepare error: %+v", failed.Error)
	}
	t2, apiErr := s.RetryDownload(t1.TaskId)
	mustAPI(t, apiErr)
	done := waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == t2.TaskId && d.State == "done" })
	if done.EnginePath == nil || done.Result == nil || done.Result.Sha256 != sha {
		t.Fatalf("unexpected completed engine download: %+v", done)
	}
	if _, ok := readManagedEngineReceipt(done.OutDir); !ok {
		t.Fatal("expected managed engine receipt written after engine prepare")
	}

	// CreateManagedEngineInstall must not fail on missing CLI probe!
	platform := runtime.GOOS + "/" + runtime.GOARCH
	var managedReq *ManagedEngineInstallRequest
	for _, fam := range DefaultEngineCatalog().Families() {
		for _, rel := range fam.ReleasesForPlatform(platform, false) {
			for _, b := range rel.Builds {
				if b.CanManagedVenvInstallOn(platform) {
					managedReq = &ManagedEngineInstallRequest{Family: fam.ID, ReleaseID: rel.ID, BuildID: b.ID}
					break
				}
			}
			if managedReq != nil {
				break
			}
		}
		if managedReq != nil {
			break
		}
	}
	if managedReq != nil {
		origFindUV, origCmd := managedEngineFindUV, managedEngineCommandOutput
		t.Cleanup(func() { managedEngineFindUV, managedEngineCommandOutput = origFindUV, origCmd })
		fakeUV := filepath.Join(t.TempDir(), "uv")
		mustWriteFile(t, fakeUV, []byte("#!/bin/sh\n"), 0o755)
		managedEngineFindUV = func(_ context.Context, _ string) (string, bool) { return fakeUV, true }
		managedEngineCommandOutput = func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "venv" {
				mustWriteFile(t, managedEnginePython(args[len(args)-1]), []byte("py"), 0o755)
			}
			return []byte("ok"), nil
		}
		t.Cleanup(SetTestInitEngineInstallation(func(_ context.Context, opts engines.InitInstallationOptions) (*engines.InitInstallationExecution, error) {
			decl := map[string]any{
				"schema_version": 3, "definition": "local-engine-installation.v1", "family": opts.Family,
				"executable": opts.Executable, "working_directory": opts.WorkingDirectory,
				"runtime_roots": opts.RuntimeRoots, "environment": map[string]any{},
			}
			mustWriteJSON(t, opts.OutPath, decl, 0o600)
			return &engines.InitInstallationExecution{
				ExitCode: 0, Status: "prepared", Completeness: "complete", Limitations: []string{},
				Details: map[string]any{
					"definition": inferyard.LocalEngineInitDefinition, "out": opts.OutPath,
					"family": opts.Family, "installation": decl, "verified": true, "model_requests_sent": 0,
				},
			}, nil
		}))
		mTask, mErr := s.CreateManagedEngineInstall(context.Background(), *managedReq)
		mustAPI(t, mErr)
		waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == mTask.TaskId && d.State == "done" })
	}
}

func startConnectRecorderProxy(t *testing.T) (string, func() []string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	var mu sync.Mutex
	var targets []string
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				fields := strings.Fields(line)
				if len(fields) >= 2 && strings.EqualFold(fields[0], "CONNECT") {
					mu.Lock()
					targets = append(targets, fields[1])
					mu.Unlock()
				}
				_, _ = c.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"))
			}(conn)
		}
	}()
	take := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), targets...)
		targets = nil
		return out
	}
	return "http://" + ln.Addr().String(), take
}

func TestW3aStudioUseHFMirrorRoutesRealResolveAndAcquireThroughMirror(t *testing.T) {
	t.Setenv("HF_ENDPOINT", "")
	t.Setenv("INFERYARD_NO_SYSTEM_PROXY", "1")
	proxyURL, takeTargets := startConnectRecorderProxy(t)
	ws := t.TempDir()
	s := newNoCLIW3aService(t, ws)
	rev := strings.Repeat("d", 40)
	pinnedURL := "https://huggingface.co/org/repo/blob/" + rev + "/model.gguf"

	rawProxy, err := json.Marshal(proxyURL)
	must(t, err)
	_, apiErr := s.UpdateSettings(map[string]json.RawMessage{
		"download_proxy": rawProxy,
		"use_hf_mirror":  json.RawMessage("true"),
	})
	mustAPI(t, apiErr)

	// 1. ResolveModelURL with use_hf_mirror=true connects to hf-mirror.com:443.
	if _, rErr := s.ResolveModelURL(context.Background(), "https://huggingface.co/org/repo/blob/main/model.gguf", ""); rErr == nil {
		t.Fatal("expected ResolveModelURL to fail against 502 proxy")
	}
	if got := takeTargets(); !slices.Contains(got, "hf-mirror.com:443") || slices.Contains(got, "huggingface.co:443") {
		t.Fatalf("ResolveModelURL(mirror=true) targets = %v, want only hf-mirror.com:443", got)
	}

	// 2. CreateModelDownload with use_hf_mirror=true connects to hf-mirror.com:443.
	task, dErr := s.CreateModelDownload(CreateDownloadRequest{SourceUrl: pinnedURL, OutName: "mirror-model"}, "")
	mustAPI(t, dErr)
	waitDownloadState(t, s, func(d DownloadTask) bool { return d.TaskId == task.TaskId && d.State == "failed" })
	if got := takeTargets(); !slices.Contains(got, "hf-mirror.com:443") || slices.Contains(got, "huggingface.co:443") {
		t.Fatalf("CreateModelDownload(mirror=true) targets = %v, want only hf-mirror.com:443", got)
	}

	// 3. WizardExecute model acquire with use_hf_mirror=true connects to hf-mirror.com:443.
	wizOut := filepath.Join(ws, "wizard-mirror")
	_, _ = s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard model acquire --source " + pinnedURL + " --out " + wizOut + " --timeout-seconds 5",
	})
	if got := takeTargets(); !slices.Contains(got, "hf-mirror.com:443") || slices.Contains(got, "huggingface.co:443") {
		t.Fatalf("WizardExecute(mirror=true) targets = %v, want only hf-mirror.com:443", got)
	}

	// 4. Disabling use_hf_mirror routes ResolveModelURL back to huggingface.co:443.
	_, apiErr = s.UpdateSettings(map[string]json.RawMessage{"use_hf_mirror": json.RawMessage("false")})
	mustAPI(t, apiErr)
	if _, rErr := s.ResolveModelURL(context.Background(), "https://huggingface.co/org/repo/blob/main/model.gguf", ""); rErr == nil {
		t.Fatal("expected ResolveModelURL(mirror=false) to fail against 502 proxy")
	}
	if got := takeTargets(); !slices.Contains(got, "huggingface.co:443") || slices.Contains(got, "hf-mirror.com:443") {
		t.Fatalf("ResolveModelURL(mirror=false) targets = %v, want only huggingface.co:443", got)
	}
}
