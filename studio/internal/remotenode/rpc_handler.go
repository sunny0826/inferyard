package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"inferyard/studio/internal/remote"
)

// RPCHandlerFunc handles custom or extended RPC methods not implemented by the
// built-in core methods (node.ping, service.list, service.stop).
type RPCHandlerFunc func(ctx context.Context, method string, params json.RawMessage) (any, *remote.RPCError)

type inflightRPC struct {
	cancel    context.CancelFunc
	cancelled atomic.Bool
}

type rpcDispatcher struct {
	agent   *Agent
	writer  *connWriter
	baseCtx context.Context

	mu       sync.Mutex
	closed   bool
	inflight map[string]*inflightRPC
	wg       sync.WaitGroup
}

func newRPCDispatcher(baseCtx context.Context, agent *Agent, writer *connWriter) *rpcDispatcher {
	return &rpcDispatcher{
		agent:    agent,
		writer:   writer,
		baseCtx:  baseCtx,
		inflight: make(map[string]*inflightRPC),
	}
}

func (d *rpcDispatcher) dispatch(frame remote.ControlV2Frame) {
	if frame.RequestID == "" {
		return
	}
	if frame.Method == "" {
		d.sendError(frame.RequestID, remote.RPCStateFailed, &remote.RPCError{
			Code:    "invalid_request",
			Message: "RPC method is required",
		})
		return
	}
	rpcCtx, cancel := context.WithCancel(d.baseCtx)
	entry := &inflightRPC{cancel: cancel}
	if !d.register(frame.RequestID, entry) {
		cancel()
		d.sendError(frame.RequestID, remote.RPCStateFailed, &remote.RPCError{
			Code:    "duplicate_request_id",
			Message: "request_id already active",
		})
		return
	}
	d.wg.Add(1)
	go d.execute(rpcCtx, entry, frame)
}

func (d *rpcDispatcher) cancel(requestID string) {
	if requestID == "" {
		return
	}
	d.mu.Lock()
	entry := d.inflight[requestID]
	d.mu.Unlock()
	if entry != nil {
		entry.cancelled.Store(true)
		entry.cancel()
	}
}

func (d *rpcDispatcher) closeAll() {
	d.mu.Lock()
	d.closed = true
	for _, entry := range d.inflight {
		entry.cancel()
	}
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *rpcDispatcher) register(requestID string, entry *inflightRPC) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false
	}
	if _, exists := d.inflight[requestID]; exists {
		return false
	}
	d.inflight[requestID] = entry
	return true
}

func (d *rpcDispatcher) unregister(requestID string, entry *inflightRPC) {
	d.mu.Lock()
	if d.inflight[requestID] == entry {
		delete(d.inflight, requestID)
	}
	d.mu.Unlock()
	entry.cancel()
}

func (d *rpcDispatcher) execute(rpcCtx context.Context, entry *inflightRPC, frame remote.ControlV2Frame) {
	defer d.wg.Done()
	defer d.unregister(frame.RequestID, entry)

	result, rpcErr := d.agent.invokeRPC(rpcCtx, frame.RequestID, frame.Method, frame.Params)
	if entry.cancelled.Load() || errors.Is(rpcCtx.Err(), context.Canceled) {
		d.sendError(frame.RequestID, remote.RPCStateCancelled, &remote.RPCError{
			Code:    "cancelled",
			Message: "request cancelled",
		})
		return
	}
	if rpcErr != nil {
		state := remote.RPCStateFailed
		if rpcErr.Code == "cancelled" {
			state = remote.RPCStateCancelled
		}
		d.sendError(frame.RequestID, state, rpcErr)
		return
	}
	rawResult, err := json.Marshal(result)
	if err != nil {
		d.sendError(frame.RequestID, remote.RPCStateFailed, &remote.RPCError{
			Code:    "internal_error",
			Message: fmt.Sprintf("marshal RPC result: %v", err),
		})
		return
	}
	_ = d.writer.writeFrame(remote.ControlV2Frame{
		Type:          remote.ControlV2FrameRPCResp,
		RequestID:     frame.RequestID,
		TerminalState: remote.RPCStateCompleted,
		Result:        rawResult,
	})
}

func (d *rpcDispatcher) sendError(requestID string, state remote.RPCTerminalState, rpcErr *remote.RPCError) {
	_ = d.writer.writeFrame(remote.ControlV2Frame{
		Type:          remote.ControlV2FrameRPCResp,
		RequestID:     requestID,
		TerminalState: state,
		Error:         rpcErr,
	})
}

func (a *Agent) invokeRPC(ctx context.Context, requestID, method string, params json.RawMessage) (any, *remote.RPCError) {
	if result, rpcErr, handled := a.invokeNativeRPC(ctx, requestID, method, params); handled {
		return result, rpcErr
	}
	if a.opts.CustomRPCHandler != nil {
		return a.opts.CustomRPCHandler(ctx, method, params)
	}
	return nil, &remote.RPCError{
		Code:    "method_not_found",
		Message: "unsupported RPC method: " + method,
	}
}

func (a *Agent) invokeNativeRPC(
	ctx context.Context, requestID, method string, params json.RawMessage,
) (any, *remote.RPCError, bool) {
	if res, err, ok := a.invokeNativeNodeRPC(ctx, method, params); ok {
		return res, err, true
	}
	return a.invokeNativeRuntimeRPC(ctx, requestID, method, params)
}

func (a *Agent) invokeNativeNodeRPC(
	ctx context.Context, method string, params json.RawMessage,
) (any, *remote.RPCError, bool) {
	switch method {
	case remote.MethodNodePing:
		return a.handleNodePing(), nil, true
	case remote.MethodNodeModelRootsGet:
		res, err := a.handleModelRootsGet(params)
		return res, err, true
	case remote.MethodNodeModelRootsSet:
		res, err := a.handleModelRootsSet(params)
		return res, err, true
	case remote.MethodNodeWorkspaceSet:
		res, err := a.handleWorkspaceSet(params)
		return res, err, true
	case remote.MethodNodeDeviceCheck:
		res, err := a.handleDeviceCheck(ctx, params)
		return res, err, true
	case remote.MethodNodeAssetsScan:
		res, err := a.handleAssetsScan(ctx, params)
		return res, err, true
	case remote.MethodNodeAssetDelete:
		res, err := a.handleAssetDelete(params)
		return res, err, true
	case remote.MethodWorkspaceClean:
		res, err := a.handleWorkspaceClean(params)
		return res, err, true
	case remote.MethodNodeCLIUpgrade:
		res, err := a.handleNodeCLIUpgrade(ctx, params)
		return res, err, true
	default:
		return nil, nil, false
	}
}

func (a *Agent) invokeNativeRuntimeRPC(
	ctx context.Context, _ string, method string, params json.RawMessage,
) (any, *remote.RPCError, bool) {
	if res, err, ok := a.invokeNativeServiceDownloadRPC(ctx, method, params); ok {
		return res, err, true
	}
	return a.invokeNativeJobReportRPC(ctx, method, params)
}

func (a *Agent) invokeNativeServiceDownloadRPC(
	ctx context.Context, method string, params json.RawMessage,
) (any, *remote.RPCError, bool) {
	switch method {
	case remote.MethodNodeDownloadStart:
		res, err := a.handleDownloadStart(params)
		return res, err, true
	case remote.MethodNodeDownloadList:
		res, err := a.handleDownloadList(params)
		return res, err, true
	case remote.MethodNodeDownloadCancel:
		res, err := a.handleDownloadCancel(params)
		return res, err, true
	case remote.MethodServiceList:
		if _, err := decodeRPCParamsObject(params); err != nil {
			return nil, err, true
		}
		return map[string]any{"services": a.services.List()}, nil, true
	case remote.MethodServiceStart:
		res, err := a.handleServiceStart(ctx, params)
		return res, err, true
	case remote.MethodServiceStop:
		res, err := a.handleServiceStop(ctx, params)
		return res, err, true
	case remote.MethodServiceLogs:
		res, err := a.handleServiceLogs(params)
		return res, err, true
	default:
		return nil, nil, false
	}
}

func (a *Agent) invokeNativeJobReportRPC(
	ctx context.Context, method string, params json.RawMessage,
) (any, *remote.RPCError, bool) {
	switch method {
	case remote.MethodJobList:
		res, err := a.handleJobList(params)
		return res, err, true
	case remote.MethodJobStart:
		res, err := a.handleJobStart(ctx, params)
		return res, err, true
	case remote.MethodJobCancel:
		res, err := a.handleJobCancel(params)
		return res, err, true
	case remote.MethodJobProgress:
		res, err := a.handleJobProgress(params)
		return res, err, true
	case remote.MethodJobSpeedResult:
		res, err := a.handleJobSpeedResult(params)
		return res, err, true
	case remote.MethodReportList:
		res, err := a.handleReportList(params)
		return res, err, true
	case remote.MethodReportExport:
		res, err := a.handleReportExport(ctx, params)
		return res, err, true
	default:
		return nil, nil, false
	}
}

func (a *Agent) enqueueEvent(frame remote.ControlV2Frame) {
	if a.eventCh == nil {
		return
	}
	select {
	case a.eventCh <- frame:
		return
	default:
	}
	select {
	case <-a.eventCh:
	default:
	}
	select {
	case a.eventCh <- frame:
	default:
	}
}

func (a *Agent) startEventWriter(ctx context.Context, writer *connWriter) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-a.eventCh:
				if ctx.Err() != nil {
					return
				}
				if err := writer.writeFrame(frame); err != nil {
					return
				}
			}
		}
	}()
	return done
}

func (a *Agent) handleNodePing() map[string]any {
	return map[string]any{
		"ok":                  true,
		"node_id":             a.creds.Config.NodeID,
		"cli_version":         a.cliVersion(),
		"protocol_version":    remote.ProtocolVersionV2,
		"autostart_installed": a.autostartInstalled(),
		"adopted_services":    a.receipts.AdoptedServices(),
	}
}

type serviceStopParams struct {
	ServiceID      string  `json:"service_id"`
	TimeoutSeconds float64 `json:"timeout_seconds"`
}

func (a *Agent) handleServiceStart(ctx context.Context, raw json.RawMessage) (any, *remote.RPCError) {
	if rpcErr := a.rejectIfUpgrading(); rpcErr != nil {
		return nil, rpcErr
	}
	params, rpcErr := decodeRPCParamsObject(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return a.services.Start(ctx, params)
}

func (a *Agent) handleServiceStop(ctx context.Context, raw json.RawMessage) (any, *remote.RPCError) {
	var params serviceStopParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, &remote.RPCError{Code: "invalid_params", Message: "invalid service.stop params"}
		}
	}
	if params.ServiceID == "" {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "service_id is required"}
	}
	if a.hasActiveJobs() {
		return nil, &remote.RPCError{Code: "run_active", Message: "benchmark run is active on this node"}
	}
	var timeout time.Duration
	if params.TimeoutSeconds > 0 {
		timeout = time.Duration(params.TimeoutSeconds * float64(time.Second))
	}
	rec, err := a.services.Stop(ctx, params.ServiceID, timeout)
	if err == nil {
		return rec, nil
	}
	return nil, classifyStopError(err)
}

func (a *Agent) handleJobList(raw json.RawMessage) (any, *remote.RPCError) {
	if _, rpcErr := decodeRPCParamsObject(raw); rpcErr != nil {
		return nil, rpcErr
	}
	return map[string]any{"jobs": a.jobs.List()}, nil
}

func (a *Agent) handleJobStart(ctx context.Context, raw json.RawMessage) (any, *remote.RPCError) {
	if rpcErr := a.beginJobStart(); rpcErr != nil {
		return nil, rpcErr
	}
	defer a.endJobStart()
	params, rpcErr := decodeRPCParamsObject(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return a.jobs.Start(ctx, params)
}

func (a *Agent) handleJobCancel(raw json.RawMessage) (any, *remote.RPCError) {
	params, rpcErr := decodeRPCParamsObject(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	return a.jobs.Cancel(params)
}

func (a *Agent) handleJobProgress(raw json.RawMessage) (any, *remote.RPCError) {
	params, rpcErr := decodeRPCParamsObject(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	jobID, ok := params["job_id"].(string)
	if !ok || jobID == "" {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "job_id is required"}
	}
	return a.jobs.Progress(jobID)
}

func (a *Agent) handleJobSpeedResult(raw json.RawMessage) (any, *remote.RPCError) {
	params, rpcErr := decodeRPCParamsObject(raw)
	if rpcErr != nil {
		return nil, rpcErr
	}
	jobID, ok := params["job_id"].(string)
	if !ok || jobID == "" {
		return nil, &remote.RPCError{Code: "invalid_params", Message: "job_id is required"}
	}
	return a.jobs.SpeedResult(jobID)
}

func classifyStopError(err error) *remote.RPCError {
	switch {
	case errors.Is(err, ErrServiceNotFound):
		return &remote.RPCError{Code: "not_found", Message: err.Error()}
	case errors.Is(err, ErrProcessIdentityMismatch):
		return &remote.RPCError{Code: "process_identity_mismatch", Message: err.Error()}
	case errors.Is(err, context.Canceled):
		return &remote.RPCError{Code: "cancelled", Message: "request cancelled"}
	default:
		return &remote.RPCError{Code: "operation_failed", Message: err.Error()}
	}
}
