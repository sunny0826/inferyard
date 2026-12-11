package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"inferyard/internal/platforms"
	"inferyard/studio/internal/inferyard"
)

func newNoCLIDeviceService(t *testing.T, ws *string) (*Service, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s, err := New(ctx, Options{
		SettingsPath:  filepath.Join(t.TempDir(), "settings.json"),
		HostStatePath: filepath.Join(t.TempDir(), "host.json"),
	})
	must(t, err)
	t.Cleanup(func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutCancel()
		_ = s.ShutdownWithOptions(shutCtx, true)
	})
	s.mu.Lock()
	s.settings.WorkspaceRoot = ws
	s.mu.Unlock()
	return s, cancel
}

func assertDevicePreflightJSON(t *testing.T, raw []byte) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid device preflight JSON: %v", err)
	}
	if doc["kind"] != platforms.PreflightKind {
		t.Fatalf("expected kind %q, got %v", platforms.PreflightKind, doc["kind"])
	}
	hw, ok := doc["hardware"].(map[string]any)
	if !ok || hw["platform"] == nil || hw["platform"] == "" {
		t.Fatalf("expected populated hardware snapshot, got %v", doc["hardware"])
	}
	if _, ok := doc["platform_capabilities"].(map[string]any); !ok {
		t.Fatalf("expected platform_capabilities object, got %v", doc["platform_capabilities"])
	}
}

func TestRefreshDeviceSucceedsWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	s, _ := newNoCLIDeviceService(t, &ws)

	_, unsub, cursor := s.Bus.Subscribe()
	defer unsub()

	mustAPI(t, s.RefreshDevice())
	wait(t, func() bool {
		dev := s.Device()
		return !dev.Refreshing && (dev.CapturedAt != nil || dev.LastError != nil)
	})

	dev := s.Device()
	if dev.LastError != nil {
		t.Fatalf("expected nil device error without CLI, got %+v", dev.LastError)
	}
	if dev.CapturedAt == nil || len(dev.Snapshot) == 0 {
		t.Fatalf("expected populated snapshot and captured_at, got %+v", dev)
	}
	assertDevicePreflightJSON(t, dev.Snapshot)

	events, _, _ := s.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == "device.updated" }) {
		t.Fatalf("expected device.updated event on bus, got %+v", events)
	}
}

func TestRefreshDeviceSettingsIncompleteAndCancelledContext(t *testing.T) {
	sIncomplete, _ := newNoCLIDeviceService(t, nil)
	if apiErr := sIncomplete.RefreshDevice(); apiErr == nil || apiErr.Code != "conflict" || apiErr.Details["reason"] != "settings_incomplete" {
		t.Fatalf("expected settings_incomplete conflict, got %+v", apiErr)
	}

	started := make(chan struct{})
	restore := SetTestInspectDevice(func(ctx context.Context, _ platforms.InspectDeviceOptions) (*platforms.DeviceCheckExecution, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	t.Cleanup(restore)

	ws := t.TempDir()
	s, cancel := newNoCLIDeviceService(t, &ws)
	mustAPI(t, s.RefreshDevice())
	<-started
	cancel()

	wait(t, func() bool { return !s.Device().Refreshing })
	dev := s.Device()
	if dev.LastError == nil || dev.LastError.Code != "cancelled" {
		t.Fatalf("expected cancelled device error, got %+v", dev.LastError)
	}
}

func TestWizardExecuteDeviceCheckInspectedWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	mustMkdir(t, filepath.Join(ws, "models"))
	s, _ := newNoCLIDeviceService(t, &ws)

	_, unsub, cursor := s.Bus.Subscribe()
	defer unsub()
	outDir := filepath.Join(ws, "preflight", "device-inspected")
	cmd := "inferyard device-check --no-models-roots --disk-path " + quoteWizardArg(ws) + " --out " + quoteWizardArg(outDir) + " --json"
	res, apiErr := s.WizardExecute(context.Background(), WizardRequest{Command: cmd})
	mustAPI(t, apiErr)
	if res.ExitCode != inferyard.ExitComplete || res.Status != inferyard.Complete || len(res.Limitations) != 0 {
		t.Fatalf("expected complete/0, got %+v", res)
	}
	raw, err := os.ReadFile(filepath.Join(outDir, "device-preflight.json"))
	must(t, err)
	assertDevicePreflightJSON(t, raw)
	events, _, _ := s.Bus.After(cursor)
	if !slices.ContainsFunc(events, func(ev Event) bool { return ev.Type == "sync.reset" }) {
		t.Fatalf("expected sync.reset event after complete device-check, got %+v", events)
	}
	if _, dupErr := s.WizardExecute(context.Background(), WizardRequest{Command: cmd}); dupErr == nil || dupErr.Code != "conflict" || dupErr.Details["reason"] != "output_exists" {
		t.Fatalf("expected output_exists conflict on existing out dir, got %+v", dupErr)
	}
}

func TestWizardExecuteDeviceCheckBlockedAndCancelledWithoutCLI(t *testing.T) {
	ws := t.TempDir()
	mustMkdir(t, filepath.Join(ws, "models"))
	s, _ := newNoCLIDeviceService(t, &ws)

	blockedOut := filepath.Join(ws, "preflight", "device-blocked")
	res, apiErr := s.WizardExecute(context.Background(), WizardRequest{
		Command: "inferyard device-check --out " + quoteWizardArg(blockedOut),
	})
	mustAPI(t, apiErr)
	if res.ExitCode != inferyard.ExitBlocked || res.Status != inferyard.Blocked || !slices.Contains(res.Limitations, "no_local_model") {
		t.Fatalf("expected blocked/2 with no_local_model, got %+v", res)
	}
	raw, err := os.ReadFile(filepath.Join(blockedOut, "device-preflight.json"))
	must(t, err)
	assertDevicePreflightJSON(t, raw)

	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledOut := filepath.Join(ws, "preflight", "device-cancelled")
	if _, cancelErr := s.WizardExecute(cCtx, WizardRequest{
		Command: "inferyard device-check --no-models-roots --out " + quoteWizardArg(canceledOut),
	}); cancelErr == nil || cancelErr.Code != "cancelled" {
		t.Fatalf("expected cancelled ApiError, got %+v", cancelErr)
	}
	if _, statErr := os.Lstat(canceledOut); !os.IsNotExist(statErr) {
		t.Fatalf("cancelled device-check must not create out dir: %v", statErr)
	}
}

func TestWizardExecuteDeviceCheckParsesAllFlags(t *testing.T) {
	ws := t.TempDir()
	rootA, rootB := filepath.Join(ws, "models-a"), filepath.Join(ws, "models-b")
	modelPath := filepath.Join(rootA, "demo.gguf")
	outDir := filepath.Join(ws, "preflight", "device-flags")

	var captured platforms.InspectDeviceOptions
	restore := SetTestInspectDevice(func(_ context.Context, opts platforms.InspectDeviceOptions) (*platforms.DeviceCheckExecution, error) {
		captured = opts
		return &platforms.DeviceCheckExecution{
			ExitCode: 0, Status: "recommended", Completeness: "complete", EvidenceDir: opts.OutDir,
			Details: map[string]any{"kind": platforms.PreflightKind},
		}, nil
	})
	t.Cleanup(restore)

	s, _ := newNoCLIDeviceService(t, &ws)
	cmd := "inferyard device-check --models-root " + quoteWizardArg(rootA) + " --models-root " + quoteWizardArg(rootB) +
		" --disk-path " + quoteWizardArg(ws) + " --model " + quoteWizardArg(modelPath) + " --out " + quoteWizardArg(outDir) + " --json"
	res, apiErr := s.WizardExecute(context.Background(), WizardRequest{Command: cmd})
	mustAPI(t, apiErr)
	if res.ExitCode != 0 || res.Status != inferyard.Complete {
		t.Fatalf("expected complete/0, got %+v", res)
	}
	if !slices.Equal(captured.ModelsRoots, []string{rootA, rootB}) ||
		captured.DiskPath != ws || captured.ModelPath != modelPath || captured.OutDir != outDir || captured.NoModelsRoots {
		t.Fatalf("unexpected parsed options: %+v", captured)
	}

	winModel := `C:\Users\runner\models\demo.gguf`
	winOutDir := filepath.Join(ws, "preflight", "device-win-model")
	winCmd := "inferyard device-check --no-models-roots --model " + quoteWizardArg(winModel) + " --out " + quoteWizardArg(winOutDir) + " --json"
	winRes, winErr := s.WizardExecute(context.Background(), WizardRequest{Command: winCmd})
	mustAPI(t, winErr)
	if winRes.ExitCode != 0 || winRes.Status != inferyard.Complete || captured.ModelPath != winModel || captured.OutDir != winOutDir || !captured.NoModelsRoots {
		t.Fatalf("expected Windows backslash path preserved, got res=%+v opts=%+v", winRes, captured)
	}
}
