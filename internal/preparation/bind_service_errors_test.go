package preparation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func TestBindServiceErrorsTOCTOUAndSymlinkPaths(t *testing.T) {
	resTmp, _ := evidence.ResolvePathStrict(t.TempDir())
	exeResolved, _ := evidence.ResolvePathStrict(os.Args[0])
	port := bindTestFreePort(t)
	epURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	fix := bindTestBuildLlamaLocalFixture(t, resTmp, exeResolved, port, []string{
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", "$MODEL", "-c", "4096", "-ngl", "99", "--host", "127.0.0.1", "--port", "$PORT",
	})

	// Non-loopback endpoint -> ContractError, no outDir created.
	noWriteOut := filepath.Join(resTmp, "no-write-ep")
	if _, err := BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: os.Getpid(), Endpoint: "http://192.168.1.5:8080", OutDir: noWriteOut,
	}); err == nil {
		t.Fatal("expected non-loopback endpoint error")
	} else {
		var ce *evidence.ContractError
		if !errors.As(err, &ce) || ce.Field != "config.endpoint.url" {
			t.Fatalf("got %T (%v), want ContractError(config.endpoint.url)", err, err)
		}
	}
	if _, err := os.Stat(noWriteOut); !os.IsNotExist(err) {
		t.Fatalf("failed bind created output directory")
	}

	// Invalid PID -> invalid_input; existing dir & dangling symlink -> output_exists.
	_, err := BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: 0, Endpoint: epURL, OutDir: filepath.Join(resTmp, "bad-pid"),
	})
	bindTestAssertPrepErr(t, err, "invalid_input")

	existing := filepath.Join(resTmp, "existing-out")
	_ = os.MkdirAll(existing, 0o755)
	_, err = BindService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: os.Getpid(), Endpoint: epURL, OutDir: existing,
	})
	bindTestAssertPrepErr(t, err, "output_exists")
	if runtime.GOOS != "windows" {
		dangling := filepath.Join(resTmp, "dangling-out")
		if os.Symlink(filepath.Join(resTmp, "does-not-exist"), dangling) == nil {
			_, err = BindService(context.Background(), BindServiceOptions{
				CandidatePath: fix.candidatePath, PID: os.Getpid(), Endpoint: epURL, OutDir: dangling,
			})
			bindTestAssertPrepErr(t, err, "output_exists")
		}
	}

	// Real listener mismatch -> local_engine_listener_mismatch, no output dir written.
	wrongPort := bindTestFreePort(t)
	cmd, _, _ := bindTestStartHelper(t, "sleep", fix.workDir,
		"-test.run=^TestBindServiceHelperProcess$", "--",
		"-m", fix.modelPath, "-c", "4096", "-ngl", "99", "--host", "127.0.0.1", "--port", strconv.Itoa(port),
	)
	mismatchOut := filepath.Join(resTmp, "mismatch-out")
	_, err = BindLocalService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: cmd.Process.Pid,
		Endpoint: fmt.Sprintf("http://127.0.0.1:%d", wrongPort), OutDir: mismatchOut,
	})
	bindTestAssertPreflightErr(t, err, "local_engine_listener_mismatch")
	if _, sErr := os.Stat(mismatchOut); !os.IsNotExist(sErr) {
		t.Fatalf("listener mismatch must not create output directory")
	}

	// Deterministic TOCTOU, SameUser, community identity change, and symlink/.. paths.
	origTicks, origInspect := bindStartTicksFn, bindInspectLiveFn
	origListen, origWorkers := bindVerifyListenerFn, bindObserveWorkersFn
	t.Cleanup(func() {
		bindStartTicksFn, bindInspectLiveFn = origTicks, origInspect
		bindVerifyListenerFn, bindObserveWorkersFn = origListen, origWorkers
	})
	baseSnap := platforms.LiveProcessSnapshot{
		PID: 5555, StartTicks: 9001, Executable: exeResolved, CWD: fix.workDir, SameUser: true,
		Argv: []string{exeResolved, "-test.run=^TestBindServiceHelperProcess$", "--", "-m", fix.modelPath, "-c", "4096", "-ngl", "99", "--host", "127.0.0.1", "--port", strconv.Itoa(port)},
	}
	bindStartTicksFn = func(int) (int64, error) { return 9001, nil }
	bindVerifyListenerFn = func(h string, p, pid int, _ bool) (int, string, error) {
		return pid, fmt.Sprintf("tcp://%s:%d/pid:%d", h, p, pid), nil
	}
	bindObserveWorkersFn = func(int) ([]map[string]any, error) { return nil, nil }

	bindInspectLiveFn = func(int) (platforms.LiveProcessSnapshot, error) {
		s := baseSnap
		s.SameUser = false
		return s, nil
	}
	_, err = BindLocalService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: 5555, Endpoint: epURL, OutDir: filepath.Join(resTmp, "u-err"),
	})
	bindTestAssertPreflightErr(t, err, "local_engine_service_user_mismatch")

	calls := 0
	bindInspectLiveFn = func(int) (platforms.LiveProcessSnapshot, error) {
		calls++
		s := baseSnap
		if calls >= 2 {
			s.StartTicks = 9002
		}
		return s, nil
	}
	_, err = BindLocalService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: 5555, Endpoint: epURL, OutDir: filepath.Join(resTmp, "reuse-err"),
	})
	bindTestAssertPreflightErr(t, err, "local_engine_pid_reused")

	calls = 0
	bindInspectLiveFn = func(int) (platforms.LiveProcessSnapshot, error) {
		calls++
		s := baseSnap
		if calls >= 2 {
			s.CWD = resTmp
		}
		return s, nil
	}
	_, err = BindLocalService(context.Background(), BindServiceOptions{
		CandidatePath: fix.candidatePath, PID: 5555, Endpoint: epURL, OutDir: filepath.Join(resTmp, "mut-err"),
	})
	bindTestAssertPreflightErr(t, err, "local_engine_service_changed")

	commFix := bindTestBuildCommunityFixture(t, filepath.Join(resTmp, "comm"), []string{"--host", "127.0.0.1", "--port", "8080"}, 8080)
	tickCalls := 0
	bindStartTicksFn = func(int) (int64, error) {
		tickCalls++
		if tickCalls == 1 {
			return 100, nil
		}
		return 101, nil
	}
	bindInspectLiveFn = func(int) (platforms.LiveProcessSnapshot, error) {
		return platforms.LiveProcessSnapshot{PID: 5555, StartTicks: 100, Argv: []string{"llama-server", "--host", "127.0.0.1", "--port", "8080"}, SameUser: true}, nil
	}
	_, err = BindCommunityService(context.Background(), BindServiceOptions{
		CandidatePath: commFix.candidatePath, PID: 5555, Endpoint: "http://127.0.0.1:8080", OutDir: filepath.Join(resTmp, "comm-id"),
	})
	bindTestAssertPrepErr(t, err, "service_identity_changed")

	bindStartTicksFn = func(int) (int64, error) { return 100, nil }
	bindInspectLiveFn = func(int) (platforms.LiveProcessSnapshot, error) {
		return platforms.LiveProcessSnapshot{PID: 5555, StartTicks: 100, Argv: []string{"llama-server", "--host", "127.0.0.1", "--port", "9999"}, SameUser: true}, nil
	}
	_, err = BindCommunityService(context.Background(), BindServiceOptions{
		CandidatePath: commFix.candidatePath, PID: 5555, Endpoint: "http://127.0.0.1:8080", OutDir: filepath.Join(resTmp, "comm-args"),
	})
	bindTestAssertPrepErr(t, err, "startup_arguments_mismatch")

	// Symlink/.. and spaced path preservation (never TrimSpace, never collapse symlink/..),
	// plus re-binding an already-bound config.toml (replaces old binding_path/binding_sha256).
	if runtime.GOOS != "windows" {
		nested := filepath.Join(resTmp, "nested-target", "child")
		_ = os.MkdirAll(nested, 0o755)
		link := filepath.Join(resTmp, "dir-link")
		if err := os.Symlink(nested, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		bindStartTicksFn = func(int) (int64, error) { return 9001, nil }
		bindInspectLiveFn = func(int) (platforms.LiveProcessSnapshot, error) { return baseSnap, nil }
		rawOut := link + string(os.PathSeparator) + ".." + string(os.PathSeparator) + " spaced out "
		res, err := BindLocalService(context.Background(), BindServiceOptions{
			CandidatePath: fix.candidatePath, PID: 5555, Endpoint: epURL, OutDir: rawOut,
		})
		if err != nil {
			t.Fatalf("symlink/.. spaced out bind failed: %v", err)
		}
		wantResolvedOut := filepath.Join(resTmp, "nested-target", " spaced out ")
		if res["out"] != wantResolvedOut {
			t.Fatalf("out = %q, want %q", res["out"], wantResolvedOut)
		}
		// Re-bind from the already-bound config.toml via symlink/.. CandidatePath.
		rawCand := link + string(os.PathSeparator) + ".." + string(os.PathSeparator) + " spaced out " + string(os.PathSeparator) + "config.toml"
		rebindOut := filepath.Join(resTmp, "rebound")
		res2, err := BindService(context.Background(), BindServiceOptions{
			CandidatePath: rawCand, PID: 5555, Endpoint: epURL, OutDir: rebindOut,
		})
		if err != nil {
			t.Fatalf("re-bind via symlink/.. failed: %v", err)
		}
		if res2["candidate"] != filepath.Join(wantResolvedOut, "config.toml") {
			t.Fatalf("re-bind candidate = %q, want %q", res2["candidate"], filepath.Join(wantResolvedOut, "config.toml"))
		}
	}
}
