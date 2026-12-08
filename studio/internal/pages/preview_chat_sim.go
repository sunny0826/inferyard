//go:build ui_debug && !release

package pages

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"inferyard/studio/internal/l10n"
)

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
