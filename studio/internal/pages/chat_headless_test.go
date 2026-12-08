package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

const (
	chatTestGoSnippet   = "```go\nfunc Append(chunk string) { buf.WriteString(chunk) }\n```"
	chatTestJSONSnippet = "```json\n{\"engine\":\"mlx-lm\",\"kv_cache\":\"q8_0\"}\n```"
)

func seedChatSessionsFile(t *testing.T, dir string, sessions []core.ChatSession) {
	t.Helper()
	if len(sessions) == 0 {
		return
	}
	raw, err := json.Marshal(struct {
		Version  int                `json:"version"`
		Sessions []core.ChatSession `json:"sessions"`
	}{Version: 1, Sessions: sessions})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "chat-sessions.json"), raw)
}

func newHeadlessChatState(t *testing.T, seeded []core.ChatSession) (*viewState, *core.Service) {
	t.Helper()
	dir := t.TempDir()
	seedChatSessionsFile(t, dir, seeded)
	svc, err := core.New(t.Context(), core.Options{SettingsPath: filepath.Join(dir, "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Shutdown(context.Background()) })

	s := readyState("chat")
	s.ctx = t.Context()
	s.service = svc
	s.applyChatSnapshot(svc.ChatSnapshot())
	return s, svc
}

func waitChatSnapshot(
	t *testing.T,
	svc *core.Service,
	s *viewState,
	desc string,
	pred func(core.ChatSnapshot) bool,
) core.ChatSnapshot {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	var snap core.ChatSnapshot
	for time.Now().Before(deadline) {
		snap = svc.ChatSnapshot()
		s.applyChatSnapshot(snap)
		if pred(snap) {
			return snap
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; last snapshot=%+v", desc, snap)
	return snap
}

func TestChatHeadlessWorkspaceDrawersCopyThinkingAndSessionLifecycle(t *testing.T) {
	now := time.Now()
	seeded := []core.ChatSession{
		{
			ID: "sess-1", Title: "SSE Coalescing", TargetID: "svc-local-qwen3",
			Params: core.DefaultChatParams(), UpdatedAt: now.Add(-3 * time.Minute),
			Messages: []core.ChatMessage{
				{ID: "m-1", Role: "user", Status: core.ChatStatusDone, CreatedAt: now.Add(-4 * time.Minute), Content: "How should UI coalesce SSE deltas?"},
				{
					ID: "m-2", Role: "assistant", Status: core.ChatStatusDone, CreatedAt: now.Add(-3 * time.Minute),
					ModelLabel: "Qwen3-8B-Q4_K_M", EngineLabel: "llama.cpp",
					Thinking: "Compare frame cadence vs token arrival rate.",
					Content:  "Coalesce appends at frame cadence:\n\n" + chatTestGoSnippet + "\n\nThis avoids extra repaints.",
					Metrics: core.ChatTurnMetrics{
						TTFTMs: ptr(int64(340)), DecodeTokPerSec: ptr(68.4),
						PromptTokens: 128, CompletionTokens: 214, ThinkingMs: 1180,
					},
				},
			},
		},
		{
			ID: "sess-2", Title: "MLX Unified Memory", TargetID: "svc-local-mlx",
			Params: core.ChatParams{ThinkingMode: false, Temperature: 0.3, TopP: 0.9, MaxTokens: 1024},
			UpdatedAt: now.Add(-28 * time.Minute),
			Messages: []core.ChatMessage{
				{ID: "m-3", Role: "user", Status: core.ChatStatusDone, CreatedAt: now.Add(-29 * time.Minute), Content: "Show MLX memory config."},
				{
					ID: "m-4", Role: "assistant", Status: core.ChatStatusDone, CreatedAt: now.Add(-28 * time.Minute),
					ModelLabel: "Qwen3.5-9B-4bit", EngineLabel: "mlx-lm",
					Content: "Recommended MLX settings:\n\n" + chatTestJSONSnippet,
					Metrics: core.ChatTurnMetrics{
						TTFTMs: ptr(int64(290)), OutputThroughputTokPerSec: ptr(54.2),
						PromptTokens: 96, CompletionTokens: 142,
					},
				},
			},
		},
		{
			ID: "sess-3", Title: "Remote 32B Scratch", TargetID: "remote-win-1-rsvc-1",
			Params: core.DefaultChatParams(), UpdatedAt: now.Add(-2 * time.Hour),
		},
	}

	s, svc := newHeadlessChatState(t, seeded)
	s.managedServices = []core.EngineState{
		{
			ServiceID: "local-qwen3", State: "running", ModelName: "Qwen3-8B-Q4_K_M",
			ServedModel: "Qwen3-8B-Q4_K_M", EngineName: "llama.cpp", Family: "llama-cpp",
			Endpoint: "http://127.0.0.1:8080", ContextSize: 32768,
		},
		{
			ServiceID: "local-mlx", State: "running", ModelName: "Qwen3.5-9B-4bit",
			ServedModel: "Qwen3.5-9B-4bit", EngineName: "mlx-lm", Family: "mlx-lm",
			Endpoint: "http://127.0.0.1:8081", ContextSize: 65536, WebUIDisabled: true,
		},
	}
	s.discovery = inferyard.ServiceDiscovery{
		Status: "complete",
		Services: []inferyard.DiscoveredService{{
			PID: 4321, ProcessName: "LM Studio",
			Endpoints: []inferyard.DiscoveredEndpoint{{URL: "http://127.0.0.1:1234", Models: []string{"Qwen3-14B-UD-Q4_K_XL"}}},
		}},
	}
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: "win-1", DisplayName: "Win-RTX4090"},
		Online: true,
		Services: []core.EngineState{{
			ServiceID: "rsvc-1", State: "running", ModelName: "Qwen3-32B-Q4_K_M",
			EngineName: "llama.cpp", Family: "llama-cpp", Port: 8080, ContextSize: 65536,
		}},
	}}
	s.nodes.tunnels = []remote.TunnelInfo{{
		TunnelID: "tun-1", NodeID: "win-1", ServiceID: "rsvc-1",
		LocalPort: 48861, LocalURL: "http://127.0.0.1:48861",
	}}

	tt := testUI(s.view, 1280, 900)
	tt.Frame()
	settleMotion(tt)
	requireTexts(t, tt,
		l10n.TR("chat.nav.label"),
		"How should UI coalesce SSE deltas?",
		l10n.TR("chat.thinking.label"),
		l10n.TRf("chat.metric.decode", "rate", "68.4"),
	)

	// Toggle thinking Switch in composer and verify persistence in core.Service.
	click(t, tt, l10n.TR("chat.thinking.label"))
	tt.Frame()
	if s.activeChatSession().Params.ThinkingMode || svc.ChatSnapshot().Sessions[0].Params.ThinkingMode {
		t.Fatal("expected thinking Switch click to persist ThinkingMode=false")
	}
	click(t, tt, l10n.TR("chat.thinking.label"))
	tt.Frame()
	if !s.activeChatSession().Params.ThinkingMode || !svc.ChatSnapshot().Sessions[0].Params.ThinkingMode {
		t.Fatal("expected second Switch click to restore ThinkingMode=true")
	}

	// Expand thinking block and test Copy -> clipboard + Check state -> confirmation expiry.
	click(t, tt, l10n.TRf("chat.thinking.header_timed", "sec", "1.2"))
	tt.Frame()
	if !s.chatThinkingExpanded("m-2") || !tt.HasText("Compare frame cadence vs token arrival rate.") {
		t.Fatal("expected thinking header click to expand thinking body")
	}
	click(t, tt, l10n.TR("chat.action.copy_code"))
	tt.Frame()
	if !s.chatIsCopied("code-m-2-1") || !strings.Contains(tt.Clipboard(), "func Append") {
		t.Fatalf("expected code copy check state and clipboard text, copied=%v clip=%q", s.chatIsCopied("code-m-2-1"), tt.Clipboard())
	}
	s.chat.copiedUntil = time.Now().Add(-time.Millisecond)
	tt.Frame()
	if s.chatIsCopied("code-m-2-1") {
		t.Fatal("expected copied check state to revert after confirmation window")
	}

	// History drawer: search filter -> empty result -> delete scratch session -> switch to mlx-lm session.
	click(t, tt, l10n.TR("chat.action.history"))
	tt.Frame()
	settleMotion(tt)
	if !s.chat.historyOpen {
		t.Fatal("expected history drawer open")
	}
	s.chat.historyQuery = "nonexistent-session-query"
	tt.Frame()
	requireTexts(t, tt, l10n.TR("chat.history.empty"))
	s.chat.historyQuery = ""
	tt.Frame()
	click(t, tt, l10n.TR("chat.history.delete")+" · Remote 32B Scratch")
	tt.Frame()
	if len(svc.ChatSnapshot().Sessions) != 2 {
		t.Fatalf("expected deleting sess-3 to leave 2 persisted sessions, got %d", len(svc.ChatSnapshot().Sessions))
	}
	click(t, tt, "MLX Unified Memory")
	tt.Frame()
	if s.chat.historyOpen || s.chat.activeSessionID != "sess-2" {
		t.Fatalf("expected switched to sess-2 and drawer closed: open=%v active=%q", s.chat.historyOpen, s.chat.activeSessionID)
	}
	requireTexts(t, tt, l10n.TRf("chat.metric.throughput", "rate", "54.2"))

	// Params drawer: sampling presets + reset + done, persisted to core.Service.
	click(t, tt, l10n.TR("chat.action.params"))
	tt.Frame()
	settleMotion(tt)
	if !s.chat.paramsOpen {
		t.Fatal("expected params drawer open")
	}
	click(t, tt, l10n.TR("chat.params.preset.precise"))
	tt.Frame()
	if got := s.activeChatSession().Params; got.Temperature != 0.2 || got.TopP != 0.85 {
		t.Fatalf("expected precise preset (0.2/0.85), got %+v", got)
	}
	click(t, tt, l10n.TR("chat.params.preset.creative"))
	tt.Frame()
	if got := s.activeChatSession().Params; got.Temperature != 1.0 || got.TopP != 0.95 {
		t.Fatalf("expected creative preset (1.0/0.95), got %+v", got)
	}
	click(t, tt, l10n.TR("chat.params.reset"))
	tt.Frame()
	if got := s.activeChatSession().Params; got.Temperature != 0.7 || got.TopP != 0.9 {
		t.Fatalf("expected reset defaults (0.7/0.9), got %+v", got)
	}
	click(t, tt, l10n.TR("chat.action.done"))
	tt.Frame()
	if s.chat.paramsOpen {
		t.Fatal("expected params drawer closed")
	}

	// Re-tapping active Chat nav keeps Chat active and closes drawers / resets autoFollow.
	s.chat.historyOpen = true
	s.chat.autoFollow = false
	click(t, tt, l10n.TR("chat.nav.label"))
	tt.Frame()
	if s.selected != "chat" || s.chat.historyOpen {
		t.Fatalf("expected active Chat nav re-tap to stay on chat and close drawer, selected=%q historyOpen=%v", s.selected, s.chat.historyOpen)
	}

	// Clear active session via composer clear button, then create a fresh session via header CTA.
	click(t, tt, l10n.TR("chat.action.clear"))
	tt.Frame()
	if len(s.activeChatSession().Messages) != 0 {
		t.Fatalf("expected clear action to remove messages, got %d", len(s.activeChatSession().Messages))
	}
	click(t, tt, l10n.TR("chat.action.new_chat"))
	tt.Frame()
	if len(svc.ChatSnapshot().Sessions) != 3 || len(s.activeChatSession().Messages) != 0 {
		t.Fatalf("expected new empty session created, total=%d msgs=%d", len(svc.ChatSnapshot().Sessions), len(s.activeChatSession().Messages))
	}

	// Target switch persists to active session.
	s.chatSelectTarget("svc-local-qwen3")
	if tgt := s.activeChatTarget(); tgt == nil || tgt.ID != "svc-local-qwen3" {
		t.Fatalf("expected active target switched to svc-local-qwen3, got %+v", tgt)
	}
}

func TestChatHeadlessRemoteTunnelOfflineBusyAndThemes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Remote tunnel reply\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	// Offline remote node -> zero chat targets, Chat nav hidden.
	s, svc := newHeadlessChatState(t, nil)
	s.service = nil // Keep synthetic remote node snapshots intact until tunnel opens.
	s.selected = "overview"
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: "win-1", DisplayName: "Win-RTX4090"},
		Online: false,
		Services: []core.EngineState{{
			ServiceID: "rsvc-1", State: "running", ModelName: "Qwen3-32B-Q4_K_M",
			EngineName: "llama.cpp", Family: "llama-cpp", Port: 8080, ContextSize: 65536,
		}},
	}}
	tt := testUI(s.view, 1280, 840)
	tt.Frame()
	if s.hasRunningChatTargets() {
		t.Fatal("expected offline remote node to produce zero chat targets")
	}
	if _, ok := tt.Access(l10n.TR("chat.nav.label")); ok {
		t.Fatal("expected Chat nav hidden when only offline remote node exists")
	}

	// Bring node online with an active benchmark job and no tunnel -> unmapped + busy notices, starters disabled.
	s.nodes.snapshots[0].Online = true
	s.nodes.snapshots[0].Jobs = []core.RemoteNodeJob{{Task: core.RunTask{TaskId: "job-1", State: "running"}}}
	s.selected = "chat"
	tt.Frame()
	settleMotion(tt)
	if tgt := s.activeChatTarget(); tgt == nil || tgt.ready() || !tgt.BusyBenchmark {
		t.Fatalf("expected unmapped busy remote target, got %+v", tgt)
	}
	requireTexts(t, tt, l10n.TR("chat.action.open_tunnel"), l10n.TR("chat.notice.benchmark_busy"))
	if starter, ok := tt.Access(l10n.TR("chat.starter.code_title")); !ok || !starter.Disabled {
		t.Fatalf("expected starter card disabled before tunnel opens: ok=%v info=%+v", ok, starter)
	}

	// Open tunnel inline pointing to test SSE server -> target becomes ready and real SSE chat succeeds.
	s.nodes.openTunnelFn = func(_ context.Context, req remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError) {
		info := remote.TunnelInfo{
			TunnelID: "tun-remote", NodeID: req.NodeID, ServiceID: req.ServiceID,
			LocalPort: 48861, LocalURL: srv.URL,
		}
		s.nodes.tunnels = []remote.TunnelInfo{info}
		return info, nil
	}
	click(t, tt, l10n.TR("chat.action.open_tunnel"))
	tt.Frame()
	if tgt := s.activeChatTarget(); tgt == nil || !tgt.ready() || !tgt.TunnelOpened {
		t.Fatalf("expected remote tunnel ready after open_tunnel click, got %+v", tgt)
	}
	s.service = svc
	click(t, tt, l10n.TR("chat.starter.code_title"))
	waitChatSnapshot(t, svc, s, "remote tunnel reply", func(snap core.ChatSnapshot) bool {
		return snap.StreamingMessageID == "" && len(snap.Sessions) > 0 && len(snap.Sessions[0].Messages) == 2 &&
			snap.Sessions[0].Messages[1].Status == core.ChatStatusDone &&
			strings.Contains(snap.Sessions[0].Messages[1].Content, "Remote tunnel reply")
	})

	// Light and Dark theme visual render sanity across workspace and drawers.
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		s.chat.historyOpen, s.chat.paramsOpen = false, false
		tt.Frame()
		if img := tt.Image(); img == nil || img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
			t.Fatalf("empty workspace render (dark=%v)", dark)
		}
		s.chat.historyOpen = true
		tt.Frame()
		s.chat.historyOpen, s.chat.paramsOpen = false, true
		tt.Frame()
		if img := tt.Image(); img == nil || img.Bounds().Dx() == 0 || img.Bounds().Dy() == 0 {
			t.Fatalf("empty params drawer render (dark=%v)", dark)
		}
	}
}
