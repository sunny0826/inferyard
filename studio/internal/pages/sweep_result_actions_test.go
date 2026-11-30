package pages

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
)

func newIsolatedSweepService(t *testing.T) (*core.Service, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	raw, err := json.Marshal(map[string]any{"workspace_root": dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := core.New(ctx, core.Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	return svc, dir
}

func TestSweepResultCancelDuringBusyErrorEvictionAndReportRetry(t *testing.T) {
	svc, dir := newIsolatedSweepService(t)
	s := sweepLauncherState()
	s.service = svc
	rec := sweepResultFixture()
	s.sweeps = []core.SweepRecord{rec}

	// Cancel bypasses s.busy so prepare-phase cancellation is never dropped.
	s.busy = true
	s.sweepResultUI().cancellingID = ""
	s.cancelSweep(rec.ID)
	deadline := time.Now().Add(2 * time.Second)
	for s.sweepResultUI().cancellingID != "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.sweepResultUI().cancellingID != "" {
		t.Fatal("cancelSweep did not run/finish while s.busy was true")
	}

	// Opening an unreadable/missing sweep evicts stale cache and surfaces loadError.
	s.openSweep(rec.ID)
	if s.sweepResult.loadError == nil {
		t.Fatal("expected loadError for missing sweep on disk")
	}
	if len(s.sweeps) != 0 {
		t.Fatalf("stale sweep remained cached after LoadSweep failure: %d", len(s.sweeps))
	}
	ttErr := ui.NewTester(func(c *ui.Context) { s.sweepResultView(c) }, 1280, 900)
	ttErr.Frame()

	// Corrupt presets file fails cleanly on save without touching disk contents.
	presetPath := filepath.Join(dir, "service-presets.json")
	if err := os.WriteFile(presetPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if saved, confirm, errMsg := s.saveSweepItemAsPreset(rec, rec.Items[0], "best-abcdef12", false); saved || confirm || errMsg == "" {
		t.Fatalf("corrupt preset file should fail cleanly: saved=%v confirm=%v err=%q", saved, confirm, errMsg)
	}

	// Report retry preserves reportReturnSweepID.
	s.sweeps = []core.SweepRecord{rec}
	s.openSweepReport(rec.ID, rec.Items[0].ReportPath)
	if s.reportReturnSweepID != rec.ID {
		t.Fatalf("reportReturnSweepID = %q, want %q", s.reportReturnSweepID, rec.ID)
	}
	s.retryOpenedReport()
	if s.reportReturnSweepID != rec.ID {
		t.Fatalf("report retry dropped reportReturnSweepID: %q", s.reportReturnSweepID)
	}

	// Cancel during continuing stops the continue context cleanly without surfacing not_found.
	contCtx, contCancel := context.WithCancel(context.Background())
	s.sweepResultUI().continuingID = rec.ID
	s.sweepResultUI().continueCancel = contCancel
	s.failure = nil
	s.cancelSweep(rec.ID)
	if contCtx.Err() == nil {
		t.Fatal("cancelSweep did not cancel active continue context")
	}
	if s.failure != nil {
		t.Fatalf("cancelSweep during continue surfaced unexpected error: %v", s.failure)
	}

	// Stale refresh batch omitting newly opened sweep keeps the record reloaded from disk.
	s.ctx = context.Background()
	diskRec := rec
	diskRec.Items = []core.SweepItem{rec.Items[0]}
	sweepDir := filepath.Join(dir, "sweeps", diskRec.ID)
	if err := os.MkdirAll(sweepDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rawRec, err := json.Marshal(diskRec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sweepDir, "sweep.json"), rawRec, 0o600); err != nil {
		t.Fatal(err)
	}
	s.openSweep(diskRec.ID)
	s.applyRefreshBatch(refreshBatch{epoch: s.settingsSequence(), cliGen: s.appliedCLIGen, sweeps: []core.SweepRecord{}})
	if s.sweepResultUI().loadError != nil {
		t.Fatalf("unexpected loadError after stale list refresh: %v", s.sweepResultUI().loadError)
	}
	if _, ok := s.findSweepRecord(diskRec.ID); !ok {
		t.Fatal("reloaded sweep discarded after stale list refresh")
	}

	// User-entered literal "<model>" in service params drawer is quoted in POSIX preview while <auto-port> stays a placeholder.
	ps := sweepLauncherState()
	ps.serviceParams.model = "tiny.gguf"
	ps.serviceParams.engine = "llama.cpp"
	ps.serviceParams.portText = "8080"
	ps.serviceParams.extraArgsText = `--alias "<model>"`
	modelAsset, hasModel := ps.findModelAsset("tiny.gguf")
	previewCmd := ps.buildServiceParamsCommandPreview(modelAsset, hasModel, core.StandaloneStartRequest{Model: "tiny.gguf", Engine: "llama.cpp", ContextSize: 4096, Port: 8080})
	if !strings.Contains(previewCmd, `--alias '<model>'`) {
		t.Fatalf("literal <model> arg left unquoted in POSIX preview: %q", previewCmd)
	}
}
