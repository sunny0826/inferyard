package core

import (
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/inferyard"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

type ownerFixture struct {
	mu       sync.Mutex
	ticks    int64
	failure  error
	signals  []os.Signal
	onSignal func(os.Signal)
}

func (f *ownerFixture) read(int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failure != nil {
		return 0, f.failure
	}
	if f.ticks == 0 {
		return 0, os.ErrNotExist
	}
	return f.ticks, nil
}
func (f *ownerFixture) signal(_ int64, sig os.Signal) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, sig)
	if f.onSignal != nil {
		f.onSignal(sig)
	}
	return nil
}
func (f *ownerFixture) set(ticks int64, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ticks, f.failure = ticks, err
}
func (f *ownerFixture) sent() []os.Signal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]os.Signal(nil), f.signals...)
}

func ownerService(t *testing.T, f *ownerFixture) (*Service, string) {
	t.Helper()
	workspace := t.TempDir()
	path := ownerPath(workspace)
	record := engineOwner{PID: 4242, StartTicks: 123, Endpoint: "http://127.0.0.1:8080", LogFile: "engine.log", Candidate: "candidate-1"}
	if err := writeEngineOwner(path, record); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "settings.json")
	raw, _ := json.Marshal(UserSettings{WorkspaceRoot: &workspace})
	if err := os.WriteFile(settings, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(context.Background(), Options{
		SettingsPath: settings, ProcessStartTicks: f.read, SignalProcess: f.signal, OrphanStopTimeout: time.Millisecond,
		Execute: func(_ context.Context, _ string, args ...string) (inferyard.Execution, error) {
			if v, ok := version(args); ok {
				return v, nil
			}
			return inferyard.Execution{}, errors.New("unexpected CLI request")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Shutdown(context.Background()) })
	return s, path
}
func assertOwnerGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("owner record remains", err)
	}
}

func TestOrphanExplicitStopAndRecheck(t *testing.T) {
	for _, mode := range []string{"term", "kill", "reused-before-stop", "reused-after-term"} {
		t.Run(mode, func(t *testing.T) {
			f := &ownerFixture{ticks: 123}
			f.onSignal = func(sig os.Signal) {
				if mode == "term" || sig == os.Kill {
					f.ticks = 0
				}
				if mode == "reused-after-term" {
					f.ticks = 456
				}
			}
			s, path := ownerService(t, f)
			if s.Engine().State != "orphaned" || s.Engine().Pid != 4242 || len(f.sent()) != 0 {
				t.Fatal(s.Engine(), f.sent())
			}
			if mode == "reused-before-stop" {
				f.set(456, nil)
			}
			state, e := s.StopOrphanEngine()
			if e != nil || state.State != "stopping" && state.State != "stopped" {
				t.Fatal(state, e)
			}
			wait(t, func() bool { return s.Engine().State == "stopped" })
			assertOwnerGone(t, path)
			want := []os.Signal{syscall.SIGTERM}
			if mode == "kill" {
				want = append(want, os.Kill)
			}
			if mode == "reused-before-stop" {
				want = nil
			}
			if !reflect.DeepEqual(f.sent(), want) {
				t.Fatal(f.sent(), want)
			}
		})
	}
}

func TestConfigureEngineProcessInheritsHostEnvAndStripsLoaderInjection(t *testing.T) {
	workingDir := t.TempDir()
	t.Setenv("HF_ENDPOINT", "https://hf-mirror.com")
	t.Setenv("TOKENIZERS_PARALLELISM", "false")
	t.Setenv("MODEL_METADATA", `{"homepage":"https://models.example","contact":"ops@example.org"}`)
	t.Setenv("OPENAI_API_KEY", "sk-host-secret")
	t.Setenv("PGPASSWORD", "pg-secret")
	t.Setenv("HF_TOKEN", "hf_host_secret")
	t.Setenv("HTTPS_PROXY", "http://user:pa,ss;1'2@proxy.example.com:8080")
	t.Setenv("DYLD_INSERT_LIBRARIES", "/tmp/evil.dylib")
	t.Setenv("LD_PRELOAD", "/tmp/evil.so")
	t.Setenv("TMPDIR", "/var/folders/b6/bw1r91nj0qsgngw4gmnhtc940000gn/T/com.apple.testmanagerd")

	cmd := exec.Command("/bin/echo")
	err := configureEngineProcess(cmd, Startup{
		Local:            true,
		WorkingDirectory: workingDir,
		Environment: map[string]string{
			"CUDA_VISIBLE_DEVICES":  "0",
			"DYLD_INSERT_LIBRARIES": "/tmp/override.dylib",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(cmd.Env, "HF_ENDPOINT=https://hf-mirror.com") {
		t.Fatalf("expected HF_ENDPOINT in cmd.Env, got %v", cmd.Env)
	}
	if !slices.Contains(cmd.Env, "TOKENIZERS_PARALLELISM=false") {
		t.Fatalf("expected TOKENIZERS_PARALLELISM in cmd.Env, got %v", cmd.Env)
	}
	if !slices.Contains(cmd.Env, `MODEL_METADATA={"homepage":"https://models.example","contact":"ops@example.org"}`) {
		t.Fatalf("expected MODEL_METADATA in cmd.Env, got %v", cmd.Env)
	}
	if !slices.Contains(cmd.Env, "CUDA_VISIBLE_DEVICES=0") {
		t.Fatalf("expected CUDA_VISIBLE_DEVICES in cmd.Env, got %v", cmd.Env)
	}
	if runtime.GOOS != "windows" && !slices.Contains(cmd.Env, "TMPDIR=/tmp") {
		t.Fatalf("expected long TMPDIR clamped to /tmp for Unix domain sockets, got %v", cmd.Env)
	}
	for _, entry := range cmd.Env {
		if entry == "DYLD_INSERT_LIBRARIES=/tmp/evil.dylib" ||
			entry == "DYLD_INSERT_LIBRARIES=/tmp/override.dylib" ||
			entry == "LD_PRELOAD=/tmp/evil.so" ||
			entry == "OPENAI_API_KEY=sk-host-secret" ||
			entry == "PGPASSWORD=pg-secret" ||
			entry == "HF_TOKEN=hf_host_secret" ||
			entry == "HTTPS_PROXY=http://user:pa,ss;1'2@proxy.example.com:8080" {
			t.Fatalf("unexpected blocked/secret variable in cmd.Env: %s", entry)
		}
	}
}

func TestConfigureEngineProcessIsolatesLocalVLLMLoopbackIPC(t *testing.T) {
	workingDir := t.TempDir()
	t.Setenv("VLLM_HOST_IP", "")
	t.Setenv("GLOO_SOCKET_IFNAME", "")

	localVLLM := exec.Command("/bin/echo")
	if err := configureEngineProcess(localVLLM, Startup{
		Local:            true,
		Family:           "vllm",
		LANAccess:        false,
		WorkingDirectory: workingDir,
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(localVLLM.Env, "VLLM_HOST_IP=127.0.0.1") {
		t.Fatalf("expected VLLM_HOST_IP=127.0.0.1 for loopback vLLM, got %v", localVLLM.Env)
	}
	if runtime.GOOS == "darwin" && !slices.Contains(localVLLM.Env, "GLOO_SOCKET_IFNAME=lo0") {
		t.Fatalf("expected GLOO_SOCKET_IFNAME=lo0 on darwin, got %v", localVLLM.Env)
	}
	if runtime.GOOS == "linux" && !slices.Contains(localVLLM.Env, "GLOO_SOCKET_IFNAME=lo") {
		t.Fatalf("expected GLOO_SOCKET_IFNAME=lo on linux, got %v", localVLLM.Env)
	}

	customVLLM := exec.Command("/bin/echo")
	if err := configureEngineProcess(customVLLM, Startup{
		Local:            true,
		Family:           "vllm",
		LANAccess:        false,
		WorkingDirectory: workingDir,
		Environment: map[string]string{
			"VLLM_HOST_IP":       "127.0.0.2",
			"GLOO_SOCKET_IFNAME": "custom0",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(customVLLM.Env, "VLLM_HOST_IP=127.0.0.2") || !slices.Contains(customVLLM.Env, "GLOO_SOCKET_IFNAME=custom0") {
		t.Fatalf("expected explicit vLLM IPC env preserved, got %v", customVLLM.Env)
	}

	lanVLLM := exec.Command("/bin/echo")
	if err := configureEngineProcess(lanVLLM, Startup{
		Local:            true,
		Family:           "vllm",
		LANAccess:        true,
		WorkingDirectory: workingDir,
	}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(lanVLLM.Env, "VLLM_HOST_IP=127.0.0.1") {
		t.Fatalf("did not expect loopback VLLM_HOST_IP forced when LANAccess=true, got %v", lanVLLM.Env)
	}
}

func TestRefreshEngineTreeTracksPPIDWorkersWithoutProcessGroup(t *testing.T) {
	origTable := engineProcessTableFunc
	origGroup := engineProcessGroupReader
	origParent := engineProcessParentReader
	t.Cleanup(func() {
		engineProcessTableFunc = origTable
		engineProcessGroupReader = origGroup
		engineProcessParentReader = origParent
	})

	groupCalls := 0
	engineProcessGroupReader = func(int64) (int64, error) {
		groupCalls++
		return 0, os.ErrInvalid
	}
	engineProcessTableFunc = func() ([]engineProcessRow, error) {
		return []engineProcessRow{
			{pid: 100, parent: 1, group: 0},
			{pid: 200, parent: 100, group: 0},
			{pid: 300, parent: 200, group: 0},
			{pid: 400, parent: 1, group: 0},
		}, nil
	}
	engineProcessParentReader = func(pid int64) (int64, error) {
		switch pid {
		case 200:
			return 100, nil
		case 300:
			return 200, nil
		default:
			return 1, nil
		}
	}
	ticks := map[int64]int64{100: 10, 200: 20, 300: 30, 400: 40}
	s := &Service{
		identityReader: func(pid int64) (int64, error) {
			if v, ok := ticks[pid]; ok {
				return v, nil
			}
			return 0, os.ErrNotExist
		},
	}
	owner := engineOwner{Local: true, PID: 100, StartTicks: 10, ProcessGroup: 100}
	if err := s.refreshEngineTree(&owner, ""); err != nil {
		t.Fatalf("refreshEngineTree failed: %v", err)
	}
	if groupCalls != 0 {
		t.Fatalf("expected 0 group reader calls when group==0, got %d", groupCalls)
	}
	want := []engineProcessIdentity{{PID: 200, StartTicks: 20}, {PID: 300, StartTicks: 30}}
	if !reflect.DeepEqual(owner.Workers, want) {
		t.Fatalf("workers = %+v, want %+v", owner.Workers, want)
	}
}
