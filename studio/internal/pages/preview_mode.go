package pages

import (
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/inferyard"
)

type previewMode interface {
	showNotice()
	dispatch(previewIntent)
	resetTask(model, engine string)
	report(reference string) (*core.ReportIndex, *core.ApiError)
	detail(id string) *core.RunTaskDetail
	resolveModelURL(raw string) inferyard.ModelResolve
	detectedEngines() []inferyard.DetectedEngine
	downloadLogTail(taskID string) string
}

type previewClockMode interface {
	now() time.Time
}

type previewExclusivityMode interface {
	probeServiceConnections(svc core.EngineState) core.ExternalConnProbe
	probeEndpointConnections(endpoint string) core.ExternalConnProbe
	reportExclusivity(ref string) string
}

type previewChatMode interface {
	chatSend(sessionID, prompt string, target chatTarget)
	chatEditAndResend(sessionID, msgID, prompt string, target chatTarget)
	chatRegenerate(sessionID string, target chatTarget)
	chatStop()
	chatNewSession()
	chatDeleteSession(sessionID string)
	chatClearSession(sessionID string)
	chatOpenTunnel(target chatTarget)
	chatMarkCopied(key string)
}

func (s *viewState) simulate(intent previewIntent) bool {
	if s.preview == nil {
		return false
	}
	s.preview.dispatch(intent)
	return true
}

func (s *viewState) previewAction() bool {
	if s.preview == nil {
		return false
	}
	s.preview.showNotice()
	return true
}
