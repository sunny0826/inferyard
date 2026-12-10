package platforms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func runPythonServiceDiscover(t *testing.T, cliDir string) (map[string]any, int) {
	t.Helper()
	var cmd *exec.Cmd
	venvBin := filepath.Join(cliDir, ".venv", "bin", "inferyard")
	if runtime.GOOS == "windows" {
		venvBin = filepath.Join(cliDir, ".venv", "Scripts", "inferyard.exe")
	}
	if info, err := os.Stat(venvBin); err == nil && !info.IsDir() {
		cmd = exec.Command(venvBin, "service", "discover")
		cmd.Dir = cliDir
	} else {
		uvPath, err := exec.LookPath("uv")
		if err != nil {
			t.Skip("neither cli/.venv inferyard nor uv found; skipping Python service discover parity test")
		}
		cmd = exec.Command(uvPath, "run", "--frozen", "--project", cliDir, "inferyard", "service", "discover")
		cmd.Dir = cliDir
	}

	out, err := cmd.Output()
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Skipf("python inferyard service discover unavailable (%v); skipping parity test", err)
		}
	}
	if exitCode != 0 && exitCode != 3 {
		t.Skipf("python inferyard service discover returned exit %d; skipping parity test (raw=%s)", exitCode, string(out))
	}

	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode python service discover output: %v\nraw=%s", err, string(out))
	}
	return doc, exitCode
}

func findServiceAndEndpoint(services []map[string]any, pid int, targetURL string) (map[string]any, map[string]any) {
	for _, svc := range services {
		gotPID, ok := strictInt(svc["pid"])
		if !ok || int(gotPID) != pid {
			continue
		}
		for _, ep := range asMapSlice(svc["endpoints"]) {
			if asString(ep["url"]) == targetURL {
				return svc, ep
			}
		}
	}
	return nil, nil
}

func TestServiceDiscoveryParityWithPython(t *testing.T) {
	cliDir := findRepoCLIDir(t)
	if cliDir == "" {
		t.Skip("cli/ directory not found")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"service":"strata","loaded":true,"max_context":16384}`))
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"parity-model-a"},{"id":"parity-model-b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	goExec, err := DiscoverServices(context.Background())
	if err != nil {
		t.Fatalf("Go DiscoverServices failed: %v", err)
	}
	pyDoc, pyExit := runPythonServiceDiscover(t, cliDir)

	if goExec.ExitCode != 0 && goExec.ExitCode != 3 {
		t.Fatalf("unexpected Go exit code %d: %+v", goExec.ExitCode, goExec)
	}
	for _, lim := range goExec.Limitations {
		if !validDiscoveryLimitation(lim) {
			t.Fatalf("Go emitted unknown limitation %q", lim)
		}
	}
	if pyExit == 0 && asString(pyDoc["status"]) != "discovered" {
		t.Fatalf("unexpected Python status for exit 0: %v", pyDoc["status"])
	}

	goDetails := normalizeViaJSON(t, goExec.Details).(map[string]any)
	pyDetails, ok := pyDoc["details"].(map[string]any)
	if !ok {
		t.Fatalf("missing Python details: %#v", pyDoc)
	}
	if !reflect.DeepEqual(goDetails["model_requests_sent"], pyDetails["model_requests_sent"]) {
		t.Fatalf("model_requests_sent mismatch: go=%#v py=%#v", goDetails["model_requests_sent"], pyDetails["model_requests_sent"])
	}

	myPID := os.Getpid()
	goSvc, goEp := findServiceAndEndpoint(asMapSlice(goDetails["services"]), myPID, srv.URL)
	pySvc, pyEp := findServiceAndEndpoint(asMapSlice(pyDetails["services"]), myPID, srv.URL)
	if goSvc == nil || goEp == nil {
		t.Fatalf("Go DiscoverServices did not find pid=%d url=%s", myPID, srv.URL)
	}
	if pySvc == nil || pyEp == nil {
		t.Fatalf("Python service discover did not find pid=%d url=%s", myPID, srv.URL)
	}

	if !reflect.DeepEqual(goSvc["process_name"], pySvc["process_name"]) {
		t.Errorf("process_name mismatch: go=%#v py=%#v", goSvc["process_name"], pySvc["process_name"])
	}
	if !reflect.DeepEqual(goSvc["process_start_ticks"], pySvc["process_start_ticks"]) {
		t.Errorf("process_start_ticks mismatch: go=%#v py=%#v", goSvc["process_start_ticks"], pySvc["process_start_ticks"])
	}
	if !reflect.DeepEqual(goEp, pyEp) {
		t.Errorf("endpoint payload mismatch:\n  go=%#v\n  py=%#v", goEp, pyEp)
	}

	if runtime.GOOS == "darwin" {
		pyLims := asStringSlice(pyDoc["limitations"])
		if goExec.ExitCode != pyExit || !reflect.DeepEqual(goExec.Limitations, pyLims) {
			t.Logf("note: live host limitations differed during parallel scan: go=(%d,%v) py=(%d,%v)",
				goExec.ExitCode, goExec.Limitations, pyExit, pyLims)
		}
	}
}
