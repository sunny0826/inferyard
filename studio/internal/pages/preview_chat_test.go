//go:build ui_debug && !release

package pages

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/oneo-me/onevra/source/shells/sidebar"
	"inferyard/studio/internal/design"
	"inferyard/studio/internal/l10n"
)

func TestPreviewChatScenesInteractive(t *testing.T) {
	home, p, tt := newPreviewEnv(t, 1280, 900)

	// 0. When no model service is running, Chat entry must stay completely hidden from Inference sidebar.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.first_use_empty")))
	p.state.selectPage("overview")
	tt.Frame()
	if p.hasRunningChatTargets() {
		t.Fatal("expected zero chat targets when no model service is running")
	}
	if _, ok := tt.Access(l10n.TR("nav.services")); !ok {
		t.Fatal("expected Inference workspace sidebar visible")
	}
	if _, ok := tt.Access(l10n.TR("preview.chat.nav.label")); ok {
		t.Fatal("expected Chat nav row hidden when no model service is running")
	}

	// 1. Multi-turn workspace scene: native Switch thinking toggle, thinking reveal, copy check feedback, drawers, streaming.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.chat_workspace")))
	tt.Frame()
	settleMotion(tt)
	if !p.previewChatSelected() {
		t.Fatalf("expected chat_preview selected, got %q", p.state.selected)
	}
	assertHasTexts(t, tt, "chat_workspace",
		l10n.TR("preview.chat.nav.label"),
		l10n.TR("preview.chat.seed.sess1.user1"),
		l10n.TR("preview.chat.thinking.label"),
	)

	// Toggle thinking mode via native Switch control in top bar.
	sess := p.chat.activeSession()
	if sess == nil || len(sess.Messages) < 2 || !sess.Params.ThinkingMode {
		t.Fatalf("expected seeded conversation with thinking on, got %+v", sess)
	}
	click(t, tt, l10n.TR("preview.chat.thinking.label"))
	tt.Frame()
	if sess.Params.ThinkingMode {
		t.Fatal("expected native thinking Switch click to toggle thinking mode off")
	}
	click(t, tt, l10n.TR("preview.chat.thinking.label"))
	tt.Frame()
	if !sess.Params.ThinkingMode {
		t.Fatal("expected second Switch click to restore thinking mode on")
	}

	// Expand thinking block (collapseReveal) and test Copy -> Check confirmation (motion-1).
	click(t, tt, l10n.TRf("preview.chat.thinking.header_timed", "sec", "1.2"))
	tt.Frame()
	if !sess.Messages[1].ThinkingExpanded {
		t.Fatal("expected clicking thinking header to expand thinking block")
	}
	click(t, tt, l10n.TR("preview.chat.action.copy_code"))
	tt.Frame()
	if !p.chatIsCopied("code-m-2-1") {
		t.Fatal("expected code copy button to enter temporary copied check state")
	}
	p.advance(1600 * time.Millisecond)
	tt.Frame()
	if p.chatIsCopied("code-m-2-1") {
		t.Fatal("expected copied check state to revert after confirmation window")
	}

	// Open history drawer and switch to the mlx-lm session (no decode timing -> output throughput only).
	click(t, tt, l10n.TR("preview.chat.action.history"))
	tt.Frame()
	settleMotion(tt)
	if !p.chat.historyOpen {
		t.Fatal("expected history drawer open")
	}
	click(t, tt, l10n.TR("preview.chat.seed.sess2.title"))
	tt.Frame()
	if p.chat.historyOpen || p.chat.activeSessionID != "sess-2" {
		t.Fatalf("expected switched to sess-2 and drawer closed: open=%v active=%q", p.chat.historyOpen, p.chat.activeSessionID)
	}
	assertHasTexts(t, tt, "chat_mlx_metrics", l10n.TRf("preview.chat.metric.throughput", "rate", "54.2"))

	// Open flat params drawer, switch sampling preset via segmented control, reset defaults, and close.
	click(t, tt, l10n.TR("preview.chat.action.params"))
	tt.Frame()
	settleMotion(tt)
	if !p.chat.paramsOpen {
		t.Fatal("expected params drawer open")
	}
	click(t, tt, l10n.TR("preview.chat.params.preset.precise"))
	tt.Frame()
	if p.chat.activeSession().Params.Temperature != 0.2 {
		t.Fatalf("expected temperature 0.2, got %v", p.chat.activeSession().Params.Temperature)
	}
	click(t, tt, l10n.TR("preview.chat.params.reset"))
	tt.Frame()
	if p.chat.activeSession().Params.Temperature != 0.7 {
		t.Fatalf("expected reset temperature 0.7, got %v", p.chat.activeSession().Params.Temperature)
	}
	click(t, tt, l10n.TR("preview.chat.action.done"))
	tt.Frame()
	if p.chat.paramsOpen {
		t.Fatal("expected params drawer closed")
	}
	// interactivity-13: re-tapping active Chat nav resets scroll to latest cleanly.
	p.chat.autoFollow = false
	click(t, tt, l10n.TR("preview.chat.nav.label"))
	tt.Frame()
	if !p.previewChatSelected() {
		t.Fatal("expected re-tapping active Chat nav to stay on Chat")
	}

	// Start a new chat and stream via starter chip -> advance through thinking + streaming -> done.
	click(t, tt, l10n.TR("preview.chat.action.new_chat"))
	tt.Frame()
	if len(p.chat.activeSession().Messages) != 0 {
		t.Fatalf("expected fresh empty session, got %d messages", len(p.chat.activeSession().Messages))
	}
	click(t, tt, l10n.TR("preview.chat.starter.code_title"))
	tt.Frame()
	if !p.chat.isStreaming() {
		t.Fatal("expected starter click to start simulated streaming")
	}
	p.advance(400 * time.Millisecond)
	tt.Frame()
	lastMsg := p.chat.activeSession().Messages[len(p.chat.activeSession().Messages)-1]
	if lastMsg.Status != chatStatusThinking && lastMsg.Status != chatStatusStreaming {
		t.Fatalf("expected active thinking/streaming status, got %q", lastMsg.Status)
	}
	p.advance(2 * time.Second)
	tt.Frame()
	lastMsg = p.chat.activeSession().Messages[len(p.chat.activeSession().Messages)-1]
	if p.chat.isStreaming() || lastMsg.Status != chatStatusDone || !strings.Contains(lastMsg.Content, "StreamMetrics") {
		t.Fatalf("expected completed reply with code block, got status=%q streaming=%v content=%q", lastMsg.Status, p.chat.isStreaming(), lastMsg.Content)
	}

	// Stop mid-stream on regenerate.
	click(t, tt, l10n.TR("preview.chat.action.regenerate"))
	tt.Frame()
	p.advance(300 * time.Millisecond)
	tt.Frame()
	click(t, tt, l10n.TR("preview.chat.action.stop"))
	tt.Frame()
	if p.chat.isStreaming() {
		t.Fatal("expected stop to end active stream")
	}
	lastMsg = p.chat.activeSession().Messages[len(p.chat.activeSession().Messages)-1]
	if lastMsg.Status != chatStatusStopped {
		t.Fatalf("expected stopped status, got %q", lastMsg.Status)
	}

	// Simulate failure + retry.
	p.failNext = true
	p.chatSendPrompt("hello failure")
	tt.Frame()
	lastMsg = p.chat.activeSession().Messages[len(p.chat.activeSession().Messages)-1]
	if lastMsg.Status != chatStatusError {
		t.Fatalf("expected simulated error status, got %q", lastMsg.Status)
	}
	click(t, tt, l10n.TR("preview.chat.action.retry"))
	p.advance(2 * time.Second)
	tt.Frame()
	lastMsg = p.chat.activeSession().Messages[len(p.chat.activeSession().Messages)-1]
	if lastMsg.Status != chatStatusDone {
		t.Fatalf("expected retry to recover and finish, got %q", lastMsg.Status)
	}

	// When all running model services stop, Chat automatically leaves and disappears from sidebar.
	p.chatRemoveAllTargets()
	tt.Frame()
	if p.previewChatSelected() || p.state.selected != "services" {
		t.Fatalf("expected stopping all services to exit Chat to services, got %q", p.state.selected)
	}
	if _, ok := tt.Access(l10n.TR("preview.chat.nav.label")); ok {
		t.Fatal("expected Chat nav row removed after all running services stopped")
	}

	// 2. Remote machine scene: open local port mapping inline then chat.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.chat_remote")))
	tt.Frame()
	settleMotion(tt)
	if p.chat.activeTarget().ready() {
		t.Fatal("expected remote unmapped target not ready initially")
	}
	assertHasTexts(t, tt, "chat_remote", l10n.TR("preview.chat.action.open_tunnel"))
	click(t, tt, l10n.TR("preview.chat.action.open_tunnel"))
	tt.Frame()
	if !p.chat.activeTarget().ready() || !p.chat.activeTarget().TunnelOpened {
		t.Fatalf("expected local port mapping opened, got %+v", p.chat.activeTarget())
	}
	assertPreviewHomeClean(t, home)
}

func TestPreviewChatVisualAudit(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("INFERYARD_CHAT_AUDIT_DIR"))
	home := isolatePreviewHome(t)
	p := newPreviewSession(t.Context())
	p.languageMode = 2 // zh-Hans

	renderShot := func(name string) {
		view := func(c *ui.Context) {
			design.SetMotionInstant(c, true)
			th := p.themeFor(c)
			c.SetTheme(th)
			tok := tokens(c)
			opts := p.shellOptions()
			ui.Row(c).Fill().Background(tok.Color.Canvas).Children(func() {
				ui.Box(c).Width(205).Shrink(0).FillHeight().Background(tok.Color.Sunken).Children(func() {
					p.left(c)
					if opts.LeftHeader != nil {
						ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
							AlignItems(ui.Center).Padding(6, 8, 6, 16).Children(func() { ui.Spacer(c); opts.LeftHeader(c) })
					}
				})
				ui.Box(c).Width(1).Shrink(0).FillHeight().Background(tok.Color.BorderSubtle)
				ui.Box(c).Grow(1).MinWidth(0).FillHeight().Background(tok.Color.Canvas).Children(func() {
					p.content(c)
					if opts.ContentTitle != nil {
						ui.Row(c).Absolute().Top(0).Left(0).Right(0).Height(sidebar.HeaderHeight(c)).
							AlignItems(ui.Center).Padding(6, 16, 6, 16).Children(func() { opts.ContentTitle(c) })
					}
				})
			})
		}
		img := ui.Render(view, 1280, 840, 2)
		if img == nil || img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
			t.Fatalf("empty render for %s", name)
		}
		if outDir == "" {
			return
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(outDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Light mode multi-turn workspace scrolled to bottom (verifies aligned monospace struct, inline `nil`/`0` pills, top scroll fade, compact thinking chip, quiet composer).
	p.themeMode = 1
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.chat_workspace")))
	p.chatSendPrompt("1231")
	p.advance(2500 * time.Millisecond)
	p.chat.autoFollow = false
	p.chat.scroll.Y = 360
	renderShot("01-chat-workspace-light-multiturn")

	// 2. Dark mode: expanded thinking + live streaming + Copy Check confirmation.
	p.themeMode = 2
	p.chat.activeSession().Messages[1].ThinkingExpanded = true
	p.chatMarkCopied("code-m-2-1")
	p.chatSendPrompt("对比 llama.cpp 与 mlx-lm 的内存占用")
	p.advance(950 * time.Millisecond)
	renderShot("02-chat-workspace-dark-streaming")

	// 3. Light mode with flat History Drawer open.
	p.themeMode = 1
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.chat_workspace")))
	p.chat.historyOpen = true
	renderShot("03-chat-history-drawer")

	// 4. Light mode with flat Params Drawer open (zero box-in-box, segmented presets).
	p.chat.historyOpen = false
	p.chat.paramsOpen = true
	renderShot("04-chat-params-drawer")

	// 5. Remote unmapped scene.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.chat_remote")))
	renderShot("05-chat-remote-unmapped")

	// 6. Zero running models scene in Inference workspace: Chat completely absent from sidebar.
	p.loadScene(previewSceneIndex(t, previewSceneZhLabel("preview.scene.first_use_empty")))
	p.state.selectPage("overview")
	renderShot("06-no-running-model-hidden")

	assertPreviewHomeClean(t, home)
}
