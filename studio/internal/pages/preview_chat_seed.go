//go:build ui_debug && !release

package pages

import (
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

const (
	previewChatSeedGoSnippet = "```go\n// Coalesce stream appends so the UI repaints at frame rate.\nfunc (s *ChatStream) Append(chunk string) {\n\ts.mu.Lock()\n\ts.buf.WriteString(chunk)\n\ts.mu.Unlock()\n\ts.notify()\n}\n```"
	previewChatSeedJSON      = "```json\n{\n  \"engine\": \"mlx-lm\",\n  \"memory_mode\": \"unified_memory\",\n  \"kv_cache\": \"q8_0\",\n  \"context_length\": 65536\n}\n```"
	previewChatSimGoSnippet  = "```go\ntype StreamMetrics struct {\n\tTTFTMs          int64   // Time to first token\n\tDecodeTokPerSec float64 // Engine decode speed\n}\n```\n\n"
)

func ptrInt64(v int64) *int64       { return &v }
func ptrFloat64(v float64) *float64 { return &v }

func previewChatWorkspaceScene(s *viewState) {
	previewMultiServicesScene(s)
	s.selected, s.detailID, s.uiWorkspace = "chat", "", workspaceInference
}

func previewChatRemoteScene(s *viewState) {
	previewNodeRemoteServicesScene(s)
	s.selected, s.detailID, s.uiWorkspace = "chat", "", workspaceInference
}

func (p *previewSession) initChatForScene(sceneKey string) {
	p.chatSeq, p.chatStreamSeq = 0, 0
	if p.state == nil {
		return
	}
	p.state.chatResetState()
	switch sceneKey {
	case "preview.scene.chat_workspace":
		p.seedWorkspaceChatState()
	case "preview.scene.chat_remote":
		p.seedRemoteChatState()
	}
}

func previewChatWorkspaceTargets() []chatTarget {
	localName := l10n.TR("chat.machine.local")
	return []chatTarget{
		{
			ID: "svc-local-qwen3", Kind: chatTargetLocalManaged, MachineName: localName,
			ModelName: "Qwen3-8B-Q4_K_M", ServedModel: "Qwen3-8B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 32768, Endpoint: "http://127.0.0.1:8080/v1", SupportsDecodeTiming: true,
		},
		{
			ID: "svc-local-mlx", Kind: chatTargetLocalManaged, MachineName: localName,
			ModelName: "Qwen3.5-9B-4bit", ServedModel: "Qwen3.5-9B-4bit", EngineName: "mlx-lm", EngineFamily: "mlx-lm",
			ContextLength: 65536, Endpoint: "http://127.0.0.1:8081/v1", WebUIUnavailable: true, SupportsDecodeTiming: false,
		},
		{
			ID: "svc-ext-lmstudio", Kind: chatTargetDiscovered, MachineName: localName,
			ModelName: "Qwen3-14B-UD-Q4_K_XL", ServedModel: "Qwen3-14B-UD-Q4_K_XL", EngineName: "LM Studio", EngineFamily: "lmstudio",
			ContextLength: 32768, Endpoint: "http://127.0.0.1:1234/v1", SupportsDecodeTiming: false,
		},
		{
			ID: "svc-remote-rtx", Kind: chatTargetRemote, MachineName: "Win-RTX4090",
			ModelName: "Qwen3-32B-Q4_K_M", ServedModel: "Qwen3-32B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 65536, Endpoint: "http://127.0.0.1:48861/v1", IsRemote: true,
			NeedsTunnel: true, TunnelOpened: true, TunnelLocalPort: 48861, SupportsDecodeTiming: true,
		},
	}
}

func previewChatWorkspaceSessions(now time.Time) []core.ChatSession {
	sess1Content := l10n.TR("preview.chat.seed.sess1.assistant_intro") + "\n\n" +
		previewChatSeedGoSnippet + "\n\n" + l10n.TR("preview.chat.seed.sess1.assistant_outro")
	sess2Content := l10n.TR("preview.chat.seed.sess2.assistant_intro") + "\n\n" + previewChatSeedJSON
	return []core.ChatSession{
		{
			ID: "sess-1", Title: l10n.TR("preview.chat.seed.sess1.title"), TargetID: "svc-local-qwen3",
			Params: core.DefaultChatParams(), UpdatedAt: now.Add(-3 * time.Minute),
			Messages: []core.ChatMessage{
				{
					ID: "m-1", Role: "user", Status: core.ChatStatusDone, CreatedAt: now.Add(-4 * time.Minute),
					Content: l10n.TR("preview.chat.seed.sess1.user1"),
				},
				{
					ID: "m-2", Role: "assistant", Status: core.ChatStatusDone, CreatedAt: now.Add(-3 * time.Minute),
					ModelLabel: "Qwen3-8B-Q4_K_M", EngineLabel: "llama.cpp",
					Thinking: l10n.TR("preview.chat.seed.sess1.think1"), Content: sess1Content,
					Metrics: core.ChatTurnMetrics{
						TTFTMs: ptrInt64(340), DecodeTokPerSec: ptrFloat64(68.4),
						PromptTokens: 128, CompletionTokens: 214, ThinkingMs: 1180,
					},
				},
			},
		},
		{
			ID: "sess-2", Title: l10n.TR("preview.chat.seed.sess2.title"), TargetID: "svc-local-mlx",
			Params: core.ChatParams{ThinkingMode: false, Temperature: 0.3, TopP: 0.9, MaxTokens: 1024},
			UpdatedAt: now.Add(-28 * time.Minute),
			Messages: []core.ChatMessage{
				{
					ID: "m-3", Role: "user", Status: core.ChatStatusDone, CreatedAt: now.Add(-29 * time.Minute),
					Content: l10n.TR("preview.chat.seed.sess2.user1"),
				},
				{
					ID: "m-4", Role: "assistant", Status: core.ChatStatusDone, CreatedAt: now.Add(-28 * time.Minute),
					ModelLabel: "Qwen3.5-9B-4bit", EngineLabel: "mlx-lm", Content: sess2Content,
					Metrics: core.ChatTurnMetrics{
						TTFTMs: ptrInt64(290), OutputThroughputTokPerSec: ptrFloat64(54.2),
						PromptTokens: 96, CompletionTokens: 142,
					},
				},
			},
		},
		{
			ID: "sess-3", Title: l10n.TR("preview.chat.seed.sess3.title"), TargetID: "svc-remote-rtx",
			Params: core.DefaultChatParams(), UpdatedAt: now.Add(-3 * time.Hour),
		},
	}
}

func (p *previewSession) seedWorkspaceChatState() {
	s := p.state
	s.chat.previewTargets = previewChatWorkspaceTargets()
	s.chat.previewTargetsActive = true
	s.chat.sessions = previewChatWorkspaceSessions(p.now())
	s.chat.activeSessionID = "sess-1"
	s.chat.selectedTargetID = "svc-local-qwen3"
	s.chat.autoFollow = true
	p.chatSeq = 10
	s.syncChatParamInputs()
}

func (p *previewSession) seedRemoteChatState() {
	now := p.now()
	targets := []chatTarget{
		{
			ID: "svc-remote-unmapped", Kind: chatTargetRemote, MachineName: "Win-RTX4090",
			ModelName: "Qwen3-32B-Q4_K_M", ServedModel: "Qwen3-32B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 65536, Endpoint: "", IsRemote: true,
			NeedsTunnel: true, TunnelOpened: false, TunnelLocalPort: 48861, SupportsDecodeTiming: true,
		},
		{
			ID: "svc-local-fallback", Kind: chatTargetLocalManaged, MachineName: l10n.TR("chat.machine.local"),
			ModelName: "Qwen3-8B-Q4_K_M", ServedModel: "Qwen3-8B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 32768, Endpoint: "http://127.0.0.1:8080/v1", SupportsDecodeTiming: true, BusyBenchmark: true,
		},
	}
	sessions := []core.ChatSession{
		{
			ID: "sess-remote-1", TargetID: "svc-remote-unmapped",
			Params: core.DefaultChatParams(), UpdatedAt: now,
		},
	}
	s := p.state
	s.chat.previewTargets = targets
	s.chat.previewTargetsActive = true
	s.chat.sessions = sessions
	s.chat.activeSessionID = "sess-remote-1"
	s.chat.selectedTargetID = "svc-remote-unmapped"
	s.chat.autoFollow = true
	p.chatSeq = 20
	s.syncChatParamInputs()
}
