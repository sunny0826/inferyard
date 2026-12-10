package runtime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
)

func TestReviewHashFileAndStatFileIdenticalDeviceInode(t *testing.T) {
	dir := t.TempDir()
	aPath := filepath.Join(dir, "a.ninfer")
	bPath := filepath.Join(dir, "b.ninfer")
	if err := os.WriteFile(aPath, []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("beta"), 0o600); err != nil {
		t.Fatal(err)
	}
	aHash, err := config.HashFile(context.Background(), aPath, "")
	if err != nil {
		t.Fatalf("HashFile(a): %v", err)
	}
	aStat, err := StatFile(aPath)
	if err != nil {
		t.Fatalf("StatFile(a): %v", err)
	}
	bStat, err := StatFile(bPath)
	if err != nil {
		t.Fatalf("StatFile(b): %v", err)
	}
	if aHash.Device != aStat.Device || aHash.Inode != aStat.Inode {
		t.Fatalf("HashFile=(%d,%d) != StatFile=(%d,%d)", aHash.Device, aHash.Inode, aStat.Device, aStat.Inode)
	}
	if aHash.Device == 0 && aHash.Inode == 0 {
		t.Fatalf("expected non-zero native (Device, Inode) from HashFile")
	}
	if aHash.Device == bStat.Device && aHash.Inode == bStat.Inode {
		t.Fatalf("distinct files shared (Device, Inode)=(%d,%d)", aHash.Device, aHash.Inode)
	}
	if err := verifyLabModelArgument("ninfer", []string{aPath, "--port", "48991"}, dir, aHash); err != nil {
		t.Fatalf("verifyLabModelArgument same file failed: %v", err)
	}
	err = verifyLabModelArgument("ninfer", []string{bPath, "--port", "48991"}, dir, aHash)
	assertPreflightCode(t, err, "service_model_argument_mismatch")
}

func TestReviewLabPreflightExternalDLLDirectory(t *testing.T) {
	root := t.TempDir()
	labDir := filepath.Join(root, "lab")
	cudaBinDir := filepath.Join(root, "cuda-bin")
	if err := os.MkdirAll(labDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cudaBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	artID := bytes.Repeat([]byte{0xcd}, 16)
	components := map[string]any{"text": map[string]any{"config": map[string]any{"max_context": int64(4096)}}}
	modelPath, ledgerPath, modelSHA, modelBytes := buildTestNInferContainer(t, labDir, artID, components)

	writeFile := func(p string, data []byte) (string, int64) {
		if err := os.WriteFile(p, data, 0o755); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(data)
		return hex.EncodeToString(h[:]), int64(len(data))
	}
	enginePath := filepath.Join(labDir, "ninfer-serve.exe")
	tmplPath := filepath.Join(labDir, "chat.jinja")
	externalDLLPath := filepath.Join(cudaBinDir, "cudart64.dll")
	engSHA, engBytes := writeFile(enginePath, []byte("ninfer-bin"))
	tmplSHA, tmplBytes := writeFile(tmplPath, []byte("{{ messages }}"))
	dllSHA, dllBytes := writeFile(externalDLLPath, []byte("external-cuda-dll"))
	ledgerData, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	ledgerSHA := evidence.SHA256Bytes(ledgerData)

	libManifestPath := filepath.Join(labDir, "engine-sha256.json")
	libManifestRaw, _ := canonicaljson.MarshalCompact(map[string]any{"cudart64.dll": dllSHA})
	if err := os.WriteFile(libManifestPath, libManifestRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	args := []string{modelPath, "--host", "127.0.0.1", "--port", "48992"}
	cfg := map[string]any{
		"schema_version": int64(3),
		"endpoint": map[string]any{
			"url": "http://127.0.0.1:48992", "server_pid": int64(7200), "process_start_ticks": int64(990002),
		},
		"engine": map[string]any{
			"adapter":                  "ninfer",
			"backend":                  "cpu",
			"binary_path":              enginePath,
			"binary_sha256":            engSHA,
			"working_directory":        labDir,
			"runtime_library_manifest": libManifestPath,
			"startup_args":             []any{modelPath, "--host", "127.0.0.1", "--port", "48992"},
			"asset_manifest": []any{
				map[string]any{"role": "model", "path": modelPath, "sha256": modelSHA, "bytes": modelBytes},
				map[string]any{"role": "engine", "path": enginePath, "sha256": engSHA, "bytes": engBytes},
				map[string]any{"role": "template", "path": tmplPath, "sha256": tmplSHA, "bytes": tmplBytes},
				map[string]any{"role": "component_ledger", "path": ledgerPath, "sha256": ledgerSHA, "bytes": int64(len(ledgerData))},
				map[string]any{"role": "library", "path": externalDLLPath, "sha256": dllSHA, "bytes": dllBytes},
			},
		},
		"model": map[string]any{
			"kind": "ninfer", "local_path": modelPath, "sha256": modelSHA, "bytes": modelBytes,
			"component_ledger_path": ledgerPath, "template_path": tmplPath, "template_sha256": tmplSHA,
		},
		"conditions": map[string]any{"context_size": int64(4096), "allow_unknown_environment": true, "ac_online": true},
		"output":     map[string]any{"root": filepath.Join(root, "out"), "min_disk_bytes": int64(1024), "min_available_memory_bytes": int64(1024)},
	}
	opts := PreflightOptions{
		PlatformSystem:    "Windows",
		ProcessStartTicks: func(int) (int64, error) { return 990002, nil },
		InspectLiveProcess: func(pid int) (platforms.LiveProcessSnapshot, error) {
			return platforms.LiveProcessSnapshot{
				PID: pid, StartTicks: 990002, Executable: enginePath,
				Argv: append([]string{enginePath}, args...), CWD: labDir, SameUser: true,
			}, nil
		},
		VerifyListener: func(host string, port, rootPID int, _ bool) (int, string, error) {
			return rootPID, fmt.Sprintf("tcp://%s:%d/pid:%d", host, port, rootPID), nil
		},
		EnvironmentFn: func(context.Context, map[string]any) (map[string]any, error) {
			return map[string]any{"platform": "Windows", "ac_online": true, "mem_available_bytes": int64(4 * 1024 * 1024)}, nil
		},
		DiskFreeFn: func(string) (int64, error) { return 4 * 1024 * 1024, nil },
	}
	res, err := StaticPreflight(context.Background(), cfg, opts)
	if err != nil {
		t.Fatalf("StaticPreflight with external DLL dir failed: %v", err)
	}
	if res.RuntimeLibraryHashes["cudart64.dll"] != dllSHA {
		t.Fatalf("unexpected RuntimeLibraryHashes: %+v", res.RuntimeLibraryHashes)
	}
}

func TestReviewCancelledResidualPeriodicSamplesPreserveRequestID(t *testing.T) {
	env := setupPrismTestEnv(t, 0)
	lockPath := filepath.Join(env.lockDir, hostlock.LockFileName)
	statePath := filepath.Join(env.lockDir, hostlock.StateFileName)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var once sync.Once
	var delaySlots atomic.Bool
	env.server.onChat = func(w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n"))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		delaySlots.Store(true)
		once.Do(cancel)
		<-r.Context().Done()
		return true
	}
	env.server.onSlots = func() {
		if delaySlots.CompareAndSwap(true, false) {
			time.Sleep(260 * time.Millisecond)
		}
	}

	res := ExecuteSingleRun(ctx, SingleRunOptions{
		ConfigPath:     env.configPath,
		LockPath:       lockPath,
		StatePath:      statePath,
		PreflightFn:    env.mockPreflight(),
		SamplerFactory: mockMemorySampler,
		EnvironmentFn:  mockEnvSnapshot,
	})
	if res.ExitCode != 130 || res.EvidenceDir == nil {
		t.Fatalf("expected cancelled exit 130 with sealed evidence, got %+v", res)
	}

	// Locate the cancelled request_id from sealed events.jsonl.
	ev, err := evidence.LoadTrialEvidence(*res.EvidenceDir, evidence.LoadOptions{AllowUnsealed: false})
	if err != nil {
		t.Fatalf("LoadTrialEvidence: %v", err)
	}
	events, _, err := ev.Events()
	if err != nil {
		t.Fatalf("ev.Events: %v", err)
	}
	var cancelledReqID string
	for _, row := range events {
		if asString(row["event_type"]) == "request_finished" && asString(asMap(row["data"])["execution_state"]) == "cancelled" {
			cancelledReqID = asString(row["request_id"])
			break
		}
	}
	if cancelledReqID == "" {
		t.Fatal("expected cancelled request_finished event with request_id")
	}

	f, err := os.Open(filepath.Join(*res.EvidenceDir, "memory.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var residualRSS, residualMatching int
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var row map[string]any
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		if asString(row["metric_name"]) == "service_rss" && asString(row["phase"]) == "residual" {
			residualRSS++
			if asString(row["request_id"]) == cancelledReqID {
				residualMatching++
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if residualRSS < 2 {
		t.Fatalf("expected >= 2 cancelled residual service_rss rows, got %d", residualRSS)
	}
	if residualMatching != residualRSS {
		t.Fatalf("cancelled residual service_rss attribution = %d/%d for %q", residualMatching, residualRSS, cancelledReqID)
	}
}
