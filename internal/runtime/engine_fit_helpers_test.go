package runtime

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

type efFakeServer struct {
	server      *httptest.Server
	mu          sync.Mutex
	engine      string
	servedModel string
	apiKey      string
	replyText   string
	delay       time.Duration
	busy        bool
	reqCount    int
}

func newEFFakeServer(t *testing.T, engine, servedModel, apiKey, replyText string) *efFakeServer {
	t.Helper()
	fs := &efFakeServer{
		engine:      engine,
		servedModel: servedModel,
		apiKey:      apiKey,
		replyText:   replyText,
	}
	fs.server = httptest.NewServer(http.HandlerFunc(fs.handle))
	t.Cleanup(fs.server.Close)
	return fs
}

func (f *efFakeServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	apiKey := f.apiKey
	engine := f.engine
	servedModel := f.servedModel
	replyText := f.replyText
	delay := f.delay
	busy := f.busy
	f.mu.Unlock()

	if apiKey != "" && r.Header.Get("Authorization") != "Bearer "+apiKey {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		return
	}
	switch r.URL.Path {
	case "/v1/models":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": servedModel}}})
	case "/props":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"build_info":"b11146-7fe450e19"}`))
	case "/version":
		w.Header().Set("Content-Type", "application/json")
		if engine == "mlx-lm" {
			_, _ = w.Write([]byte(`{"engine_fit_protocol":"mlx-lm.v1","version":"0.22.1"}`))
		} else {
			_, _ = w.Write([]byte(`{"version":"0.8.5"}`))
		}
	case "/metrics":
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		v := 0
		if busy {
			v = 1
		}
		switch engine {
		case "llama-cpp":
			_, _ = fmt.Fprintf(w, "llamacpp:requests_processing %d\nllamacpp:requests_deferred 0\n", v)
		case "mlx-lm":
			_, _ = fmt.Fprintf(w, "engine_fit:num_requests_running %d\nengine_fit:num_requests_waiting 0\nengine_fit:poisoned 0\n", v)
		default:
			_, _ = fmt.Fprintf(w, "vllm:num_requests_running{model_name=%q} %d\nvllm:num_requests_waiting{model_name=%q} 0\n", servedModel, v, servedModel)
		}
	case "/v1/chat/completions":
		f.mu.Lock()
		f.reqCount++
		f.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		if fl != nil {
			fl.Flush()
		}
		if delay > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
		}
		chunk1, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": replyText}, "finish_reason": nil}},
		})
		chunk2, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		})
		chunk3, _ := json.Marshal(map[string]any{
			"choices": []any{},
			"usage":   map[string]any{"prompt_tokens": 12, "completion_tokens": 5, "total_tokens": 17},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: %s\n\ndata: [DONE]\n\n", chunk1, chunk2, chunk3)
		if fl != nil {
			fl.Flush()
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func efWriteTestGGUF(t *testing.T, p string) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(1))
	k, v := "general.architecture", "llama"
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
	buf.WriteString(k)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(len(v)))
	buf.WriteString(v)
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func efWriteTestModelDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"model_type":"qwen2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.safetensors"), []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func efFakeBinding(engine, modelPath, system string, pid int, ticks int64, rawURL string) map[string]any {
	u, _ := url.Parse(rawURL)
	port, _ := strconv.Atoi(u.Port())
	addr := u.Hostname()
	modelSrc := "verified_startup_directory_identity"
	if engine == "llama-cpp" {
		modelSrc = "verified_startup_file_identity"
	}
	in := platforms.EngineFitServiceBindingInput{
		PID:              pid,
		StartTicks:       ticks,
		Origin:           rawURL,
		Address:          addr,
		Port:             port,
		ExecutableSHA256: strings.Repeat("a", 64),
		RawArgv:          []byte("fake-server\x00--model\x00" + modelPath + "\x00"),
		Engine:           engine,
		ModelPath:        modelPath,
		ModelDevice:      100,
		ModelInode:       200,
		ModelSource:      modelSrc,
		ListenerInode:    "123456",
	}
	if system == "Darwin" {
		in.HasCWD = true
		in.CWD = filepath.Dir(modelPath)
		in.ListenerInode = nil
		in.ListenerSource = "lsof:TCP:LISTEN:pid"
		in.ListenerIdentity = fmt.Sprintf("macos:tcp:%s:%d:pid:%d", addr, port, pid)
	} else if system == "Windows" {
		in.HasCWD = true
		in.CWD = filepath.Dir(modelPath)
		in.ListenerInode = nil
		in.ListenerSource = platforms.EngineFitWindowsListenerSource
		in.ListenerIdentity = fmt.Sprintf("windows:tcp:%s:%d:pid:%d", addr, port, pid)
		in.ProcessStartSource = platforms.EngineFitWindowsStartSource
	}
	if engine == "mlx-lm" {
		in.Extras = map[string]any{"entrypoint_sha256": strings.Repeat("b", 64)}
	}
	return platforms.EngineFitFormatServiceBinding(in)
}

func efFakeResourceSnapshot(system string, memAvail int64) map[string]any {
	scope := map[string]any{
		"processes":        "bound_pid_and_observed_live_descendants_via_proc_task_children",
		"rss":              "/proc/PID/stat:rss_pages; summed_shared_pages_may_be_counted_more_than_once",
		"cpu":              "/proc/PID/stat:utime+stime; cumulative_live_processes_excludes_exited_children",
		"memory_available": "/proc/meminfo:MemAvailable; host_not_model_attribution",
	}
	if system == "Darwin" {
		scope = map[string]any{
			"processes":        "bound_pid_and_observed_live_descendants_via_psutil_Process_children",
			"rss":              "psutil:Process.memory_info:rss_bytes; summed_shared_pages_may_be_counted_more_than_once",
			"cpu":              "psutil:Process.cpu_times:user+system_seconds; cumulative_live_processes_excludes_exited_children",
			"memory_available": "psutil:virtual_memory:available_bytes; host_not_model_attribution",
			"process_start":    "psutil:macos:raw_kernel_starttime:microseconds",
		}
	} else if system == "Windows" {
		scope = platforms.EngineFitWindowsScope()
	}
	return map[string]any{
		"memory_available_bytes":   memAvail,
		"process_tree_rss_bytes":   int64(128 * 1024 * 1024),
		"process_tree_cpu_seconds": 0.25,
		"process_count":            1,
		"scope":                    scope,
		"missing_reasons":          map[string]any{},
	}
}

func efFakeTempFn(system string) func(context.Context) ([]map[string]any, any) {
	return func(context.Context) ([]map[string]any, any) {
		if system == "Windows" {
			return []map[string]any{
				platforms.SensorSample(
					"windows-nvidia-temperature.v1", "engine_fit", nil, "temperature",
					"nvidia-smi:gpu:0:temperature.gpu", "celsius", "gpu_temperature_reported",
					52.0, 52.0, nil, 100, 120,
				),
			}, nil
		}
		if system == "Darwin" {
			return []map[string]any{
				platforms.SensorSample(
					"macos-smc.v1", "engine_fit", nil, "temperature",
					"AppleSMC:Tp01", "celsius", "smc_key_reported",
					48.5, 48.5, nil, 100, 120,
				),
			}, nil
		}
		return []map[string]any{
			platforms.SensorSample(
				"linux-sensors.v2", "engine_fit", nil, "temperature",
				"class/thermal/thermal_zone0/temp", "celsius", "thermal_zone_reported",
				int64(45000), 45.0, nil, 100, 120,
			),
		}, nil
	}
}

func efVerifyWithPythonIfAvailable(t *testing.T, targetPath string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		return
	}
	cliDir := filepath.Clean(filepath.Join(wd, "..", "..", "cli"))
	venvPy := filepath.Join(cliDir, ".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		venvPy = filepath.Join(cliDir, ".venv", "Scripts", "python.exe")
	}
	const script = `
import json, sys
from pathlib import Path
from inferyard.application.types import CommandRequest
from inferyard.application.engine_fit import execute
code, res = execute(CommandRequest("engine-fit verify", run=Path(sys.argv[1])))
print(json.dumps({"code": code, "status": res.status, "completeness": res.completeness, "kind": res.details.get("kind")}))
`
	var cmd *exec.Cmd
	if _, err := os.Stat(venvPy); err == nil {
		cmd = exec.Command(venvPy, "-B", "-c", script, targetPath)
	} else if uv, err := exec.LookPath("uv"); err == nil {
		cmd = exec.Command(uv, "run", "--frozen", "--project", cliDir, "python", "-B", "-c", script, targetPath)
	} else {
		return
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Python engine-fit verify failed on %s: %v\noutput=%s", targetPath, err, out)
	}
	var parsed map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out), &parsed); err != nil {
		t.Fatalf("unmarshal python verify output: %v\n%s", err, out)
	}
	if int(parsed["code"].(float64)) != 0 || parsed["status"] != "verified" {
		t.Fatalf("Python engine-fit verify rejected %s: %v", targetPath, parsed)
	}
}

func efLockPaths(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	return filepath.Join(dir, "host.lock"), filepath.Join(dir, "host.state.json")
}

func efFakeHostIdentity(system string) map[string]any {
	return map[string]any{
		"platform":           system,
		"architecture":       "arm64",
		"identity_source":    "test:host",
		"cpu_model":          "Test CPU",
		"logical_cpus":       8,
		"memory_total_bytes": int64(16) << 30,
		"sha256":             evidence.SHA256Bytes([]byte("test-host-" + system)),
	}
}
