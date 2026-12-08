//go:build ui_debug && !release

package pages

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/l10n"
)

func (p *previewSession) chatMarkCopied(key string) {
	if p.state == nil {
		return
	}
	st := &p.state.chat
	st.copiedKey = key
	st.copiedUntil = p.now().Add(1500 * time.Millisecond)
	p.cancelEvents("chat-copy")
	p.after("chat-copy", 1500*time.Millisecond, func() {
		if st.copiedKey == key {
			st.copiedKey = ""
			st.copiedUntil = time.Time{}
		}
	})
	p.state.enqueueStatusToast(l10n.TR("preview.chat.toast.copied"))
}

func (p *previewSession) chatNewSession() {
	if p.state == nil {
		return
	}
	st := &p.state.chat
	p.chatSeq++
	id := fmt.Sprintf("sess-%d", p.chatSeq)
	params := core.DefaultChatParams()
	if cur := p.state.activeChatSession(); cur != nil {
		params = cur.Params
	}
	newSess := core.ChatSession{
		ID: id, TargetID: st.selectedTargetID, Params: params, UpdatedAt: p.now(),
	}
	st.sessions = append([]core.ChatSession{newSess}, st.sessions...)
	st.activeSessionID = id
	st.historyOpen = false
	st.autoFollow = true
	p.state.syncChatParamInputs()
}

func (p *previewSession) chatDeleteSession(sessionID string) {
	if p.state == nil {
		return
	}
	st := &p.state.chat
	if st.streamingSessionID == sessionID {
		p.chatStop()
	}
	kept := make([]core.ChatSession, 0, len(st.sessions))
	for _, sess := range st.sessions {
		if sess.ID != sessionID {
			kept = append(kept, sess)
		}
	}
	st.sessions = kept
	if len(st.sessions) == 0 {
		p.chatNewSession()
		return
	}
	if st.activeSessionID == sessionID {
		p.state.chatSelectSession(st.sessions[0].ID)
	}
}

func (p *previewSession) chatClearSession(sessionID string) {
	if p.state == nil {
		return
	}
	st := &p.state.chat
	if st.streamingSessionID == sessionID {
		p.chatStop()
	}
	for i := range st.sessions {
		if st.sessions[i].ID == sessionID {
			st.sessions[i].Messages = nil
			st.sessions[i].Title = ""
			st.sessions[i].UpdatedAt = p.now()
			return
		}
	}
	st.blankSession.Messages = nil
	st.blankSession.Title = ""
}

func (p *previewSession) chatOpenTunnel(target chatTarget) {
	if p.state == nil {
		return
	}
	st := &p.state.chat
	port := cmp.Or(target.TunnelLocalPort, 48861)
	if st.previewTargetsActive {
		for i := range st.previewTargets {
			if st.previewTargets[i].ID == target.ID {
				st.previewTargets[i].TunnelOpened = true
				st.previewTargets[i].TunnelLocalPort = port
				st.previewTargets[i].Endpoint = fmt.Sprintf("http://127.0.0.1:%d/v1", port)
				break
			}
		}
		p.state.enqueueStatusToast(l10n.TRf("preview.chat.toast.tunnel_opened", "port", port))
		return
	}
	if node, ok := p.state.findNode(target.NodeID); ok {
		for _, svc := range node.Services {
			if svc.ServiceID == target.ServiceID {
				p.state.openServiceTunnel(node, svc)
				return
			}
		}
	}
}

func (p *previewSession) ensurePreviewSession(sessionID, targetID string) *core.ChatSession {
	st := &p.state.chat
	for i := range st.sessions {
		if st.sessions[i].ID == sessionID && sessionID != "" {
			return &st.sessions[i]
		}
	}
	p.chatSeq++
	id := fmt.Sprintf("sess-%d", p.chatSeq)
	params := st.blankSession.Params
	if params.MaxTokens <= 0 {
		params = core.DefaultChatParams()
	}
	sess := core.ChatSession{ID: id, TargetID: targetID, Params: params, UpdatedAt: p.now()}
	st.sessions = append([]core.ChatSession{sess}, st.sessions...)
	st.activeSessionID = id
	return &st.sessions[0]
}

func (p *previewSession) chatSend(sessionID, prompt string, target chatTarget) {
	if p.state == nil {
		return
	}
	sess := p.ensurePreviewSession(sessionID, target.ID)
	if len(sess.Messages) == 0 || strings.TrimSpace(sess.Title) == "" {
		sess.Title = truncateRunes(prompt, 22)
	}
	p.chatSeq++
	sess.Messages = append(sess.Messages, core.ChatMessage{
		ID: fmt.Sprintf("u-%d", p.chatSeq), Role: "user",
		Content: prompt, Status: core.ChatStatusDone, CreatedAt: p.now(),
	})
	sess.UpdatedAt = p.now()
	p.startSimulatedAssistantTurn(sess, target, prompt)
}

func (p *previewSession) chatEditAndResend(sessionID, msgID, prompt string, target chatTarget) {
	if p.state == nil {
		return
	}
	sess := p.ensurePreviewSession(sessionID, target.ID)
	cut := -1
	for i, m := range sess.Messages {
		if m.ID == msgID {
			cut = i
			break
		}
	}
	if cut < 0 {
		return
	}
	sess.Messages = sess.Messages[:cut]
	p.chatSend(sess.ID, prompt, target)
}

func (p *previewSession) chatRegenerate(sessionID string, target chatTarget) {
	if p.state == nil {
		return
	}
	sess := p.ensurePreviewSession(sessionID, target.ID)
	if len(sess.Messages) == 0 {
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
	p.startSimulatedAssistantTurn(sess, target, lastPrompt)
}

func (p *previewSession) chatStop() {
	if p.state == nil || !p.state.chatIsStreaming() {
		return
	}
	st := &p.state.chat
	p.cancelEvents("chat-stream")
	p.chatStreamSeq++
	for i := range st.sessions {
		if st.sessions[i].ID != st.streamingSessionID {
			continue
		}
		for j := range st.sessions[i].Messages {
			if st.sessions[i].Messages[j].ID == st.streamingMsgID {
				st.sessions[i].Messages[j].Status = core.ChatStatusStopped
				break
			}
		}
	}
	st.streamingSessionID, st.streamingMsgID = "", ""
}

func (p *previewSession) chatRemoveAllTargets() {
	if p.state == nil {
		return
	}
	p.chatStop()
	p.state.chat.previewTargets = nil
	p.state.chat.previewTargetsActive = false
	p.state.chat.selectedTargetID = ""
	p.state.managedServices = nil
	p.state.discovery.Services = nil
	p.state.nodes.snapshots = nil
}

func (p *previewSession) findPreviewMessage(seq uint64, sessID, msgID string) *core.ChatMessage {
	if p.state == nil || p.chatStreamSeq != seq {
		return nil
	}
	st := &p.state.chat
	for i := range st.sessions {
		if st.sessions[i].ID != sessID {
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

func (p *previewSession) startSimulatedAssistantTurn(sess *core.ChatSession, target chatTarget, prompt string) {
	st := &p.state.chat
	p.chatSeq++
	msgID := fmt.Sprintf("a-%d", p.chatSeq)
	p.chatStreamSeq++
	seq, sessID := p.chatStreamSeq, sess.ID
	st.autoFollow = true

	if p.failNext {
		p.failNext = false
		sess.Messages = append(sess.Messages, core.ChatMessage{
			ID: msgID, Role: "assistant", Status: core.ChatStatusError,
			ModelLabel: target.ModelName, EngineLabel: target.EngineName,
			ErrorText: l10n.TR("preview.chat.error.stream_failed"), CreatedAt: p.now(),
		})
		return
	}
	initialStatus := pick(sess.Params.ThinkingMode, core.ChatStatusThinking, core.ChatStatusStreaming)
	sess.Messages = append(sess.Messages, core.ChatMessage{
		ID: msgID, Role: "assistant", Status: initialStatus,
		ModelLabel: target.ModelName, EngineLabel: target.EngineName, CreatedAt: p.now(),
	})
	st.streamingSessionID, st.streamingMsgID = sessID, msgID
	p.scheduleSimulatedTurnChunks(seq, sessID, msgID, sess.Params.ThinkingMode, target, prompt)
}

func (p *previewSession) scheduleSimulatedTurnChunks(seq uint64, sessID, msgID string, thinking bool, target chatTarget, prompt string) {
	delay := 120 * time.Millisecond
	if thinking {
		chunks := []string{l10n.TR("preview.chat.sim.think_1"), l10n.TR("preview.chat.sim.think_2"), l10n.TR("preview.chat.sim.think_3")}
		for idx, chunk := range chunks {
			chunkCopy, stepIdx := chunk, idx+1
			p.after("chat-stream", delay, func() {
				if msg := p.findPreviewMessage(seq, sessID, msgID); msg != nil {
					msg.Status = core.ChatStatusThinking
					msg.Thinking += chunkCopy
					msg.Metrics.ThinkingMs = int64(stepIdx) * 320
					p.state.chat.autoFollow = true
				}
			})
			delay += 180 * time.Millisecond
		}
	}
	p.scheduleSimulatedReplyChunks(seq, sessID, msgID, delay, target, prompt)
}

func (p *previewSession) scheduleSimulatedReplyChunks(seq uint64, sessID, msgID string, delay time.Duration, target chatTarget, prompt string) {
	replyChunks := []string{
		l10n.TRf("preview.chat.sim.reply_1", "prompt", truncateRunes(prompt, 18)),
		previewChatSimGoSnippet,
		l10n.TR("preview.chat.sim.reply_3"),
		l10n.TR("preview.chat.sim.reply_4"),
	}
	ttft, baseRate := int64(280), 71.6
	if target.IsRemote {
		ttft, baseRate = 410, 94.2
	} else if !target.SupportsDecodeTiming {
		baseRate = 56.8
	}
	for idx, chunk := range replyChunks {
		chunkCopy, stepIdx, isLast := chunk, idx+1, idx == len(replyChunks)-1
		p.after("chat-stream", delay, func() {
			msg := p.findPreviewMessage(seq, sessID, msgID)
			if msg == nil {
				return
			}
			msg.Status = core.ChatStatusStreaming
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
				msg.Status = core.ChatStatusDone
				p.state.chat.streamingSessionID, p.state.chat.streamingMsgID = "", ""
			}
			p.state.chat.autoFollow = true
		})
		delay += 140 * time.Millisecond
	}
}
