package desktop

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
)

const trayID = "inferyard-studio"

type TrayEngineState string

const (
	TrayEngineIdle     TrayEngineState = "idle"
	TrayEngineStarting TrayEngineState = "starting"
	TrayEngineRunning  TrayEngineState = "running"
	TrayEngineStopping TrayEngineState = "stopping"
	TrayEngineFailed   TrayEngineState = "failed"
	TrayEngineOrphaned TrayEngineState = "orphaned"
)

type TrayServiceSummary struct {
	ServiceID      string
	ModelName      string
	EngineName     string
	State          TrayEngineState
	Port           int
	Endpoint       string
	CopyEndpoint   string
	WebUIURL       string
	LANAccess      bool
	CanStop        bool
	OnCopyEndpoint func()
	OnOpenWebUI    func()
	OnViewService  func()
	OnStop         func()
}

type TrayDownloadSummary struct {
	ActiveCount   int
	ProgressPct   int
	PrimaryName   string
	OnOpenLibrary func()
}

type TrayBenchmarkSummary struct {
	RunningCount     int
	QueuedCount      int
	OnOpenBenchmarks func()
}

func (b TrayBenchmarkSummary) ActiveCount() int {
	return b.RunningCount + b.QueuedCount
}

type TrayEngineStatus struct {
	State          TrayEngineState
	ActiveCount    int
	ExitedCount    int
	Services       []TrayServiceSummary
	Downloads      TrayDownloadSummary
	Benchmarks     TrayBenchmarkSummary
	Tunnels        []TrayTunnelSummary
	OnOpenServices func()
}

func (s TrayEngineStatus) HasActive() bool {
	if s.ExitedCount > 0 || s.Downloads.ActiveCount > 0 || s.Benchmarks.ActiveCount() > 0 || len(s.Tunnels) > 0 || len(s.Services) > 0 {
		return true
	}
	switch s.State {
	case TrayEngineStarting, TrayEngineRunning, TrayEngineStopping, TrayEngineFailed, TrayEngineOrphaned:
		return true
	default:
		return s.ActiveCount > 0
	}
}

func trayUsesLeftClickRestore(goos string) bool {
	return goos == "windows"
}

// TrayWindow is the subset of mygo.Window used by TrayController.
type TrayWindow interface {
	Hide()
	Show()
	Restore()
	Focus()
	IsMinimized() bool
	IsVisible() bool
}

// TrayIcon is the subset of mygo.Tray used by TrayController.
type TrayIcon interface {
	SetMenu(*mygo.Menu)
	SetToolTip(string)
	SetTitle(string)
	SetIcon([]byte, bool) error
	Dark() bool
	OnAppearanceChange(func()) func()
	Destroy()
}

// TrayConfig configures a TrayController bound to a MyGo window and app lifecycle.
type TrayConfig struct {
	Window         *mygo.Window
	ToolTip        string
	InitialEnabled bool
	OnQuit         func()
	Logf           func(string, ...any)
}

func trayStatusFingerprint(s TrayEngineStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%d|%d|%t|", s.State, s.ActiveCount, s.ExitedCount, s.OnOpenServices != nil)
	fmt.Fprintf(&b, "dl:%d:%d:%s:%t|", s.Downloads.ActiveCount, s.Downloads.ProgressPct, s.Downloads.PrimaryName, s.Downloads.OnOpenLibrary != nil)
	fmt.Fprintf(&b, "bm:%d:%d:%t|", s.Benchmarks.RunningCount, s.Benchmarks.QueuedCount, s.Benchmarks.OnOpenBenchmarks != nil)
	for _, svc := range s.Services {
		fmt.Fprintf(&b, "svc:%s:%s:%s:%s:%d:%s:%s:%s:%t:%t:%t:%t:%t:%t|",
			svc.ServiceID, svc.ModelName, svc.EngineName, svc.State, svc.Port,
			svc.Endpoint, svc.CopyEndpoint, svc.WebUIURL, svc.LANAccess, svc.CanStop,
			svc.OnCopyEndpoint != nil, svc.OnOpenWebUI != nil, svc.OnViewService != nil, svc.OnStop != nil)
	}
	for _, tun := range s.Tunnels {
		fmt.Fprintf(&b, "tun:%s:%s:%s:%s:%t:%t|",
			tun.TunnelID, tun.NodeName, tun.ModelName, tun.LocalURL, tun.OnCopy != nil, tun.OnClose != nil)
	}
	return b.String()
}
