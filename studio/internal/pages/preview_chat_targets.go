//go:build ui_debug && !release

package pages

import (
	"cmp"
	"strings"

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
