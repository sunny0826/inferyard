package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"inferyard/studio/internal/core"
)

const (
	// ServerName identifies this MCP server during initialize.
	ServerName = "inferyard-studio"
	// DefaultProtocolVersion is the newest MCP protocol version supported.
	DefaultProtocolVersion = "2025-06-18"
	maxRPCBatchSize        = 64
)

var supportedProtocolVersions = []string{
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

func isSupportedProtocolVersion(version string) bool {
	for _, candidate := range supportedProtocolVersions {
		if version == candidate {
			return true
		}
	}
	return false
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Handler dispatches MCP JSON-RPC 2.0 requests against a core.Service.
// When service is nil, initialize/ping/tools/list still work from compiled metadata
// while tools/call returns a clear studio_not_running tool error.
type Handler struct {
	service       *core.Service
	offlineReason string
	tools         []Tool
	index         map[string]Tool
}

// NewHandler creates an MCP protocol handler bound to svc (may be nil for metadata/offline mode).
func NewHandler(svc *core.Service) *Handler {
	tools := allTools()
	index := make(map[string]Tool, len(tools))
	for _, tool := range tools {
		index[tool.Meta.Name] = tool
	}
	return &Handler{
		service: svc,
		tools:   tools,
		index:   index,
	}
}

// NewOfflineHandler returns a handler that answers protocol discovery locally and explains why Studio is unreachable on tool calls.
func NewOfflineHandler(reason string) *Handler {
	h := NewHandler(nil)
	h.offlineReason = strings.TrimSpace(reason)
	return h
}

// Tools returns a copy of all registered tool metadata in deterministic order.
func (h *Handler) Tools() []ToolMeta {
	out := make([]ToolMeta, len(h.tools))
	for i, t := range h.tools {
		out[i] = t.Meta
	}
	return out
}

// HandlePayload processes a single JSON-RPC object or batch array.
// Returns (nil, isInit, protocolVersion) for pure notifications.
func (h *Handler) HandlePayload(ctx context.Context, payload []byte) ([]byte, bool, string) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil, false, DefaultProtocolVersion
	}
	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			raw, _ := json.Marshal(rpcErrorResponse(nil, -32700, "parse error"))
			return raw, false, DefaultProtocolVersion
		}
		if len(batch) == 0 {
			raw, _ := json.Marshal(rpcErrorResponse(nil, -32600, "invalid request"))
			return raw, false, DefaultProtocolVersion
		}
		if len(batch) > maxRPCBatchSize {
			raw, _ := json.Marshal(rpcErrorResponse(nil, -32600, fmt.Sprintf("batch size exceeds maximum (%d)", maxRPCBatchSize)))
			return raw, false, DefaultProtocolVersion
		}
		replies := make([]rpcResponse, 0, len(batch))
		isInit := false
		version := DefaultProtocolVersion
		for _, item := range batch {
			if ctx != nil && ctx.Err() != nil {
				break
			}
			resp, itemInit, itemVer := h.handleOneRaw(ctx, item)
			if itemInit {
				isInit = true
				version = itemVer
			}
			if resp != nil {
				replies = append(replies, *resp)
			}
		}
		if len(replies) == 0 {
			return nil, isInit, version
		}
		raw, _ := json.Marshal(replies)
		return raw, isInit, version
	}
	resp, isInit, version := h.handleOneRaw(ctx, trimmed)
	if resp == nil {
		return nil, isInit, version
	}
	raw, _ := json.Marshal(resp)
	return raw, isInit, version
}

func (h *Handler) handleOneRaw(ctx context.Context, raw []byte) (*rpcResponse, bool, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		if json.Valid(trimmed) {
			resp := rpcErrorResponse(nil, -32600, "invalid request")
			return &resp, false, DefaultProtocolVersion
		}
		resp := rpcErrorResponse(nil, -32700, "parse error")
		return &resp, false, DefaultProtocolVersion
	}
	var req rpcRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		resp := rpcErrorResponse(nil, -32700, "parse error")
		return &resp, false, DefaultProtocolVersion
	}
	if len(req.ID) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
		// JSON-RPC notifications have no id and produce no response.
		return nil, false, DefaultProtocolVersion
	}
	if req.Method == "" {
		resp := rpcErrorResponse(req.ID, -32600, "invalid request")
		return &resp, false, DefaultProtocolVersion
	}
	switch req.Method {
	case "initialize":
		res, negotiated := h.handleInitialize(req.Params)
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, true, negotiated
	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, false, DefaultProtocolVersion
	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": h.Tools()},
		}, false, DefaultProtocolVersion
	case "tools/call":
		res, rpcErr := h.handleToolCall(ctx, req.Params)
		if rpcErr != nil {
			return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, false, DefaultProtocolVersion
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, false, DefaultProtocolVersion
	default:
		resp := rpcErrorResponse(req.ID, -32601, "method not found")
		return &resp, false, DefaultProtocolVersion
	}
}

func (h *Handler) handleInitialize(rawParams json.RawMessage) (map[string]any, string) {
	var params struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(rawParams) > 0 {
		_ = json.Unmarshal(rawParams, &params)
	}
	negotiated := DefaultProtocolVersion
	for _, candidate := range supportedProtocolVersions {
		if params.ProtocolVersion == candidate {
			negotiated = candidate
			break
		}
	}
	version := core.Version
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	return map[string]any{
		"protocolVersion": negotiated,
		"capabilities": map[string]any{
			"tools": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    ServerName,
			"version": version,
		},
	}, negotiated
}

func (h *Handler) handleToolCall(ctx context.Context, rawParams json.RawMessage) (map[string]any, *rpcError) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if len(bytes.TrimSpace(rawParams)) > 0 {
		if err := json.Unmarshal(rawParams, &params); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
	}
	tool, ok := h.index[params.Name]
	if !ok {
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", params.Name)}
	}
	if h.service == nil {
		msg := "InferYard Studio is not running. Launch InferYard Studio and retry."
		if h.offlineReason != "" {
			msg = fmt.Sprintf("%s (%s)", msg, h.offlineReason)
		}
		return toolErrorResult(&ToolError{Code: "studio_not_running", Message: msg}), nil
	}
	value, err := tool.Handler(ctx, h.service, params.Arguments)
	if err != nil {
		var te *ToolError
		if errors.As(err, &te) {
			return toolErrorResult(te), nil
		}
		var ae *core.ApiError
		if errors.As(err, &ae) {
			return toolErrorResult(apiErr(ae).(*ToolError)), nil
		}
		return toolErrorResult(&ToolError{Code: "internal_error", Message: err.Error()}), nil
	}
	if value == nil {
		value = map[string]any{"ok": true}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return toolErrorResult(&ToolError{Code: "internal_error", Message: "failed to encode tool result"}), nil
	}
	trimmed := bytes.TrimSpace(encoded)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return map[string]any{
			"content":           []map[string]any{{"type": "text", "text": string(trimmed)}},
			"structuredContent": json.RawMessage(trimmed),
		}, nil
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(trimmed)}},
	}, nil
}

func toolErrorResult(err *ToolError) map[string]any {
	encoded, marshalErr := json.Marshal(err)
	text := err.Error()
	if marshalErr == nil {
		text = string(encoded)
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": true,
	}
}

func rpcErrorResponse(id json.RawMessage, code int, message string) rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	}
}
