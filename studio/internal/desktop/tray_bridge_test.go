package desktop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func int64Ptr(v int64) *int64 { return &v }

func TestQuantizeTrayProgressAndDownloads(t *testing.T) {
	cases := []struct {
		in, want int
	}{
		{-1, -1},
		{0, 0},
		{4, 0},
		{5, 5},
		{46, 45},
		{49, 45},
		{50, 50},
		{99, 95},
		{100, 100},
		{105, 100},
	}
	for _, tc := range cases {
		if got := QuantizeTrayProgress(tc.in); got != tc.want {
			t.Fatalf("QuantizeTrayProgress(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}

	openedLibrary := 0
	single := ProjectTrayDownloads([]core.DownloadTask{
		{TaskId: "done-1", State: "done", DisplayName: "OldModel", DownloadedBytes: 100, TotalBytes: int64Ptr(100)},
		{TaskId: "dl-1", State: "downloading", DisplayName: "Qwen3-8B-Q4_K_M", DownloadedBytes: 472, TotalBytes: int64Ptr(1000)},
	}, func() { openedLibrary++ })
	if single.ActiveCount != 1 || single.ProgressPct != 45 || single.PrimaryName != "Qwen3-8B-Q4_K_M" {
		t.Fatalf("unexpected single download summary: %+v", single)
	}
	if single.OnOpenLibrary == nil {
		t.Fatal("expected OnOpenLibrary callback")
	}
	single.OnOpenLibrary()
	if openedLibrary != 1 {
		t.Fatalf("openedLibrary = %d, want 1", openedLibrary)
	}

	multi := ProjectTrayDownloads([]core.DownloadTask{
		{TaskId: "dl-1", State: "downloading", DisplayName: "ModelA", DownloadedBytes: 500, TotalBytes: int64Ptr(1000)},
		{TaskId: "dl-2", State: "preparing", OutName: "ModelB"},
	}, nil)
	if multi.ActiveCount != 2 || multi.PrimaryName != "" || multi.ProgressPct != 50 {
		t.Fatalf("unexpected multi download summary: %+v", multi)
	}

	indeterminate := ProjectTrayDownloads([]core.DownloadTask{
		{TaskId: "dl-3", State: "queued", OutName: "EngineArchive"},
	}, nil)
	if indeterminate.ActiveCount != 1 || indeterminate.ProgressPct != -1 || indeterminate.PrimaryName != "EngineArchive" {
		t.Fatalf("unexpected indeterminate download summary: %+v", indeterminate)
	}
}

func TestProjectTrayBenchmarks(t *testing.T) {
	openedBenchmarks := 0
	summary := ProjectTrayBenchmarks([]core.RunTask{
		{TaskId: "t1", State: "running"},
		{TaskId: "t2", State: "queued", Queued: true},
		{TaskId: "t3", State: "running", Queued: true},
		{TaskId: "t4", State: "done"},
		{TaskId: "t5", State: "cancelled"},
		{TaskId: "t6", State: "failed"},
	}, func() { openedBenchmarks++ })
	if summary.RunningCount != 1 || summary.QueuedCount != 2 || summary.ActiveCount() != 3 {
		t.Fatalf("unexpected benchmark summary: %+v", summary)
	}
	if summary.OnOpenBenchmarks == nil {
		t.Fatal("expected OnOpenBenchmarks callback")
	}
	summary.OnOpenBenchmarks()
	if openedBenchmarks != 1 {
		t.Fatalf("openedBenchmarks = %d, want 1", openedBenchmarks)
	}
}

func TestProjectTrayServicesActionsAndBenchmarkLock(t *testing.T) {
	var (
		mu       sync.Mutex
		copied   string
		openedUI string
		navPage  string
	)
	openedCh := make(chan string, 1)
	opts := TrayBridgeOptions{
		OnNavigate:     func(page string) { mu.Lock(); navPage = page; mu.Unlock() },
		WriteClipboard: func(text string) { mu.Lock(); copied = text; mu.Unlock() },
		OpenExternal: func(rawURL string) error {
			openedCh <- rawURL
			return nil
		},
	}

	services := []core.EngineState{
		{
			ServiceID:  "svc-llama",
			ModelName:  "Qwen3-8B",
			EngineName: "llama.cpp",
			Family:     "llama-cpp",
			State:      "running",
			Port:       8081,
			Endpoint:   "http://0.0.0.0:8081",
			LANAccess:  true,
		},
		{
			ServiceID:  "svc-mlx",
			ModelName:  "SmolLM2",
			EngineName: "mlx-lm",
			Family:     "mlx-lm",
			State:      "running",
			Port:       8082,
			Endpoint:   "http://127.0.0.1:8082",
		},
		{
			ServiceID:  "svc-omlx",
			ModelName:  "Qwen3-4B-4bit",
			EngineName: "oMLX",
			Family:     "omlx",
			State:      "running",
			Port:       8000,
			Endpoint:   "http://0.0.0.0:8000",
			LANAccess:  true,
		},
	}

	status := projectTrayServices(core.EngineState{}, services, 0, nil, opts)
	if len(status.Services) != 3 || status.ActiveCount != 3 || status.State != TrayEngineRunning {
		t.Fatalf("unexpected projected services: %+v", status)
	}
	llama := status.Services[0]
	if llama.CopyEndpoint != "http://0.0.0.0:8081" || llama.WebUIURL != "http://127.0.0.1:8081" || !llama.CanStop {
		t.Fatalf("unexpected llama service projection: %+v", llama)
	}
	mlx := status.Services[1]
	if mlx.WebUIURL != "" || mlx.OnOpenWebUI != nil {
		t.Fatalf("mlx-lm should not expose WebUIURL, got %+v", mlx)
	}
	omlx := status.Services[2]
	if omlx.WebUIURL != "http://127.0.0.1:8000/admin" || omlx.OnOpenWebUI == nil {
		t.Fatalf("omlx should expose /admin WebUIURL, got %+v", omlx)
	}

	llama.OnCopyEndpoint()
	llama.OnViewService()
	llama.OnOpenWebUI()
	select {
	case openedUI = <-openedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OpenExternal")
	}
	mu.Lock()
	gotCopied, gotNav := copied, navPage
	mu.Unlock()
	if gotCopied != "http://0.0.0.0:8081" || gotNav != "services" || openedUI != "http://127.0.0.1:8081" {
		t.Fatalf("unexpected callbacks: copied=%q nav=%q openedUI=%q", gotCopied, gotNav, openedUI)
	}

	locked := projectTrayServices(core.EngineState{}, services, 1, nil, opts)
	for _, svc := range locked.Services {
		if svc.CanStop {
			t.Fatalf("service %s should have CanStop=false while benchmark task is active", svc.ServiceID)
		}
	}
}

func TestProjectTrayTunnelsAndBridgeEvents(t *testing.T) {
	closedID := ""
	copiedURL := ""
	tunnels := projectTrayTunnelsWithClipboard([]remote.TunnelInfo{{
		TunnelID:  "tun-1",
		NodeName:  "Workstation",
		ModelName: "DeepSeek-R1",
		LocalURL:  "http://127.0.0.1:18001/v1",
	}}, func(id string) *core.ApiError {
		closedID = id
		return nil
	}, func(text string) {
		copiedURL = text
	})
	if len(tunnels) != 1 {
		t.Fatalf("len(tunnels) = %d, want 1", len(tunnels))
	}
	tunnels[0].OnCopy()
	tunnels[0].OnClose()
	if copiedURL != "http://127.0.0.1:18001/v1" || closedID != "tun-1" {
		t.Fatalf("unexpected tunnel callbacks: copied=%q closed=%q", copiedURL, closedID)
	}

	for _, evType := range []string{
		"engine.state",
		"services.state",
		"service.exit",
		"service.exited",
		"service.exit_notice_cleared",
		"node.tunnel.updated",
		"download.state",
		"download.progress",
		"run.state",
		"sync.reset",
	} {
		if !trayStatusEvents([]core.Event{{Type: evType}}) {
			t.Fatalf("trayStatusEvents should subscribe to %q", evType)
		}
	}
	if trayStatusEvents([]core.Event{{Type: "unrelated.event"}}) {
		t.Fatal("trayStatusEvents matched unrelated event")
	}

	tempDir := t.TempDir()
	workspaceDir := filepath.Join(tempDir, "workspace")
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	settingsPath := filepath.Join(tempDir, "settings.json")
	rawSettings, _ := json.Marshal(map[string]any{"workspace_root": workspaceDir})
	if err := os.WriteFile(settingsPath, rawSettings, 0o600); err != nil {
		t.Fatalf("write isolated settings: %v", err)
	}
	noticeData, _ := json.Marshal([]core.ServiceExitNotice{{
		ID:        "exit-1",
		ServiceID: "svc-crashed",
		Model:     "Qwen3-32B",
	}})
	if err := os.WriteFile(filepath.Join(workspaceDir, "service-exit-notices.json"), noticeData, 0o600); err != nil {
		t.Fatalf("write isolated exit notices: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc, err := core.New(ctx, core.Options{
		SettingsPath:  settingsPath,
		HostStatePath: filepath.Join(tempDir, "host-state.json"),
	})
	if err != nil {
		t.Fatalf("core.New: %v", err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	icon := &fakeTrayIcon{}
	win := &fakeTrayWindow{visible: true}
	statuses := make(chan TrayEngineStatus, 8)
	controller := newTrayController(trayHooks{
		win:        win,
		createTray: func(func(), func()) (TrayIcon, error) { return icon, nil },
		refreshMenu: func(target TrayIcon, status TrayEngineStatus, onShow, onQuit func()) {
			target.SetMenu(buildTrayMenu(status, onShow, onQuit))
			select {
			case statuses <- status:
			default:
			}
		},
	}, false)
	defer controller.Close()

	StartTrayStatusBridgeWithOptions(ctx, svc, controller, TrayBridgeOptions{
		OnNavigate: func(string) {},
	})
	select {
	case got := <-statuses:
		if got.ExitedCount != 1 || got.Downloads.ProgressPct != -1 || got.OnOpenServices == nil {
			t.Fatalf("unexpected bridge initial snapshot: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial tray bridge render")
	}

	if err := svc.DismissExitedServiceNoticeByID("exit-1"); err != nil {
		t.Fatalf("dismiss notice: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		icon.mu.Lock()
		destroyed := icon.destroyed
		icon.mu.Unlock()
		if destroyed == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	icon.mu.Lock()
	destroyed := icon.destroyed
	icon.mu.Unlock()
	if destroyed != 1 {
		t.Fatalf("expected temporary tray cleanup after clearing sole exit notice, destroyed=%d", destroyed)
	}
}

func TestConcurrentRunningServiceAndExitedAlertCoexist(t *testing.T) {
	status := TrayEngineStatus{
		State:       TrayEngineRunning,
		ActiveCount: 1,
		ExitedCount: 1,
		Services: []TrayServiceSummary{{
			ServiceID: "svc-b",
			ModelName: "Qwen3-8B",
			State:     TrayEngineRunning,
			Port:      8080,
		}},
		Downloads:      TrayDownloadSummary{ProgressPct: -1},
		OnOpenServices: func() {},
	}
	if badge := trayBadgeForStatus(status); badge != TrayBadgeDanger {
		t.Fatalf("badge = %v, want TrayBadgeDanger when ExitedCount > 0 alongside running service", badge)
	}
	menu := buildTrayMenu(status, func() {}, func() {})
	items := menu.Items()
	if len(items) < 2 || items[0].Label != l10n.TR("tray.exited.alert") || items[1].Label != "Qwen3-8B" {
		t.Fatalf("expected both exited alert and running service in menu, got %+v", items)
	}
	tip := trayToolTip(status)
	if !strings.Contains(tip, "Qwen3-8B") || !strings.Contains(tip, l10n.TRf("tray.tooltip.exited_line", "count", 1)) {
		t.Fatalf("expected tooltip to contain both running service and exited alert, got %q", tip)
	}
}
