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
	"testing"
	"time"

	"inferyard/studio/internal/core"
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
