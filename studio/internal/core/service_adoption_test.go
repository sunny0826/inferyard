package core

import (
	"context"
	"errors"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/inferyard"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func newOwnerReopenService(t *testing.T, ws string, rec engineOwner, ticks func(int64) (int64, error)) *Service {
	t.Helper()
	must(t, writeEngineOwner(ownerPath(ws), rec))
	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	mustWriteJSON(t, settingsPath, UserSettings{WorkspaceRoot: &ws}, 0o600)
	return newTestService(t, Options{
		SettingsPath: settingsPath, ProcessStartTicks: ticks,
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if v, ok := cliVersionReply(args); ok {
				return v, nil
			}
			return inferyard.Execution{}, errors.New("unexpected CLI call")
		},
	})
}

func TestShutdownKeepsStandaloneAndReopenAdoptsThenStops(t *testing.T) {
	t.Setenv("ENGINE_HELPER", "1")
	port, workspace := freePort(t), t.TempDir()
	binary, err := os.Executable()
	must(t, err)
	s1 := engineService(t, workspace)
	st1, apiErr := s1.startFromStartup(Startup{
		Kind: "direct_process", Path: binary, Args: []string{"--host", "127.0.0.1", "--port", strconv.Itoa(port)},
		Family: "llama-cpp", Adapter: "prism_llama_server_v1", WorkingDirectory: filepath.Dir(binary),
		Endpoint: "http://127.0.0.1:" + strconv.Itoa(port), ModelPath: "/models/qwen.gguf", ModelName: "qwen.gguf",
		EngineName: "llama-cpp", ModelKind: "gguf", ContextSize: 8192,
	}, EngineOriginStandalone, "qwen-llama-8192")
	mustAPI(t, apiErr)
	st1 = pollEngine(t, s1, "running")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, s1.Shutdown(shutdownCtx))
	mustExist(t, ownerPath(workspace))
	if _, err := proctree.StartTicks(st1.Pid); err != nil {
		t.Fatalf("expected standalone process %d still alive after shutdown: %v", st1.Pid, err)
	}

	s2 := engineService(t, workspace)
	t.Cleanup(func() {
		ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_ = s2.ShutdownWithOptions(ctx, true)
	})
	if st2 := s2.Engine(); st2.State != "running" || !st2.Adopted || st2.Pid != st1.Pid || st2.Origin != EngineOriginStandalone ||
		st2.ModelName != "qwen.gguf" || st2.EngineName != "llama-cpp" || st2.Port != port {
		t.Fatalf("unexpected adopted standalone service: %+v", st2)
	}
	_, stopErr := s2.StopEngine()
	mustAPI(t, stopErr)
	pollEngine(t, s2, "stopped")
	assertOwnerGone(t, ownerPath(workspace))
	wait(t, func() bool { _, err := proctree.StartTicks(st1.Pid); return errors.Is(err, os.ErrNotExist) })
}

func TestAdoptionRefusedWhenIdentityUnreadable(t *testing.T) {
	s := newOwnerReopenService(t, t.TempDir(), engineOwner{
		PID: 4242, StartTicks: 123, Origin: EngineOriginStandalone, Family: "llama-cpp", Engine: "llama-cpp",
		Model: "/models/qwen.gguf", ModelName: "qwen.gguf", Endpoint: "http://127.0.0.1:48857", LogFile: "engine.log", Candidate: "qwen-llama-8192",
	}, func(int64) (int64, error) { return 0, os.ErrPermission })
	if got := s.Engine(); got.State != "orphaned" || got.Adopted || got.Error == nil || got.Error.Code != "service_identity_unreadable" {
		t.Fatalf("expected orphaned with service_identity_unreadable, got %+v", got)
	}
}

func TestExitedWhileAwayPersistsNoticeWithOOMHintAndDismiss(t *testing.T) {
	workspace := t.TempDir()
	mustWriteFile(t, filepath.Join(workspace, "logs", "engine-away.log"), []byte("loading model weights\nmetal buffer alloc failed: out of memory\nprocess exiting\n"), 0o600)
	s := newOwnerReopenService(t, workspace, engineOwner{
		PID: 999999, StartTicks: 123, Origin: EngineOriginStandalone, Family: "llama-cpp", Engine: "llama-cpp",
		Model: "/models/big.gguf", ModelName: "big.gguf", Port: 48999, ContextSize: 32768, GPULayers: ptr(32),
		Endpoint: "http://127.0.0.1:48999", LogFile: "engine-away.log", Candidate: "big-llama-32768",
	}, func(int64) (int64, error) { return 0, os.ErrNotExist })

	assertOwnerGone(t, ownerPath(workspace))
	if s.Engine().State != "stopped" {
		t.Fatalf("expected stopped state after dead standalone cleanup, got %+v", s.Engine())
	}
	notices := s.ExitedServiceNotices()
	if len(notices) == 0 {
		t.Fatal("expected ServiceExitNotice recorded for exited-while-away standalone service")
	}
	n := notices[0]
	if !n.WhileAway || n.Model != "big.gguf" || n.Engine != "llama-cpp" || n.Port != 48999 || n.ContextSize != 32768 ||
		n.ExitCode != nil || n.ExitedAt != "" || n.DetectedAt == "" || len(n.LogTail) < 2 || n.Hint != ExitHintOOM {
		t.Fatalf("unexpected notice fields: %+v", n)
	}
	must(t, s.DismissExitedServiceNotice())
	if got := s.ExitedServiceNotices(); len(got) != 0 {
		t.Fatalf("expected no notices after dismiss, got %+v", got)
	}
}
