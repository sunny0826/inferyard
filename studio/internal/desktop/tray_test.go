package desktop

import (
	"image/color"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"inferyard/studio/internal/l10n"
)

type fakeTrayWindow struct {
	mu        sync.Mutex
	visible   bool
	minimized bool
	hideCalls int
	showCalls int
	focusCall int
}

func (w *fakeTrayWindow) Hide() {
	w.mu.Lock()
	w.visible = false
	w.hideCalls++
	w.mu.Unlock()
}

func (w *fakeTrayWindow) Show() {
	w.mu.Lock()
	w.visible = true
	w.showCalls++
	w.mu.Unlock()
}

func (w *fakeTrayWindow) Restore() {
	w.mu.Lock()
	w.minimized = false
	w.mu.Unlock()
}

func (w *fakeTrayWindow) Focus() {
	w.mu.Lock()
	w.focusCall++
	w.mu.Unlock()
}

func (w *fakeTrayWindow) IsMinimized() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.minimized
}

func (w *fakeTrayWindow) IsVisible() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.visible
}

type fakeTrayIcon struct {
	mu             sync.Mutex
	dark           bool
	destroyed      int
	appearanceFn   func()
	appearanceOffs int
	iconCalls      int
	lastPNG        []byte
	lastTemplate   bool
	titleCalls     int
	lastTitle      string
	toolTipCalls   int
	lastToolTip    string
	menuCalls      int
	lastMenu       *mygo.Menu
}

func (f *fakeTrayIcon) SetMenu(m *mygo.Menu) {
	f.mu.Lock()
	f.menuCalls++
	f.lastMenu = m
	f.mu.Unlock()
}

func (f *fakeTrayIcon) SetToolTip(tip string) {
	f.mu.Lock()
	f.toolTipCalls++
	f.lastToolTip = tip
	f.mu.Unlock()
}

func (f *fakeTrayIcon) SetTitle(title string) {
	f.mu.Lock()
	f.titleCalls++
	f.lastTitle = title
	f.mu.Unlock()
}

func (f *fakeTrayIcon) SetIcon(pngBytes []byte, template bool) error {
	f.mu.Lock()
	f.iconCalls++
	f.lastPNG = append([]byte(nil), pngBytes...)
	f.lastTemplate = template
	f.mu.Unlock()
	return nil
}

func (f *fakeTrayIcon) Dark() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dark
}

func (f *fakeTrayIcon) setDarkAndNotify(dark bool) {
	f.mu.Lock()
	f.dark = dark
	fn := f.appearanceFn
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (f *fakeTrayIcon) OnAppearanceChange(fn func()) func() {
	f.mu.Lock()
	f.appearanceFn = fn
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		f.appearanceOffs++
		f.appearanceFn = nil
		f.mu.Unlock()
	}
}

func (f *fakeTrayIcon) Destroy() {
	f.mu.Lock()
	f.destroyed++
	f.mu.Unlock()
}

func TestTrayUsesLeftClickRestore(t *testing.T) {
	if !trayUsesLeftClickRestore("windows") {
		t.Fatal("windows should register left-click window restore")
	}
	for _, goos := range []string{"darwin", "linux", "freebsd"} {
		if trayUsesLeftClickRestore(goos) {
			t.Fatalf("%s must not register OnClick (breaks single-click menu opening)", goos)
		}
	}
}

func TestTrayControllerAppearanceZeroTitleAndDeduplication(t *testing.T) {
	restoreLocale := l10n.SetTestLocale(l10n.LanguageEn)
	defer restoreLocale()

	icon := &fakeTrayIcon{dark: false}
	win := &fakeTrayWindow{visible: true}
	c := newTrayController(trayHooks{
		win:        win,
		createTray: func(func(), func()) (TrayIcon, error) { return icon, nil },
		refreshMenu: func(target TrayIcon, status TrayEngineStatus, onShow, onQuit func()) {
			target.SetMenu(buildTrayMenu(status, onShow, onQuit))
		},
	}, true)

	if !icon.lastTemplate || icon.lastTitle != "" || icon.menuCalls != 1 {
		t.Fatalf("unexpected initial idle render: template=%v title=%q menuCalls=%d", icon.lastTemplate, icon.lastTitle, icon.menuCalls)
	}

	// Streaming download progress within the same 5% step must be deduplicated (no native menu flicker).
	dl45 := TrayEngineStatus{
		State:     TrayEngineIdle,
		Downloads: TrayDownloadSummary{ActiveCount: 1, ProgressPct: 45, PrimaryName: "Qwen3-8B"},
	}
	c.UpdateStatus(dl45)
	c.UpdateStatus(dl45)
	c.UpdateStatus(dl45)
	if icon.menuCalls != 2 || icon.iconCalls != 2 {
		t.Fatalf("expected deduplicated renders (2 total), got menuCalls=%d iconCalls=%d", icon.menuCalls, icon.iconCalls)
	}
	if icon.lastTemplate || icon.lastTitle != "" {
		t.Fatalf("active status must use template=false and empty title, got template=%v title=%q", icon.lastTemplate, icon.lastTitle)
	}
	lightImg := decodeTrayPNG(t, icon.lastPNG)
	if got := pixelNRGBA(lightImg, 10, 14); got != (color.NRGBA{R: 17, G: 24, B: 39, A: 255}) {
		t.Fatalf("light appearance ink = %+v, want dark ink", got)
	}

	// Theme switch via OnAppearanceChange immediately re-renders foreground ink.
	icon.setDarkAndNotify(true)
	if icon.iconCalls != 3 {
		t.Fatalf("expected appearance change re-render, got iconCalls=%d", icon.iconCalls)
	}
	darkImg := decodeTrayPNG(t, icon.lastPNG)
	if got := pixelNRGBA(darkImg, 10, 14); got != (color.NRGBA{R: 248, G: 250, B: 252, A: 255}) {
		t.Fatalf("dark appearance ink = %+v, want light ink", got)
	}

	// Advancing to the next 5% bucket triggers a render.
	dl50 := dl45
	dl50.Downloads.ProgressPct = 50
	c.UpdateStatus(dl50)
	if icon.menuCalls != 4 {
		t.Fatalf("expected render on 50%% bucket, got menuCalls=%d", icon.menuCalls)
	}

	// RefreshLocale forces a full re-render even when status is unchanged.
	restoreZh := l10n.SetTestLocale(l10n.LanguageZhHans)
	defer restoreZh()
	c.RefreshLocale()
	if icon.menuCalls != 5 {
		t.Fatalf("RefreshLocale should force re-render, got menuCalls=%d", icon.menuCalls)
	}

	c.Close()
	if icon.appearanceOffs != 1 || icon.destroyed != 1 {
		t.Fatalf("Close should detach appearance listener and destroy tray: offs=%d destroyed=%d", icon.appearanceOffs, icon.destroyed)
	}
}

func TestBuildTrayMenuLayeredSectionsAndActions(t *testing.T) {
	restoreLocale := l10n.SetTestLocale(l10n.LanguageEn)
	defer restoreLocale()

	// 1. Idle menu
	shown, quit := 0, 0
	idleItems := buildTrayMenu(TrayEngineStatus{State: TrayEngineIdle}, func() { shown++ }, func() { quit++ }).Items()
	if len(idleItems) != 4 {
		t.Fatalf("idle menu item count = %d, want 4", len(idleItems))
	}
	if !idleItems[0].Disabled || idleItems[0].Label != "InferYard Studio · Idle" {
		t.Fatalf("unexpected idle status item: %+v", idleItems[0])
	}
	idleItems[2].Click(idleItems[2], nil)
	idleItems[3].Click(idleItems[3], nil)
	if shown != 1 || quit != 1 {
		t.Fatalf("footer clicks: shown=%d quit=%d, want 1/1", shown, quit)
	}

	// 2. Exited alert menu when no active services
	exitedClicked := 0
	exitedItems := buildTrayMenu(TrayEngineStatus{
		State:          TrayEngineIdle,
		ExitedCount:    2,
		OnOpenServices: func() { exitedClicked++ },
	}, nil, nil).Items()
	if exitedItems[0].Badge != "2" || exitedItems[0].BadgeShape != mygo.BadgeShapePill || exitedItems[0].Icon == nil {
		t.Fatalf("unexpected exited alert item: %+v", exitedItems[0])
	}
	exitedItems[0].Click(exitedItems[0], nil)
	if exitedClicked != 1 {
		t.Fatalf("exited alert click = %d, want 1", exitedClicked)
	}

	// 3. Full active menu with service submenu, benchmarks, downloads, and tunnels
	var copied, webOpened, viewed, stopped, benchOpened, libOpened, tunCopied, tunClosed int
	activeMenu := buildTrayMenu(TrayEngineStatus{
		State:       TrayEngineRunning,
		ActiveCount: 1,
		Services: []TrayServiceSummary{{
			ServiceID:      "svc-1",
			ModelName:      "Qwen3-14B",
			EngineName:     "llama.cpp",
			State:          TrayEngineRunning,
			Port:           8080,
			CopyEndpoint:   "http://0.0.0.0:8080",
			WebUIURL:       "http://127.0.0.1:8080",
			LANAccess:      true,
			CanStop:        true,
			OnCopyEndpoint: func() { copied++ },
			OnOpenWebUI:    func() { webOpened++ },
			OnViewService:  func() { viewed++ },
			OnStop:         func() { stopped++ },
		}},
		Benchmarks: TrayBenchmarkSummary{
			RunningCount:     1,
			QueuedCount:      2,
			OnOpenBenchmarks: func() { benchOpened++ },
		},
		Downloads: TrayDownloadSummary{
			ActiveCount:   1,
			ProgressPct:   65,
			PrimaryName:   "Bonsai-27B",
			OnOpenLibrary: func() { libOpened++ },
		},
		Tunnels: []TrayTunnelSummary{{
			TunnelID:  "t1",
			NodeName:  "LinuxBox",
			ModelName: "DeepSeek",
			LocalURL:  "http://127.0.0.1:18001/v1",
			OnCopy:    func() { tunCopied++ },
			OnClose:   func() { tunClosed++ },
		}},
	}, nil, nil).Items()

	svcItem := activeMenu[0]
	if svcItem.Label != "Qwen3-14B" || svcItem.Subtitle != "llama.cpp · Running · LAN" || svcItem.Badge != ":8080" || svcItem.BadgeShape != mygo.BadgeShapePill || len(svcItem.Submenu) == 0 {
		t.Fatalf("unexpected service item: %+v", svcItem)
	}
	sub := svcItem.Submenu
	if len(sub) != 5 {
		t.Fatalf("service submenu count = %d, want 5", len(sub))
	}
	sub[0].Click(sub[0], nil)
	sub[1].Click(sub[1], nil)
	sub[2].Click(sub[2], nil)
	sub[4].Click(sub[4], nil)
	if copied != 1 || webOpened != 1 || viewed != 1 || stopped != 1 {
		t.Fatalf("service submenu callbacks = %d/%d/%d/%d, want 1/1/1/1", copied, webOpened, viewed, stopped)
	}

	benchItem := activeMenu[2]
	dlItem := activeMenu[3]
	if benchItem.Badge != "3" || benchItem.Subtitle != "1 running · 2 queued" {
		t.Fatalf("unexpected benchmark item: %+v", benchItem)
	}
	if dlItem.Badge != "65%" || dlItem.Subtitle != "Bonsai-27B" {
		t.Fatalf("unexpected download item: %+v", dlItem)
	}
	benchItem.Click(benchItem, nil)
	dlItem.Click(dlItem, nil)
	if benchOpened != 1 || libOpened != 1 {
		t.Fatalf("background callbacks: bench=%d lib=%d, want 1/1", benchOpened, libOpened)
	}

	tunItem := activeMenu[5]
	if tunItem.Label != "DeepSeek (LinuxBox)" || tunItem.Subtitle != "http://127.0.0.1:18001/v1" || len(tunItem.Submenu) == 0 {
		t.Fatalf("unexpected tunnel item: %+v", tunItem)
	}
	tunSub := tunItem.Submenu
	tunSub[0].Click(tunSub[0], nil)
	tunSub[1].Click(tunSub[1], nil)
	if tunCopied != 1 || tunClosed != 1 {
		t.Fatalf("tunnel submenu callbacks: copy=%d close=%d, want 1/1", tunCopied, tunClosed)
	}
}

func TestTrayUpdateStatusDoesNotDestroyTrayWhileMinimizingToTray(t *testing.T) {
	win := &fakeTrayWindow{visible: true}
	var icon *fakeTrayIcon
	c := newTrayController(trayHooks{
		win: win,
		createTray: func(onShow, onQuit func()) (TrayIcon, error) {
			icon = &fakeTrayIcon{}
			return icon, nil
		},
		refreshMenu: func(ic TrayIcon, status TrayEngineStatus, onShow, onQuit func()) {
			ic.SetMenu(nil)
		},
	}, false)

	c.UpdateStatus(TrayEngineStatus{State: TrayEngineRunning, ActiveCount: 1})
	if icon == nil || icon.destroyed != 0 {
		t.Fatal("expected active tray icon")
	}
	// Simulate window still visible right after MinimizeToTray sets hiddenToTray=true before win.Hide().
	c.mu.Lock()
	c.hiddenToTray = true
	c.mu.Unlock()
	c.UpdateStatus(TrayEngineStatus{State: TrayEngineIdle})
	if icon.destroyed != 0 {
		t.Fatalf("UpdateStatus(idle) destroyed tray while hiddenToTray=true: destroyed=%d", icon.destroyed)
	}
}

type mainLoopTrayIcon struct {
	fakeTrayIcon
	onDark func() bool
}

func (m *mainLoopTrayIcon) Dark() bool {
	if m.onDark != nil {
		return m.onDark()
	}
	return m.fakeTrayIcon.Dark()
}

func testGoroutineID() int64 {
	var buf [64]byte
	fields := strings.Fields(string(buf[:runtime.Stack(buf[:], false)]))
	if len(fields) < 2 {
		return 0
	}
	id, _ := strconv.ParseInt(fields[1], 10, 64)
	return id
}

func TestTrayBackgroundUpdateDoesNotDeadlockWithAppearanceCallback(t *testing.T) {
	restoreLocale := l10n.SetTestLocale(l10n.LanguageEn)
	defer restoreLocale()

	// Simulate MyGo's single main-thread event loop: calls on the main goroutine execute
	// directly; calls from other goroutines post to the loop and wait.
	queue := make(chan func(), 16)
	stopLoop := make(chan struct{})
	loopReady := make(chan struct{})
	var mainGID atomic.Int64
	go func() {
		mainGID.Store(testGoroutineID())
		close(loopReady)
		for {
			select {
			case <-stopLoop:
				return
			case fn := <-queue:
				fn()
			}
		}
	}()
	<-loopReady
	defer close(stopLoop)

	runOnMain := func(fn func()) {
		if testGoroutineID() == mainGID.Load() {
			fn()
			return
		}
		done := make(chan struct{})
		queue <- func() {
			defer close(done)
			fn()
		}
		<-done
	}

	var offMainDark atomic.Bool
	var icon *mainLoopTrayIcon
	icon = &mainLoopTrayIcon{
		onDark: func() bool {
			if testGoroutineID() != mainGID.Load() {
				offMainDark.Store(true)
			}
			var dark bool
			runOnMain(func() { dark = icon.fakeTrayIcon.Dark() })
			return dark
		},
	}
	win := &fakeTrayWindow{visible: true}
	c := newTrayController(trayHooks{
		win:        win,
		runOnMain:  runOnMain,
		createTray: func(func(), func()) (TrayIcon, error) { return icon, nil },
		refreshMenu: func(target TrayIcon, status TrayEngineStatus, onShow, onQuit func()) {
			target.SetMenu(buildTrayMenu(status, onShow, onQuit))
		},
	}, true)
	defer c.Close()

	// Hold the main thread inside OnAppearanceChange while a background goroutine invokes UpdateStatus.
	mainEntered := make(chan struct{})
	releaseMain := make(chan struct{})
	bgDone := make(chan struct{})
	mainDone := make(chan struct{})

	queue <- func() {
		defer close(mainDone)
		close(mainEntered)
		<-releaseMain
		icon.setDarkAndNotify(true)
	}
	<-mainEntered
	go func() {
		defer close(bgDone)
		c.UpdateStatus(TrayEngineStatus{State: TrayEngineRunning, ActiveCount: 1})
	}()
	time.Sleep(15 * time.Millisecond)
	close(releaseMain)

	deadline := time.After(2 * time.Second)
	for _, ch := range []chan struct{}{mainDone, bgDone} {
		select {
		case <-ch:
		case <-deadline:
			t.Fatal("deadlock between background UpdateStatus and main-thread OnAppearanceChange")
		}
	}
	if offMainDark.Load() {
		t.Fatal("icon.Dark() was called off the main UI thread")
	}
}
