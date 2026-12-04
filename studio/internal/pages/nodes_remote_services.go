package pages

import (
	"inferyard/studio/internal/core"
)

func remoteNodeHasActiveJob(node core.NodeSnapshot) bool {
	for _, job := range node.Jobs {
		if !terminal(job.Task.State) {
			return true
		}
	}
	return false
}

func (s *viewState) openRemoteServiceLog(nodeID string, service core.EngineState) {
	s.nodes.logReqSeq++
	seq := s.nodes.logReqSeq
	s.nodes.logTitle = s.serviceModelTitle(nil, service)
	s.nodes.logText = tr(nil, "reports.list.loading")
	s.nodes.logOpen = true
	fetch := s.nodes.fetchRemoteServiceLogs
	if fetch == nil && s.service != nil {
		fetch = func(nodeID, serviceID string) (string, *core.ApiError) {
			return s.service.TargetServiceLogs(s.nodeContext(), nodeID, serviceID, 200)
		}
	}
	if fetch == nil {
		s.nodes.logText = core.Err("not_found").Message
		return
	}
	if s.preview != nil {
		logs, err := fetch(nodeID, service.ServiceID)
		if err != nil {
			s.nodes.logText = err.Message
			return
		}
		s.nodes.logText = logs
		return
	}
	go func() {
		logs, err := fetch(nodeID, service.ServiceID)
		s.updateView(func() {
			if !s.nodes.logOpen || s.nodes.logReqSeq != seq || s.activeNodeID() != nodeID {
				return
			}
			if err != nil {
				s.nodes.logText = err.Message
				return
			}
			s.nodes.logText = logs
		})
	}()
}
