package mcp

import (
	"inferyard/studio/internal/core"
)

// apiResult converts a core (value, *core.ApiError) tuple into an MCP tool result.
func apiResult[T any](val T, err *core.ApiError) (any, error) {
	if err != nil {
		return nil, apiErr(err)
	}
	return val, nil
}

// apiEnvelope executes fn and wraps its value inside {key: val}.
func apiEnvelope[T any](key string, fn func() (T, *core.ApiError)) (any, error) {
	val, err := fn()
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{key: val}, nil
}

// apiNodeEnvelope executes fn and wraps its value inside {"node_id": target, key: val}.
func apiNodeEnvelope[T any](nodeID, key string, fn func() (T, *core.ApiError)) (any, error) {
	val, err := fn()
	if err != nil {
		return nil, apiErr(err)
	}
	return map[string]any{"node_id": normalizeNodeID(nodeID), key: val}, nil
}

// routeNode dispatches a typed core action to localFn or remoteFn based on nodeID.
func routeNode[T any](
	nodeID string,
	localFn func() (T, *core.ApiError),
	remoteFn func(nodeID string) (T, *core.ApiError),
) (any, error) {
	target := normalizeNodeID(nodeID)
	if target == core.LocalNodeID {
		return apiResult(localFn())
	}
	return apiResult(remoteFn(target))
}

// routeNodeEnvelope dispatches a local/remote core action and returns {"node_id": target, key: val}.
func routeNodeEnvelope[T any](
	nodeID, key string,
	localFn func() (T, *core.ApiError),
	remoteFn func(nodeID string) (T, *core.ApiError),
) (any, error) {
	target := normalizeNodeID(nodeID)
	if target == core.LocalNodeID {
		return apiNodeEnvelope(target, key, localFn)
	}
	return apiNodeEnvelope(target, key, func() (T, *core.ApiError) { return remoteFn(target) })
}

// routeNodeResult dispatches a custom local or remote handler with a normalized node ID.
func routeNodeResult(
	nodeID string,
	localFn func() (any, error),
	remoteFn func(nodeID string) (any, error),
) (any, error) {
	target := normalizeNodeID(nodeID)
	if target == core.LocalNodeID {
		return localFn()
	}
	return remoteFn(target)
}

// fetchRemoteNode resolves a remote NodeSnapshot and maps core errors uniformly.
func fetchRemoteNode(svc *core.Service, nodeID string) (core.NodeSnapshot, error) {
	snap, apiE := svc.Node(nodeID)
	if apiE != nil {
		return core.NodeSnapshot{}, apiErr(apiE)
	}
	return snap, nil
}

// requireLocalNode enforces that nodeID resolves to the local Studio host.
func requireLocalNode(nodeID, message string) error {
	if !isLocalNode(nodeID) {
		return newToolError("invalid_request", message)
	}
	return nil
}

// requireRemoteNode enforces that nodeID targets a paired remote node rather than local.
func requireRemoteNode(nodeID, message string) error {
	if isLocalNode(nodeID) {
		return newToolError("invalid_request", message)
	}
	return nil
}
