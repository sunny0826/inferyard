package core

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
)

func TestChatThinkTagSplitterAcrossChunkBoundaries(t *testing.T) {
	var sp thinkTagSplitter
	chunks := []string{"<thi", "nk>step 1 ", "step 2</th", "ink>final answer"}
	var gotThink, gotContent strings.Builder
	for _, ch := range chunks {
		th, ct := sp.Feed(ch)
		gotThink.WriteString(th)
		gotContent.WriteString(ct)
	}
	th, ct := sp.Flush()
	gotThink.WriteString(th)
	gotContent.WriteString(ct)
	if gotThink.String() != "step 1 step 2" {
		t.Fatalf("unexpected thinking: %q", gotThink.String())
	}
	if gotContent.String() != "final answer" {
		t.Fatalf("unexpected content: %q", gotContent.String())
	}
}

func TestChatPayloadEngineThinkingConventions(t *testing.T) {
	raw, err := buildChatRequestPayload(ChatSendRequest{
		Model: "Qwen3-8B", EngineFamily: "llama-cpp", Prompt: "hi",
		Params: ChatParams{SystemPrompt: "Be brief", ThinkingMode: false, Temperature: 0.4, TopP: 0.9, MaxTokens: 512},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	kw, ok := doc["chat_template_kwargs"].(map[string]any)
	if !ok || kw["enable_thinking"] != false {
		t.Fatalf("expected llama-cpp chat_template_kwargs.enable_thinking=false, got %#v", doc)
	}

	rawStrata, err := buildChatRequestPayload(ChatSendRequest{
		Model: "Qwen4-35B-A3B", EngineFamily: "polystrata", Prompt: "hi",
		Params: ChatParams{ThinkingMode: true, Temperature: 0.7, TopP: 0.9, MaxTokens: 1024},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var strataDoc map[string]any
	if err := json.Unmarshal(rawStrata, &strataDoc); err != nil {
		t.Fatal(err)
	}
	if strataDoc["reasoning_effort"] != "high" {
		t.Fatalf("expected polystrata qwen4-35b-a3b reasoning_effort=high, got %#v", strataDoc["reasoning_effort"])
	}
}

func TestChatStreamSSETimingsPersistenceAndRecovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			`{"choices":[{"delta":{"reasoning_content":"plan 1; "}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"plan 2"}}]}`,
			`{"choices":[{"delta":{"content":"Hello "}}]}`,
			`{"choices":[{"delta":{"content":"world"}}],"usage":{"prompt_tokens":24,"completion_tokens":40},"timings":{"predicted_n":40,"predicted_ms":500}}`,
			`[DONE]`,
		}
		for _, ev := range events {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}))
	defer srv.Close()

	settingsPath := filepath.Join(t.TempDir(), "settings.json")
	svc, err := New(t.Context(), Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	sess := svc.CreateChatSession("svc-local", DefaultChatParams())
	_, apiErr := svc.SendChatMessage(ChatSendRequest{
		SessionID: sess.ID, TargetID: "svc-local", Endpoint: srv.URL,
		Model: "Qwen3-8B", ModelLabel: "Qwen3-8B", EngineLabel: "llama.cpp", EngineFamily: "llama-cpp",
		Prompt: "say hello", Params: DefaultChatParams(),
	})
	if apiErr != nil {
		t.Fatalf("SendChatMessage failed: %+v", apiErr)
	}

	snap := waitForChatIdle(t, svc, 3*time.Second)
	if len(snap.Sessions) != 1 || len(snap.Sessions[0].Messages) != 2 {
		t.Fatalf("unexpected sessions snapshot: %+v", snap)
	}
	reply := snap.Sessions[0].Messages[1]
	if reply.Status != ChatStatusDone || reply.Thinking != "plan 1; plan 2" || reply.Content != "Hello world" {
		t.Fatalf("unexpected reply: %+v", reply)
	}
	if reply.Metrics.TTFTMs == nil || *reply.Metrics.TTFTMs <= 0 {
		t.Fatalf("expected TTFTMs > 0, got %+v", reply.Metrics)
	}
	if reply.Metrics.DecodeTokPerSec == nil || *reply.Metrics.DecodeTokPerSec < 79.9 || *reply.Metrics.DecodeTokPerSec > 80.1 {
		t.Fatalf("expected decode ~80 tok/s from timings, got %+v", reply.Metrics.DecodeTokPerSec)
	}

	// Verify persistence across a fresh Service reload.
	reloaded, err := New(t.Context(), Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reloaded.Shutdown(context.Background()) }()
	snap2 := reloaded.ChatSnapshot()
	if len(snap2.Sessions) != 1 || len(snap2.Sessions[0].Messages) != 2 || snap2.Sessions[0].Messages[1].Content != "Hello world" {
		t.Fatalf("persisted chat sessions did not reload cleanly: %+v", snap2)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(settingsPath), "chat-sessions.json")); err != nil {
		t.Fatalf("expected chat-sessions.json on disk: %v", err)
	}
}

func TestChatStreamMissingDecodeTimingsAndStop(t *testing.T) {
	blockCh := make(chan struct{})
	var slowMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		if slowMode.Load() {
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-blockCh:
			}
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"mlx reply\"}}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":20}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer close(blockCh)
	defer srv.Close()

	svc, err := New(t.Context(), Options{SettingsPath: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	// Engine without timings (e.g. mlx-lm) keeps DecodeTokPerSec nil and computes OutputThroughputTokPerSec.
	sess := svc.CreateChatSession("svc-mlx", ChatParams{ThinkingMode: false, Temperature: 0.5, TopP: 0.9, MaxTokens: 256})
	_, apiErr := svc.SendChatMessage(ChatSendRequest{
		SessionID: sess.ID, Endpoint: srv.URL, Model: "Qwen3.5-9B", EngineFamily: "mlx-lm",
		Prompt: "test mlx", Params: sess.Params,
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	snap := waitForChatIdle(t, svc, 3*time.Second)
	m := snap.Sessions[0].Messages[1].Metrics
	if m.DecodeTokPerSec != nil {
		t.Fatalf("expected nil DecodeTokPerSec when engine omits timings, got %v", *m.DecodeTokPerSec)
	}
	if m.OutputThroughputTokPerSec == nil || *m.OutputThroughputTokPerSec <= 0 {
		t.Fatalf("expected positive OutputThroughputTokPerSec fallback, got %+v", m)
	}

	// Stop mid-stream cleanly cancels HTTP request and preserves partial tokens.
	slowMode.Store(true)
	_, apiErr = svc.SendChatMessage(ChatSendRequest{
		SessionID: sess.ID, Endpoint: srv.URL, Model: "Qwen3.5-9B", EngineFamily: "mlx-lm",
		Prompt: "slow prompt", Params: sess.Params,
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := svc.ChatSnapshot()
		if len(cur.Sessions[0].Messages) >= 4 && cur.Sessions[0].Messages[3].Content == "partial" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !svc.StopChatStream() {
		t.Fatal("expected StopChatStream to cancel active stream")
	}
	afterStop := svc.ChatSnapshot()
	last := afterStop.Sessions[0].Messages[len(afterStop.Sessions[0].Messages)-1]
	if afterStop.StreamingMessageID != "" || last.Status != ChatStatusStopped || last.Content != "partial" {
		t.Fatalf("expected stopped status preserving partial text, got %+v", last)
	}
}

func TestChatEditRegenerateClearAndDelete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok reply"}}],"usage":{"prompt_tokens":8,"completion_tokens":6}}`)
	}))
	defer srv.Close()

	svc, err := New(t.Context(), Options{SettingsPath: filepath.Join(t.TempDir(), "settings.json")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Shutdown(context.Background()) }()

	sess := svc.CreateChatSession("svc-1", DefaultChatParams())
	_, _ = svc.SendChatMessage(ChatSendRequest{SessionID: sess.ID, Endpoint: srv.URL, Model: "m", Prompt: "first", Params: sess.Params})
	snap := waitForChatIdle(t, svc, 3*time.Second)
	userID := snap.Sessions[0].Messages[0].ID

	_, apiErr := svc.EditAndResendChatMessage(sess.ID, userID, ChatSendRequest{
		Endpoint: srv.URL, Model: "m", Prompt: "edited", Params: sess.Params,
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	snap = waitForChatIdle(t, svc, 3*time.Second)
	if len(snap.Sessions[0].Messages) != 2 || snap.Sessions[0].Messages[0].Content != "edited" {
		t.Fatalf("expected edited turn, got %+v", snap.Sessions[0].Messages)
	}

	_, apiErr = svc.RegenerateChatMessage(sess.ID, ChatSendRequest{Endpoint: srv.URL, Model: "m", Params: sess.Params})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	snap = waitForChatIdle(t, svc, 3*time.Second)
	if len(snap.Sessions[0].Messages) != 2 || snap.Sessions[0].Messages[1].Content != "ok reply" {
		t.Fatalf("expected regenerated turn, got %+v", snap.Sessions[0].Messages)
	}

	if !svc.ClearChatSession(sess.ID) || len(svc.ChatSnapshot().Sessions[0].Messages) != 0 {
		t.Fatal("expected ClearChatSession to clear messages")
	}
	if !svc.DeleteChatSession(sess.ID) || len(svc.ChatSnapshot().Sessions) != 0 {
		t.Fatal("expected DeleteChatSession to remove session")
	}
}

func TestChatPrematureEOFNonStreamingTimingsShutdownAndLeanEvents(t *testing.T) {
	// 1. Premature SSE EOF without [DONE] or finish_reason preserves partial content and marks error.
	eofSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial text\"}}]}\n\n")
	}))
	defer eofSrv.Close()

	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	svc, err := New(t.Context(), Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	_, off, cursor := svc.Bus.Subscribe()
	defer off()

	sess := svc.CreateChatSession("svc-eof", ChatParams{SystemPrompt: "SECRET-SYS-PROMPT", ThinkingMode: false, Temperature: 0.5, TopP: 0.9, MaxTokens: 128})
	if _, apiErr := svc.SendChatMessage(ChatSendRequest{
		SessionID: sess.ID, Endpoint: eofSrv.URL, Model: "m", Prompt: "SECRET-USER-PROMPT", Params: sess.Params,
	}); apiErr != nil {
		t.Fatal(apiErr)
	}
	snap := waitForChatIdle(t, svc, 3*time.Second)
	reply := snap.Sessions[0].Messages[1]
	if reply.Status != ChatStatusError || reply.Content != "partial text" {
		t.Fatalf("expected truncated stream error preserving partial text, got %+v", reply)
	}

	// Verify chat.updated bus events only carry revision seq and never leak chat content.
	events, _, _ := svc.Bus.After(cursor)
	sawChatEvent := false
	for _, ev := range events {
		if ev.Type != "chat.updated" {
			continue
		}
		sawChatEvent = true
		body := string(ev.Data)
		if strings.Contains(body, "SECRET-SYS-PROMPT") || strings.Contains(body, "SECRET-USER-PROMPT") || strings.Contains(body, "partial text") {
			t.Fatalf("chat.updated event leaked conversation content: %s", body)
		}
		if !strings.Contains(body, `"seq"`) {
			t.Fatalf("expected seq field in chat.updated event, got %s", body)
		}
	}
	if !sawChatEvent {
		t.Fatal("expected at least one chat.updated event")
	}

	// 2. Non-streaming JSON fallback must not fabricate TTFT or ThinkingMs.
	jsonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		time.Sleep(25 * time.Millisecond)
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"reasoning_content":"thought","content":"atomic reply"}}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`)
	}))
	defer jsonSrv.Close()

	_, apiErr := svc.SendChatMessage(ChatSendRequest{
		SessionID: sess.ID, Endpoint: jsonSrv.URL, Model: "m", Prompt: "json fallback", Params: sess.Params,
	})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	snap = waitForChatIdle(t, svc, 3*time.Second)
	last := snap.Sessions[0].Messages[len(snap.Sessions[0].Messages)-1]
	if last.Status != ChatStatusDone || last.Content != "atomic reply" || last.Thinking != "thought" {
		t.Fatalf("unexpected non-streaming reply: %+v", last)
	}
	if last.Metrics.TTFTMs != nil || last.Metrics.ThinkingMs != 0 {
		t.Fatalf("expected nil TTFT and 0 ThinkingMs for non-streaming JSON, got %+v", last.Metrics)
	}

	// 3. Graceful shutdown mid-stream persists already-streamed partial text as stopped.
	gotChunk := make(chan struct{}, 1)
	hold := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"saved before quit\"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case gotChunk <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-hold:
		}
	}))
	defer close(hold)
	defer slowSrv.Close()

	if _, apiErr := svc.SendChatMessage(ChatSendRequest{
		SessionID: sess.ID, Endpoint: slowSrv.URL, Model: "m", Prompt: "quit mid stream", Params: sess.Params,
	}); apiErr != nil {
		t.Fatal(apiErr)
	}
	<-gotChunk
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := svc.ChatSnapshot().Sessions[0]
		if cur.Messages[len(cur.Messages)-1].Content == "saved before quit" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = svc.Shutdown(context.Background())

	svc2, err := New(t.Context(), Options{SettingsPath: settingsPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc2.Shutdown(context.Background()) }()
	restored := svc2.ChatSnapshot().Sessions[0]
	finalMsg := restored.Messages[len(restored.Messages)-1]
	if finalMsg.Status != ChatStatusStopped || finalMsg.Content != "saved before quit" {
		t.Fatalf("expected partial text saved on shutdown, got status=%q content=%q", finalMsg.Status, finalMsg.Content)
	}
}

func waitForChatIdle(t *testing.T, svc *Service, timeout time.Duration) ChatSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap := svc.ChatSnapshot()
		if snap.StreamingMessageID == "" {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for chat stream to finish")
	return ChatSnapshot{}
}
