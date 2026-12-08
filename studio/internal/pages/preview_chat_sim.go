//go:build ui_debug && !release

package pages

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"inferyard/studio/internal/l10n"
)

func (p *previewSession) newDerivedChatState() *previewChatState {
	targets := p.collectSceneChatTargets()
	st := &previewChatState{
		targets:    targets,
		autoFollow: true,
		seqCounter: 30,
	}
	if len(targets) > 0 {
		st.selectedTargetID = targets[0].ID
		st.sessions = []chatSession{{
			ID: "sess-derived-1", Title: l10n.TR("preview.chat.new_session_title"),
			TargetID: targets[0].ID, Params: defaultChatParams(), UpdatedAt: p.now(),
		}}
		st.activeSessionID = "sess-derived-1"
		st.syncParamInputs()
	}
	return st
}

func (p *previewSession) collectSceneChatTargets() []chatTarget {
	if p.state == nil {
		return nil
	}
	localName := l10n.TR("preview.chat.machine.local")
	var out []chatTarget
	seen := map[string]bool{}
	for _, svc := range p.state.managedServices {
		if svc.State != "running" {
			continue
		}
		ep, ok := serviceLocalURL(svc)
		if !ok {
			continue
		}
		id := "svc-" + cmp.Or(svc.ServiceID, svc.ModelName, svc.Model)
		if seen[id] {
			continue
		}
		seen[id] = true
		ctxLen := int(svc.ContextSize)
		if ctxLen <= 0 {
			ctxLen = 32768
		}
		out = append(out, chatTarget{
			ID: id, Kind: chatTargetLocalManaged, MachineName: localName,
			ModelName: cmp.Or(svc.ModelName, displayName(svc.Model)), EngineName: cmp.Or(svc.EngineName, svc.Family),
			EngineFamily: svc.Family, ContextLength: ctxLen, Endpoint: normalizeOpenAIBaseURL(ep),
			WebUIUnavailable:     svc.WebUIDisabled || svc.Family == "mlx-lm",
			SupportsDecodeTiming: svc.Family == "llama-cpp" || svc.Family == "polystrata" || svc.Family == "ninfer",
		})
	}
	for _, disc := range p.state.discovery.Services {
		for _, ep := range disc.Endpoints {
			if strings.TrimSpace(ep.URL) == "" {
				continue
			}
			model := disc.ProcessName
			if len(ep.Models) > 0 && strings.TrimSpace(ep.Models[0]) != "" {
				model = ep.Models[0]
			}
			id := "disc-" + ep.URL
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, chatTarget{
				ID: id, Kind: chatTargetDiscovered, MachineName: localName,
				ModelName: model, EngineName: cmp.Or(disc.ProcessName, "OpenAI API"),
				ContextLength: 32768, Endpoint: normalizeOpenAIBaseURL(ep.URL),
			})
		}
	}
	for _, node := range p.state.nodes.snapshots {
		if !node.Online {
			continue
		}
		for _, svc := range node.Services {
			if svc.State != "running" {
				continue
			}
			id := "remote-" + node.Record.NodeID + "-" + svc.ServiceID
			if seen[id] {
				continue
			}
			seen[id] = true
			tunnel := p.state.tunnelForService(node.Record.NodeID, svc.ServiceID)
			endpoint := ""
			localPort := 48861
			if tunnel != nil {
				endpoint, localPort = tunnel.LocalURL, tunnel.LocalPort
			}
			ctxLen := int(svc.ContextSize)
			if ctxLen <= 0 {
				ctxLen = 32768
			}
			out = append(out, chatTarget{
				ID: id, Kind: chatTargetRemote, MachineName: cmp.Or(node.Record.DisplayName, node.Record.NodeID),
				ModelName: cmp.Or(svc.ModelName, displayName(svc.Model)), EngineName: cmp.Or(svc.EngineName, svc.Family),
				EngineFamily: svc.Family, ContextLength: ctxLen, Endpoint: endpoint,
				IsRemote: true, NeedsTunnel: true, TunnelOpened: tunnel != nil, TunnelLocalPort: localPort,
				SupportsDecodeTiming: svc.Family == "llama-cpp" || svc.Family == "polystrata" || svc.Family == "ninfer",
			})
		}
	}
	return out
}

func (p *previewSession) chatMarkCopied(key string) {
	st := p.ensureChatState()
	st.copiedKey = key
	st.copiedUntil = p.now().Add(1500 * time.Millisecond)
	p.cancelEvents("chat-copy")
	p.after("chat-copy", 1500*time.Millisecond, func() {
		if st.copiedKey == key {
			st.copiedKey = ""
			st.copiedUntil = time.Time{}
		}
	})
	if p.state != nil {
		p.state.enqueueStatusToast(l10n.TR("preview.chat.toast.copied"))
	}
}

func (p *previewSession) chatIsCopied(key string) bool {
	if p.chat == nil || p.chat.copiedKey != key || p.chat.copiedUntil.IsZero() {
		return false
	}
	return p.now().Before(p.chat.copiedUntil)
}

func (p *previewSession) chatScrollToBottom() {
	if p.chat != nil {
		p.chat.autoFollow = true
	}
}

func (p *previewSession) chatRemoveAllTargets() {
	if p.chat == nil {
		return
	}
	p.chatStopStream()
	p.chat.targets = nil
	p.chat.selectedTargetID = ""
	if p.state != nil && p.state.selected == previewChatPageID {
		p.state.selected = "services"
	}
}

func (p *previewSession) chatSelectTarget(targetID string) {
	st := p.ensureChatState()
	st.selectedTargetID = targetID
	if sess := st.activeSession(); sess != nil {
		sess.TargetID = targetID
	}
}

func (p *previewSession) chatSelectSession(sessionID string) {
	st := p.ensureChatState()
	st.activeSessionID = sessionID
	st.historyOpen = false
	if sess := st.activeSession(); sess != nil {
		if sess.TargetID != "" {
			for _, t := range st.targets {
				if t.ID == sess.TargetID {
					st.selectedTargetID = sess.TargetID
					break
				}
			}
		}
		st.syncParamInputs()
	}
	st.autoFollow = true
}

func (p *previewSession) chatNewSession() {
	st := p.ensureChatState()
	st.seqCounter++
	id := fmt.Sprintf("sess-%d", st.seqCounter)
	params := defaultChatParams()
	if cur := st.activeSession(); cur != nil {
		params = cur.Params
	}
	newSess := chatSession{
		ID: id, Title: l10n.TR("preview.chat.new_session_title"),
		TargetID: st.selectedTargetID, Params: params, UpdatedAt: p.now(),
	}
	st.sessions = append([]chatSession{newSess}, st.sessions...)
	st.activeSessionID = id
	st.historyOpen = false
	st.autoFollow = true
	st.syncParamInputs()
}

func (p *previewSession) chatDeleteSession(sessionID string) {
	st := p.ensureChatState()
	if st.streamingSessionID == sessionID {
		p.chatStopStream()
	}
	kept := make([]chatSession, 0, len(st.sessions))
	for _, s := range st.sessions {
		if s.ID != sessionID {
			kept = append(kept, s)
		}
	}
	st.sessions = kept
	if len(st.sessions) == 0 {
		p.chatNewSession()
		return
	}
	if st.activeSessionID == sessionID {
		p.chatSelectSession(st.sessions[0].ID)
	}
}

func (p *previewSession) chatClearActiveSession() {
	st := p.ensureChatState()
	if st.activeSessionStreaming() {
		p.chatStopStream()
	}
	if sess := st.activeSession(); sess != nil {
		sess.Messages = nil
		sess.Title = l10n.TR("preview.chat.new_session_title")
		sess.UpdatedAt = p.now()
	}
}

func (p *previewSession) chatOpenRemoteTunnel() {
	st := p.ensureChatState()
	target := st.activeTarget()
	if target == nil || !target.IsRemote || target.TunnelOpened {
		return
	}
	port := cmp.Or(target.TunnelLocalPort, 48861)
	target.TunnelOpened = true
	target.TunnelLocalPort = port
	target.Endpoint = fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	if p.state != nil {
		p.state.enqueueStatusToast(l10n.TRf("preview.chat.toast.tunnel_opened", "port", port))
	}
}

func (p *previewSession) chatSendPrompt(prompt string) {
	st := p.ensureChatState()
	text := strings.TrimSpace(prompt)
	target := st.activeTarget()
	if text == "" || target == nil || !target.ready() || st.isStreaming() {
		return
	}
	sess := st.activeSession()
	if sess == nil {
		p.chatNewSession()
		sess = st.activeSession()
	}
	st.draft = ""
	if len(sess.Messages) == 0 {
		runes := []rune(text)
		if len(runes) > 22 {
			sess.Title = string(runes[:22]) + "…"
		} else {
			sess.Title = text
		}
	}
	st.seqCounter++
	sess.Messages = append(sess.Messages, chatMessage{
		ID: fmt.Sprintf("u-%d", st.seqCounter), Role: "user",
		Content: text, Status: chatStatusDone, CreatedAt: p.now(),
	})
	sess.UpdatedAt = p.now()
	p.startSimulatedAssistantTurn(sess, *target, text)
}

func (p *previewSession) chatRegenerateLast() {
	st := p.ensureChatState()
	sess, target := st.activeSession(), st.activeTarget()
	if sess == nil || target == nil || !target.ready() || st.isStreaming() || len(sess.Messages) == 0 {
		return
	}
	if sess.Messages[len(sess.Messages)-1].Role == "assistant" {
		sess.Messages = sess.Messages[:len(sess.Messages)-1]
	}
	lastPrompt := ""
	for i := len(sess.Messages) - 1; i >= 0; i-- {
		if sess.Messages[i].Role == "user" {
			lastPrompt = sess.Messages[i].Content
			break
		}
	}
	if lastPrompt == "" {
		return
	}
	p.startSimulatedAssistantTurn(sess, *target, lastPrompt)
}

func (p *previewSession) chatStopStream() {
	st := p.ensureChatState()
	if !st.isStreaming() {
		return
	}
	p.cancelEvents("chat-stream")
	st.streamSeq++
	for i := range st.sessions {
		if st.sessions[i].ID != st.streamingSessionID {
			continue
		}
		for j := range st.sessions[i].Messages {
			if st.sessions[i].Messages[j].ID == st.streamingMsgID {
				st.sessions[i].Messages[j].Status = chatStatusStopped
				break
			}
		}
	}
	st.streamingSessionID, st.streamingMsgID = "", ""
}

func (p *previewSession) startSimulatedAssistantTurn(sess *chatSession, target chatTarget, prompt string) {
	st := p.ensureChatState()
	st.seqCounter++
	msgID := fmt.Sprintf("a-%d", st.seqCounter)
	st.streamSeq++
	seq := st.streamSeq
	st.autoFollow = true

	if p.failNext {
		p.failNext = false
		sess.Messages = append(sess.Messages, chatMessage{
			ID: msgID, Role: "assistant", Status: chatStatusError,
			ModelLabel: target.ModelName, EngineLabel: target.EngineName,
			ErrorText: l10n.TR("preview.chat.error.stream_failed"), CreatedAt: p.now(),
		})
		return
	}

	initialStatus := chatStatusStreaming
	if sess.Params.ThinkingMode {
		initialStatus = chatStatusThinking
	}
	sess.Messages = append(sess.Messages, chatMessage{
		ID: msgID, Role: "assistant", Status: initialStatus,
		ModelLabel: target.ModelName, EngineLabel: target.EngineName,
		ThinkingExpanded: false, CreatedAt: p.now(),
	})
	st.streamingSessionID, st.streamingMsgID = sess.ID, msgID

	thinkChunks := []string{}
	if sess.Params.ThinkingMode {
		thinkChunks = []string{
			l10n.TR("preview.chat.sim.think_1"),
			l10n.TR("preview.chat.sim.think_2"),
			l10n.TR("preview.chat.sim.think_3"),
		}
	}
	replyChunks := []string{
		l10n.TRf("preview.chat.sim.reply_1", "prompt", truncateRunes(prompt, 18)),
		previewChatSimGoSnippet,
		l10n.TR("preview.chat.sim.reply_3"),
		l10n.TR("preview.chat.sim.reply_4"),
	}

	delay := 120 * time.Millisecond
	thinkStep := 180 * time.Millisecond
	streamStep := 140 * time.Millisecond

	findMsg := func() *chatMessage {
		if st.streamSeq != seq {
			return nil
		}
		for i := range st.sessions {
			if st.sessions[i].ID != sess.ID {
				continue
			}
			for j := range st.sessions[i].Messages {
				if st.sessions[i].Messages[j].ID == msgID {
					return &st.sessions[i].Messages[j]
				}
			}
		}
		return nil
	}

	for idx, chunk := range thinkChunks {
		chunkCopy, stepIdx := chunk, idx+1
		p.after("chat-stream", delay, func() {
			msg := findMsg()
			if msg == nil {
				return
			}
			msg.Status = chatStatusThinking
			msg.Thinking += chunkCopy
			msg.Metrics.ThinkingMs = int64(stepIdx) * 320
			st.autoFollow = true
		})
		delay += thinkStep
	}

	ttft := int64(280)
	if target.IsRemote {
		ttft = 410
	}
	baseRate := 71.6
	if target.IsRemote {
		baseRate = 94.2
	} else if !target.SupportsDecodeTiming {
		baseRate = 56.8
	}

	for idx, chunk := range replyChunks {
		chunkCopy, stepIdx, isLast := chunk, idx+1, idx == len(replyChunks)-1
		p.after("chat-stream", delay, func() {
			msg := findMsg()
			if msg == nil {
				return
			}
			msg.Status = chatStatusStreaming
			msg.Content += chunkCopy
			msg.Metrics.TTFTMs = ptrInt64(ttft)
			msg.Metrics.PromptTokens = max(48, len([]rune(prompt))*2)
			msg.Metrics.CompletionTokens = stepIdx * 38
			rate := baseRate + float64(stepIdx%2)*1.4
			if target.SupportsDecodeTiming {
				msg.Metrics.DecodeTokPerSec = ptrFloat64(rate)
			} else {
				msg.Metrics.OutputThroughputTokPerSec = ptrFloat64(rate)
			}
			if isLast {
				msg.Status = chatStatusDone
				st.streamingSessionID, st.streamingMsgID = "", ""
			}
			st.autoFollow = true
		})
		delay += streamStep
	}
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "…"
}

func formatContextK(tokens int) string {
	if tokens >= 1024 {
		k := float64(tokens) / 1024.0
		if tokens%1024 == 0 {
			return fmt.Sprintf("%dK", tokens/1024)
		}
		return fmt.Sprintf("%.1fK", k)
	}
	return fmt.Sprintf("%d", tokens)
}
