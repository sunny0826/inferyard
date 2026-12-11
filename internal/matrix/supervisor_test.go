package matrix

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestMatrixSupervisorHelperServerProcess(t *testing.T) {
	if os.Getenv("INFERYARD_TEST_SUPERVISOR_SERVER") != "1" {
		return
	}
	port, _ := strconv.Atoi(os.Getenv("INFERYARD_TEST_SUPERVISOR_PORT"))
	if port <= 0 {
		for i := 1; i < len(os.Args); i++ {
			if os.Args[i] == "--port" && i+1 < len(os.Args) {
				port, _ = strconv.Atoi(os.Args[i+1])
			}
		}
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		os.Exit(2)
	}
	defer func() { _ = ln.Close() }()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"fake-served-model"}]}`))
	})
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

func TestMatrixSupervisorStartProbeAndCleanStop(t *testing.T) {
	stateDir := t.TempDir()
	sup, err := NewServiceSupervisor(stateDir, 10*time.Second)
	if err != nil {
		t.Fatalf("NewServiceSupervisor: %v", err)
	}
	defer sup.StopOwned()

	port, err := allocateFreeLoopbackPort()
	if err != nil {
		t.Fatalf("allocateFreeLoopbackPort: %v", err)
	}
	plan := map[string]any{
		"argv": []string{
			os.Args[0],
			"-test.run=^TestMatrixSupervisorHelperServerProcess$",
		},
		"environment": map[string]any{
			"INFERYARD_TEST_SUPERVISOR_SERVER": "1",
			"INFERYARD_TEST_SUPERVISOR_PORT":   strconv.Itoa(port),
		},
		"endpoint": fmt.Sprintf("http://127.0.0.1:%d", port),
		"family":   "llama-cpp",
	}
	ep, err := sup.StartAndWait(context.Background(), map[string]any{"plan": plan, "port": port})
	if err != nil {
		t.Fatalf("StartAndWait: %v", err)
	}
	if ep.ServedModel != "fake-served-model" || ep.ServerPID <= 0 || ep.StartTicks <= 0 {
		t.Fatalf("unexpected endpoint: %+v", ep)
	}
	if !processIdentityMatches(ep.ServerPID, ep.StartTicks) {
		t.Fatalf("expected live server process identity to match")
	}
	receiptPath := filepath.Join(stateDir, "services", ep.ServiceID, "receipt.json")
	if _, err := os.Stat(receiptPath); err != nil {
		t.Fatalf("missing receipt.json: %v", err)
	}
	if err := sup.Stop(ep.ServiceID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if processIdentityMatches(ep.ServerPID, ep.StartTicks) {
		t.Fatalf("expected server process pid=%d to be stopped", ep.ServerPID)
	}
}
