//go:build ui_debug && !release

package pages

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
	"inferyard/studio/internal/l10n"
)

const previewChatPageID = "chat_preview"

type chatTargetKind string

const (
	chatTargetLocalManaged chatTargetKind = "local_managed"
	chatTargetDiscovered   chatTargetKind = "discovered"
	chatTargetRemote       chatTargetKind = "remote"
)

type chatTarget struct {
	ID                   string
	Kind                 chatTargetKind
	MachineName          string
	ModelName            string
	EngineName           string
	EngineFamily         string
	ContextLength        int
	Endpoint             string
	IsRemote             bool
	NeedsTunnel          bool
	TunnelOpened         bool
	TunnelLocalPort      int
	WebUIUnavailable     bool
	SupportsDecodeTiming bool
	BusyBenchmark        bool
}

func (t chatTarget) ready() bool {
	if t.ID == "" {
		return false
	}
	if t.IsRemote && t.NeedsTunnel && !t.TunnelOpened {
		return false
	}
	return strings.TrimSpace(t.Endpoint) != ""
}

func (t chatTarget) displayLabel(c *ui.Context) string {
	base := t.ModelName
	if t.EngineName != "" {
		base += " · " + t.EngineName
	}
	if t.IsRemote {
		if t.TunnelOpened && t.TunnelLocalPort > 0 {
			return fmt.Sprintf("%s · %s (:%d)", t.MachineName, base, t.TunnelLocalPort)
		}
		return fmt.Sprintf("%s · %s (%s)", t.MachineName, base, tr(c, "preview.chat.target.unmapped"))
	}
	if t.Kind == chatTargetDiscovered {
		return fmt.Sprintf("%s · %s", base, tr(c, "preview.chat.target.external"))
	}
	return base
}

type chatTurnMetrics struct {
	TTFTMs                    *int64
	DecodeTokPerSec           *float64
	OutputThroughputTokPerSec *float64
	PromptTokens              int
	CompletionTokens          int
	ThinkingMs                int64
}

type chatMessageStatus string

const (
	chatStatusDone      chatMessageStatus = "done"
	chatStatusThinking  chatMessageStatus = "thinking"
	chatStatusStreaming chatMessageStatus = "streaming"
	chatStatusStopped   chatMessageStatus = "stopped"
	chatStatusError     chatMessageStatus = "error"
)

type chatMessage struct {
	ID               string
	Role             string
	Content          string
	Thinking         string
	ThinkingExpanded bool
	Status           chatMessageStatus
	ErrorText        string
	Metrics          chatTurnMetrics
	ModelLabel       string
	EngineLabel      string
	CreatedAt        time.Time
}

type chatParams struct {
	SystemPrompt string
	ThinkingMode bool
	Temperature  float64
	TopP         float64
	MaxTokens    int
}

func defaultChatParams() chatParams {
	return chatParams{
		ThinkingMode: true,
		Temperature:  0.7,
		TopP:         0.9,
		MaxTokens:    2048,
	}
}

type chatSession struct {
	ID        string
	Title     string
	TargetID  string
	Messages  []chatMessage
	Params    chatParams
	UpdatedAt time.Time
}

type chatContentBlock struct {
	IsCode bool
	Lang   string
	Text   string
}

func parseChatBlocks(raw string) []chatContentBlock {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var blocks []chatContentBlock
	var proseBuf []string
	var codeBuf []string
	inCode := false
	codeLang := ""

	flushProse := func() {
		if len(proseBuf) == 0 {
			return
		}
		text := strings.TrimSpace(strings.Join(proseBuf, "\n"))
		proseBuf = proseBuf[:0]
		if text != "" {
			blocks = append(blocks, chatContentBlock{Text: text})
		}
	}
	flushCode := func() {
		code := strings.TrimRight(strings.Join(codeBuf, "\n"), "\n")
		codeBuf = codeBuf[:0]
		blocks = append(blocks, chatContentBlock{IsCode: true, Lang: codeLang, Text: code})
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				flushProse()
				inCode = true
				codeLang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
			} else {
				flushCode()
				inCode = false
				codeLang = ""
			}
			continue
		}
		if inCode {
			codeBuf = append(codeBuf, line)
		} else {
			proseBuf = append(proseBuf, line)
		}
	}
	if inCode {
		flushCode()
	} else {
		flushProse()
	}
	return blocks
}

type previewChatState struct {
	sessions           []chatSession
	activeSessionID    string
	targets            []chatTarget
	selectedTargetID   string
	draft              string
	historyOpen        bool
	historyQuery       string
	paramsOpen         bool
	tempInput          string
	topPInput          string
	maxTokensInput     string
	scroll             ui.ScrollState
	autoFollow         bool
	streamingSessionID string
	streamingMsgID     string
	streamSeq          uint64
	seqCounter         int
}

func ptrInt64(v int64) *int64       { return &v }
func ptrFloat64(v float64) *float64 { return &v }

func (p *previewSession) ensureChatState() *previewChatState {
	if p.chat == nil {
		p.chat = p.newWorkspaceChatState()
	}
	return p.chat
}

func (p *previewSession) previewChatSelected() bool {
	return p.state != nil && p.state.selected == previewChatPageID
}

func (p *previewSession) openChatPreview() {
	if p.state == nil {
		return
	}
	p.ensureChatState()
	p.state.selected = previewChatPageID
	p.state.detailID = ""
	p.state.uiWorkspace = workspaceInference
}

func previewChatWorkspaceScene(s *viewState) {
	previewMultiServicesScene(s)
	s.selected, s.detailID, s.uiWorkspace = previewChatPageID, "", workspaceInference
}

func previewChatRemoteScene(s *viewState) {
	previewNodeRemoteServicesScene(s)
	s.selected, s.detailID, s.uiWorkspace = previewChatPageID, "", workspaceInference
}

func previewChatEmptyScene(s *viewState) {
	s.managedServices, s.discovery = nil, inferyard.ServiceDiscovery{}
	s.engineState = core.EngineState{State: "stopped"}
	s.selected, s.detailID, s.uiWorkspace = previewChatPageID, "", workspaceInference
}

func (p *previewSession) initChatForScene(sceneKey string) {
	switch sceneKey {
	case "preview.scene.chat_workspace":
		p.chat = p.newWorkspaceChatState()
	case "preview.scene.chat_remote":
		p.chat = p.newRemoteChatState()
	case "preview.scene.chat_empty":
		p.chat = p.newEmptyChatState()
	default:
		p.chat = p.newWorkspaceChatState()
	}
}

const (
	previewChatSeedGoSnippet = "```go\nfunc (s *ChatStream) Append(chunk string) {\n\ts.mu.Lock()\n\ts.buf.WriteString(chunk)\n\ts.mu.Unlock()\n\ts.notify()\n}\n```"
	previewChatSeedJSON      = "```json\n{\n  \"engine\": \"mlx-lm\",\n  \"memory_mode\": \"unified_memory\",\n  \"kv_cache\": \"q8_0\"\n}\n```"
	previewChatSimGoSnippet  = "```go\ntype StreamMetrics struct {\n\tTTFTMs          int64\n\tDecodeTokPerSec float64\n}\n```\n\n"
)

func (p *previewSession) newWorkspaceChatState() *previewChatState {
	now := p.now()
	localName := l10n.TR("preview.chat.machine.local")
	targets := []chatTarget{
		{
			ID: "svc-local-qwen3", Kind: chatTargetLocalManaged, MachineName: localName,
			ModelName: "Qwen3-8B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 32768, Endpoint: "http://127.0.0.1:8080/v1", SupportsDecodeTiming: true,
		},
		{
			ID: "svc-local-mlx", Kind: chatTargetLocalManaged, MachineName: localName,
			ModelName: "Qwen3.5-9B-4bit", EngineName: "mlx-lm", EngineFamily: "mlx-lm",
			ContextLength: 65536, Endpoint: "http://127.0.0.1:8081/v1", WebUIUnavailable: true, SupportsDecodeTiming: false,
		},
		{
			ID: "svc-ext-lmstudio", Kind: chatTargetDiscovered, MachineName: localName,
			ModelName: "Qwen3-14B-UD-Q4_K_XL", EngineName: "LM Studio", EngineFamily: "lmstudio",
			ContextLength: 32768, Endpoint: "http://127.0.0.1:1234/v1", SupportsDecodeTiming: false,
		},
		{
			ID: "svc-remote-rtx", Kind: chatTargetRemote, MachineName: "Win-RTX4090",
			ModelName: "Qwen3-32B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 65536, Endpoint: "http://127.0.0.1:48861/v1", IsRemote: true,
			NeedsTunnel: true, TunnelOpened: true, TunnelLocalPort: 48861, SupportsDecodeTiming: true,
		},
	}
	sess1Content := l10n.TR("preview.chat.seed.sess1.assistant_intro") + "\n\n" +
		previewChatSeedGoSnippet + "\n\n" + l10n.TR("preview.chat.seed.sess1.assistant_outro")
	sess2Content := l10n.TR("preview.chat.seed.sess2.assistant_intro") + "\n\n" + previewChatSeedJSON
	sessions := []chatSession{
		{
			ID: "sess-1", Title: l10n.TR("preview.chat.seed.sess1.title"), TargetID: "svc-local-qwen3",
			Params: defaultChatParams(), UpdatedAt: now.Add(-3 * time.Minute),
			Messages: []chatMessage{
				{
					ID: "m-1", Role: "user", Status: chatStatusDone, CreatedAt: now.Add(-4 * time.Minute),
					Content: l10n.TR("preview.chat.seed.sess1.user1"),
				},
				{
					ID: "m-2", Role: "assistant", Status: chatStatusDone, CreatedAt: now.Add(-3 * time.Minute),
					ModelLabel: "Qwen3-8B-Q4_K_M", EngineLabel: "llama.cpp",
					Thinking: l10n.TR("preview.chat.seed.sess1.think1"), ThinkingExpanded: false,
					Content: sess1Content,
					Metrics: chatTurnMetrics{
						TTFTMs: ptrInt64(340), DecodeTokPerSec: ptrFloat64(68.4),
						PromptTokens: 128, CompletionTokens: 214, ThinkingMs: 1180,
					},
				},
			},
		},
		{
			ID: "sess-2", Title: l10n.TR("preview.chat.seed.sess2.title"), TargetID: "svc-local-mlx",
			Params: chatParams{ThinkingMode: false, Temperature: 0.3, TopP: 0.9, MaxTokens: 1024},
			UpdatedAt: now.Add(-28 * time.Minute),
			Messages: []chatMessage{
				{
					ID: "m-3", Role: "user", Status: chatStatusDone, CreatedAt: now.Add(-29 * time.Minute),
					Content: l10n.TR("preview.chat.seed.sess2.user1"),
				},
				{
					ID: "m-4", Role: "assistant", Status: chatStatusDone, CreatedAt: now.Add(-28 * time.Minute),
					ModelLabel: "Qwen3.5-9B-4bit", EngineLabel: "mlx-lm",
					Content: sess2Content,
					Metrics: chatTurnMetrics{
						TTFTMs: ptrInt64(290), OutputThroughputTokPerSec: ptrFloat64(54.2),
						PromptTokens: 96, CompletionTokens: 142,
					},
				},
			},
		},
		{
			ID: "sess-3", Title: l10n.TR("preview.chat.seed.sess3.title"), TargetID: "svc-remote-rtx",
			Params: defaultChatParams(), UpdatedAt: now.Add(-3 * time.Hour),
		},
	}
	st := &previewChatState{
		sessions: sessions, activeSessionID: "sess-1", targets: targets,
		selectedTargetID: "svc-local-qwen3", autoFollow: true, seqCounter: 10,
	}
	st.syncParamInputs()
	return st
}

func (p *previewSession) newRemoteChatState() *previewChatState {
	now := p.now()
	targets := []chatTarget{
		{
			ID: "svc-remote-unmapped", Kind: chatTargetRemote, MachineName: "Win-RTX4090",
			ModelName: "Qwen3-32B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 65536, Endpoint: "", IsRemote: true,
			NeedsTunnel: true, TunnelOpened: false, TunnelLocalPort: 48861, SupportsDecodeTiming: true,
		},
		{
			ID: "svc-local-fallback", Kind: chatTargetLocalManaged, MachineName: l10n.TR("preview.chat.machine.local"),
			ModelName: "Qwen3-8B-Q4_K_M", EngineName: "llama.cpp", EngineFamily: "llama-cpp",
			ContextLength: 32768, Endpoint: "http://127.0.0.1:8080/v1", SupportsDecodeTiming: true, BusyBenchmark: true,
		},
	}
	sessions := []chatSession{
		{
			ID: "sess-remote-1", Title: l10n.TR("preview.chat.new_session_title"),
			TargetID: "svc-remote-unmapped", Params: defaultChatParams(), UpdatedAt: now,
		},
	}
	st := &previewChatState{
		sessions: sessions, activeSessionID: "sess-remote-1", targets: targets,
		selectedTargetID: "svc-remote-unmapped", autoFollow: true, seqCounter: 20,
	}
	st.syncParamInputs()
	return st
}

func (p *previewSession) newEmptyChatState() *previewChatState {
	st := &previewChatState{
		sessions: []chatSession{{
			ID: "sess-empty", Title: l10n.TR("preview.chat.new_session_title"),
			Params: defaultChatParams(), UpdatedAt: p.now(),
		}},
		activeSessionID: "sess-empty", autoFollow: true, seqCounter: 30,
	}
	st.syncParamInputs()
	return st
}

func (st *previewChatState) activeSession() *chatSession {
	for i := range st.sessions {
		if st.sessions[i].ID == st.activeSessionID {
			return &st.sessions[i]
		}
	}
	if len(st.sessions) > 0 {
		st.activeSessionID = st.sessions[0].ID
		return &st.sessions[0]
	}
	return nil
}

func (st *previewChatState) activeTarget() *chatTarget {
	for i := range st.targets {
		if st.targets[i].ID == st.selectedTargetID {
			return &st.targets[i]
		}
	}
	if len(st.targets) > 0 {
		st.selectedTargetID = st.targets[0].ID
		return &st.targets[0]
	}
	return nil
}

func (st *previewChatState) isStreaming() bool {
	return st.streamingMsgID != ""
}

func (st *previewChatState) activeSessionStreaming() bool {
	return st.streamingMsgID != "" && st.streamingSessionID == st.activeSessionID
}

func (st *previewChatState) estimatedContextTokens() int {
	sess := st.activeSession()
	if sess == nil {
		return 0
	}
	total := len([]rune(sess.Params.SystemPrompt)) / 2
	for _, m := range sess.Messages {
		if m.Metrics.PromptTokens > 0 || m.Metrics.CompletionTokens > 0 {
			total += m.Metrics.PromptTokens + m.Metrics.CompletionTokens
		} else {
			total += max(12, (len([]rune(m.Content))+len([]rune(m.Thinking)))/2)
		}
	}
	return total
}

func (st *previewChatState) syncParamInputs() {
	sess := st.activeSession()
	if sess == nil {
		return
	}
	st.tempInput = fmt.Sprintf("%.2g", sess.Params.Temperature)
	st.topPInput = fmt.Sprintf("%.2g", sess.Params.TopP)
	st.maxTokensInput = fmt.Sprintf("%d", sess.Params.MaxTokens)
}
