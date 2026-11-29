package core

import "context"

// Gate 0 frozen Service contracts for target machine management and remote
// library operations. Implemented in Lane B (studio/internal/core).

func (s *Service) RenameNode(nodeID, displayName string) (NodeRecord, *ApiError) {
	return NodeRecord{}, Err("not_implemented")
}

func (s *Service) ProbeNode(ctx context.Context, nodeID string) (NodeProbeResult, *ApiError) {
	return NodeProbeResult{}, Err("not_implemented")
}

func (s *Service) ProbeAllNodes(ctx context.Context) ([]NodeProbeResult, *ApiError) {
	return nil, Err("not_implemented")
}

func (s *Service) RemoveNodeWithOptions(nodeID string, opts NodeRemoveOptions) *ApiError {
	return s.RemoveNode(nodeID)
}

func (s *Service) GetNodeModelRoots(ctx context.Context, nodeID string) (NodeModelRoots, *ApiError) {
	return NodeModelRoots{}, Err("not_implemented")
}

func (s *Service) AddNodeModelRoot(ctx context.Context, nodeID, dirPath string) (NodeModelRoots, *ApiError) {
	return NodeModelRoots{}, Err("not_implemented")
}

func (s *Service) RemoveNodeModelRoot(ctx context.Context, nodeID, dirPath string) (NodeModelRoots, *ApiError) {
	return NodeModelRoots{}, Err("not_implemented")
}

func (s *Service) StartNodeDownload(ctx context.Context, nodeID string, req NodeDownloadStartRequest) (RemoteDownloadTask, *ApiError) {
	return RemoteDownloadTask{}, Err("not_implemented")
}

func (s *Service) CancelNodeDownload(ctx context.Context, nodeID, taskID string) (RemoteDownloadTask, *ApiError) {
	return RemoteDownloadTask{}, Err("not_implemented")
}

func (s *Service) DeleteNodeAsset(ctx context.Context, nodeID, targetPath, kind string) *ApiError {
	return Err("not_implemented")
}
