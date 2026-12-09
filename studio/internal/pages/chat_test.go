package pages

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
	"inferyard/studio/internal/remote"
)

func TestChatSidebarVisibilityAndAutoExitWhenServicesStop(t *testing.T) {
	s := readyState("overview")
	tt := testUI(s.view, 1280, 900)
	tt.Frame()
	if s.hasRunningChatTargets() {
		t.Fatal("expected zero chat targets when no model service is running")
	}
	if _, ok := tt.Access(l10n.TR("chat.nav.label")); ok {
		t.Fatal("expected Chat nav hidden when no model service is running")
	}

	// Start a managed local model service -> Chat entry appears in Inference sidebar.
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-local-1", State: "running", ModelName: "Qwen3-8B-Q4_K_M",
		ServedModel: "Qwen3-8B", EngineName: "llama.cpp", Family: "llama-cpp",
		Endpoint: "http://127.0.0.1:8080", Port: 8080, ContextSize: 32768,
	}}
	tt.Frame()
	if _, ok := tt.Access(l10n.TR("chat.nav.label")); !ok {
		t.Fatal("expected Chat nav visible when a model service is running")
	}

	click(t, tt, l10n.TR("chat.nav.label"))
	tt.Frame()
	if s.selected != "chat" {
		t.Fatalf("expected chat selected, got %q", s.selected)
	}

	// Stop all running model services while on Chat -> auto-exits cleanly to services.
	s.managedServices = nil
	tt.Frame()
	if s.selected != "services" {
		t.Fatalf("expected auto-exit to services when all models stop, got %q", s.selected)
	}
	if _, ok := tt.Access(l10n.TR("chat.nav.label")); ok {
		t.Fatal("expected Chat nav hidden after all services stop")
	}
}

func TestChatProductionSSEFlowPersistenceAndParams(t *testing.T) {
	var gotModel string
	var gotThinking any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		if kwargs, ok := body["chat_template_kwargs"].(map[string]any); ok {
			gotThinking = kwargs["enable_thinking"]
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`data: {"choices":[{"delta":{"reasoning_content":"Inspecting endpoint"}}]}`,
			`data: {"choices":[{"delta":{"content":"Hello from **real SSE** with ` + "`nil`" + ` safety."}}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":40,"completion_tokens":18},"timings":{"predicted_n":18,"predicted_ms":250.0}}`,
			`data: [DONE]`,
		}
		for _, ch := range chunks {
			_, _ = fmt.Fprint(w, ch+"\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	svc, err := core.New(t.Context(), core.Options{SettingsPath: filepath.Join(dir, "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	s := readyState("chat")
	s.ctx = t.Context()
	s.service = svc
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-sse-1", State: "running", ModelName: "Qwen3-8B-Q4_K_M",
		ServedModel: "qwen3-8b-served", EngineName: "llama.cpp", Family: "llama-cpp",
		Endpoint: srv.URL, ContextSize: 32768,
	}}
	tt := testUI(s.view, 1280, 900)
	tt.Frame()

	// Click starter card to send real SSE prompt.
	click(t, tt, l10n.TR("chat.starter.code_title"))
	tt.Frame()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.ChatSnapshot()
		s.applyChatSnapshot(snap)
		if snap.StreamingMessageID == "" && len(snap.Sessions) > 0 && len(snap.Sessions[0].Messages) >= 2 &&
			snap.Sessions[0].Messages[1].Status == core.ChatStatusDone {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()

	if gotModel != "qwen3-8b-served" {
		t.Fatalf("expected ServedModel sent on wire, got %q", gotModel)
	}
	if gotThinking != true {
		t.Fatalf("expected enable_thinking=true by default, got %#v", gotThinking)
	}
	sess := s.activeChatSession()
	if sess == nil || len(sess.Messages) != 2 {
		t.Fatalf("expected 2 messages after SSE completion, got %+v", sess)
	}
	reply := sess.Messages[1]
	if reply.Status != core.ChatStatusDone || !strings.Contains(reply.Content, "real SSE") || reply.Thinking != "Inspecting endpoint" {
		t.Fatalf("unexpected reply: %+v", reply)
	}
	if reply.Metrics.DecodeTokPerSec == nil || *reply.Metrics.DecodeTokPerSec < 70 {
		t.Fatalf("expected true decode tok/s from timings, got %+v", reply.Metrics)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "chat-sessions.json")); statErr != nil {
		t.Fatalf("expected chat-sessions.json persisted on disk: %v", statErr)
	}

	// Open params drawer, switch to precise preset -> persisted to core.Service.
	click(t, tt, l10n.TR("chat.action.params"))
	tt.Frame()
	click(t, tt, l10n.TR("chat.params.preset.precise"))
	tt.Frame()
	persisted := svc.ChatSnapshot()
	if len(persisted.Sessions) == 0 || persisted.Sessions[0].Params.Temperature != 0.2 {
		t.Fatalf("expected precise temperature 0.2 persisted, got %+v", persisted.Sessions)
	}
	click(t, tt, l10n.TR("chat.action.done"))
	tt.Frame()
}

func TestChatRemoteTargetMappingReadiness(t *testing.T) {
	s := readyState("chat")
	s.nodes.snapshots = []core.NodeSnapshot{{
		Record: core.NodeRecord{NodeID: "win-1", DisplayName: "Win-RTX4090"},
		Online: true,
		Services: []core.EngineState{{
			ServiceID: "rsvc-1", State: "running", ModelName: "Qwen3-32B",
			EngineName: "llama.cpp", Family: "llama-cpp", Port: 8080, ContextSize: 65536,
		}},
	}}
	tt := testUI(s.view, 1280, 900)
	tt.Frame()

	target := s.activeChatTarget()
	if target == nil || target.ready() || !target.IsRemote {
		t.Fatalf("expected unmapped remote target, got %+v", target)
	}
	if _, ok := tt.Access(l10n.TR("chat.action.open_tunnel")); !ok {
		t.Fatal("expected inline open local port mapping CTA for unmapped remote target")
	}

	opened := false
	s.nodes.openTunnelFn = func(_ context.Context, req remote.OpenTunnelRequest) (remote.TunnelInfo, *core.ApiError) {
		opened = true
		info := remote.TunnelInfo{
			TunnelID: "tun-1", NodeID: req.NodeID, ServiceID: req.ServiceID,
			LocalPort: 48861, LocalURL: "http://127.0.0.1:48861",
		}
		s.nodes.tunnels = []remote.TunnelInfo{info}
		return info, nil
	}
	click(t, tt, l10n.TR("chat.action.open_tunnel"))
	tt.Frame()
	if !opened {
		t.Fatal("expected clicking open_tunnel to call openTunnelFn")
	}
	target = s.activeChatTarget()
	if target == nil || !target.ready() || target.Endpoint != "http://127.0.0.1:48861/v1" {
		t.Fatalf("expected mapped remote target ready, got %+v", target)
	}
}

func TestChatReviewRegressions(t *testing.T) {
	// 1. Restoring a saved session bound to svc-b selects svc-b even when svc-a is listed first.
	s := readyState("chat")
	s.managedServices = []core.EngineState{
		{ServiceID: "a", State: "running", ModelName: "Model-A", Endpoint: "http://127.0.0.1:8081"},
		{ServiceID: "b", State: "running", ModelName: "Model-B", Endpoint: "http://127.0.0.1:8082"},
	}
	s.applyChatSnapshot(core.ChatSnapshot{
		Seq: 1,
		Sessions: []core.ChatSession{{
			ID: "sess-b", Title: "Bound to B", TargetID: "svc-b", Params: core.DefaultChatParams(),
		}},
	})
	if tgt := s.activeChatTarget(); tgt == nil || tgt.ID != "svc-b" {
		t.Fatalf("expected restored target svc-b, got %+v", tgt)
	}

	// 2. Incompatible discovered endpoints (Models == nil) are ignored, and stopping a managed service prunes stale discovery.
	s2 := readyState("chat")
	s2.discovery = inferyard.ServiceDiscovery{
		Services: []inferyard.DiscoveredService{{
			PID: 4242, ProcessName: "mystery",
			Endpoints: []inferyard.DiscoveredEndpoint{{URL: "http://127.0.0.1:9999", Models: nil}},
		}},
	}
	if s2.hasRunningChatTargets() {
		t.Fatal("expected 4xx/nil-models discovered listener not to enable Chat")
	}
	s2.managedServices = []core.EngineState{{
		ServiceID: "solo", State: "running", Pid: 7777, ModelName: "Qwen3", Endpoint: "http://127.0.0.1:9020",
	}}
	strataFam := "strata"
	maxCtx := int64(65536)
	s2.discovery = inferyard.ServiceDiscovery{
		Services: []inferyard.DiscoveredService{
			{
				PID: 7777, ProcessName: "llama-server",
				Endpoints: []inferyard.DiscoveredEndpoint{{URL: "http://127.0.0.1:9020", Models: []string{"Qwen3"}}},
			},
			{
				PID: 8888, ProcessName: "strata-server",
				Endpoints: []inferyard.DiscoveredEndpoint{{
					URL: "http://127.0.0.1:9030", Models: []string{"Qwen3-Strata"},
					EngineFamily: &strataFam, MaxContext: &maxCtx,
				}},
			},
		},
	}
	// Discovered strata endpoint preserves EngineFamily and MaxContext.
	foundStrata := false
	for _, tgt := range s2.chatTargets() {
		if tgt.ID == "disc-http://127.0.0.1:9030" {
			foundStrata = true
			if tgt.EngineFamily != "strata" || tgt.ContextLength != 65536 {
				t.Fatalf("expected strata family + 65536 ctx, got %+v", tgt)
			}
		}
	}
	if !foundStrata {
		t.Fatal("expected compatible discovered strata endpoint in chat targets")
	}
	// Remove strata discovery, then stop solo managed service -> stale PID 7777 discovery is pruned cleanly.
	s2.discovery.Services = s2.discovery.Services[:1]
	s2.applyServicesStateEvent(nil)
	if s2.hasRunningChatTargets() {
		t.Fatalf("expected stopped managed service pruned from stale discovery, got %+v", s2.chatTargets())
	}

	// 3. Historical failed turn must NOT show Retry when a newer turn exists; workspace reset preserves sessions; feedback visible on chat.
	s3 := readyState("chat")
	s3.managedServices = []core.EngineState{{ServiceID: "m1", State: "running", ModelName: "Qwen3", Endpoint: "http://127.0.0.1:8080"}}
	s3.chat.sessions = []core.ChatSession{{
		ID: "s1", TargetID: "svc-m1", Params: core.DefaultChatParams(),
		Messages: []core.ChatMessage{
			{ID: "u1", Role: "user", Content: "q1", Status: core.ChatStatusDone},
			{ID: "a1", Role: "assistant", Status: core.ChatStatusError, ErrorText: "old err"},
			{ID: "u2", Role: "user", Content: "q2", Status: core.ChatStatusDone},
			{ID: "a2", Role: "assistant", Content: "good latest", Status: core.ChatStatusDone},
		},
	}}
	s3.chat.activeSessionID = "s1"
	s3.failure, s3.failurePage = core.Err("node_offline"), "chat"
	tt := testUI(s3.view, 1280, 900)
	tt.Frame()
	if _, ok := tt.Access(l10n.TR("chat.action.retry")); ok {
		t.Fatal("expected Retry hidden on non-last historical error message")
	}
	if _, ok := tt.Access(l10n.TR("dashboard.feedback.close")); !ok {
		t.Fatal("expected failure feedback banner visible on chat page")
	}
	s3.chat.historyOpen = true
	s3.resetWorkspace()
	if len(s3.chat.sessions) != 1 || s3.chat.historyOpen {
		t.Fatalf("expected resetWorkspace to keep chat sessions and close overlays, sessions=%d open=%v", len(s3.chat.sessions), s3.chat.historyOpen)
	}

	// 4. Pipeless GFM table parses as mdTable, and a heading containing "|" right after a table stays a heading.
	blocks := parseMarkdownBlocks("Model | Speed\n--- | ---\nQwen3 | 68 tok/s\n## Results | Details")
	if len(blocks) != 2 || blocks[0].kind != mdTable || len(blocks[0].rows) != 1 || blocks[1].kind != mdHeading || blocks[1].text != "Results | Details" {
		t.Fatalf("expected table + heading blocks, got %+v", blocks)
	}
}

func TestChatAsyncDiscoveryRestoresBoundExternalTarget(t *testing.T) {
	var hitA, hitB atomic.Int32
	sseOK := func(counter *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			counter.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
		}))
	}
	srvA := sseOK(&hitA)
	defer srvA.Close()
	srvB := sseOK(&hitB)
	defer srvB.Close()

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	svc1, err := core.New(t.Context(), core.Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	targetB := "disc-" + srvB.URL
	sess := svc1.CreateChatSession(targetB, core.DefaultChatParams())
	_ = svc1.Shutdown(context.Background())

	// Restart: managed service A + persisted chat snapshot arrive BEFORE async discovery returns B.
	svc2, err := core.New(t.Context(), core.Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc2.Shutdown(context.Background()) }()

	s := readyState("chat")
	s.ctx = t.Context()
	s.service = svc2
	s.managedServices = []core.EngineState{{
		ServiceID: "a", State: "running", ModelName: "Model-A", ServedModel: "A", Endpoint: srvA.URL,
	}}
	s.applyChatSnapshot(svc2.ChatSnapshot())

	// Even if a frame renders while only A is known, once async discovery arrives with B, active target resolves to B.
	tt := testUI(s.view, 1280, 900)
	tt.Frame()
	s.discovery = inferyard.ServiceDiscovery{
		Services: []inferyard.DiscoveredService{{
			PID: 9999, ProcessName: "ext-b",
			Endpoints: []inferyard.DiscoveredEndpoint{{URL: srvB.URL, Models: []string{"B"}}},
		}},
	}
	tt.Frame()

	if tgt := s.activeChatTarget(); tgt == nil || tgt.ID != targetB {
		t.Fatalf("expected async-discovered bound target %q, got %+v", targetB, tgt)
	}
	click(t, tt, l10n.TR("chat.starter.code_title"))
	tt.Frame()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc2.ChatSnapshot()
		if snap.StreamingMessageID == "" && len(snap.Sessions) > 0 && len(snap.Sessions[0].Messages) >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if hitB.Load() != 1 || hitA.Load() != 0 {
		t.Fatalf("expected request sent to bound external target B only (hitA=%d hitB=%d)", hitA.Load(), hitB.Load())
	}
	if got := svc2.ChatSnapshot().Sessions[0].TargetID; got != targetB || sess.ID != svc2.ChatSnapshot().Sessions[0].ID {
		t.Fatalf("expected persisted session target %q preserved, got %q", targetB, got)
	}
}

func TestChatOMLXDuplicateDirSendsDirectoryBasenameNotDisplayLabel(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err == nil {
			gotModel, _ = req["model"].(string)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	dir := t.TempDir()
	svc, err := core.New(t.Context(), core.Options{SettingsPath: filepath.Join(dir, "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	s := readyState("chat")
	s.ctx = t.Context()
	s.service = svc
	s.managedServices = []core.EngineState{{
		ServiceID: "svc-omlx-dup", State: "running", Model: "/models/local/Qwen",
		ModelName: "Qwen · Local", ServedModel: "Qwen", EngineName: "oMLX · 0.8.5", Family: "omlx",
		Endpoint: srv.URL, ContextSize: 32768,
	}}
	targets := s.chatTargets()
	if len(targets) != 1 || targets[0].ModelName != "Qwen · Local" || targets[0].wireModel() != "Qwen" {
		t.Fatalf("unexpected oMLX chat target for duplicate dir: %+v", targets)
	}
	tt := testUI(s.view, 1280, 900)
	tt.Frame()
	click(t, tt, l10n.TR("chat.starter.code_title"))
	tt.Frame()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.ChatSnapshot()
		if snap.StreamingMessageID == "" && len(snap.Sessions) > 0 && len(snap.Sessions[0].Messages) >= 2 &&
			snap.Sessions[0].Messages[1].Status == core.ChatStatusDone {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if gotModel != "Qwen" {
		t.Fatalf("expected oMLX chat request model = %q (directory basename), got %q", "Qwen", gotModel)
	}
}
