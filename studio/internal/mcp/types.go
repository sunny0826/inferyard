package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"inferyard/studio/internal/core"
)

// ToolAnnotations mirrors the MCP tool annotation hints.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// ToolMeta describes one MCP tool exposed in tools/list.
type ToolMeta struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema map[string]any  `json:"inputSchema"`
	Annotations ToolAnnotations `json:"annotations,omitempty"`
}

// ToolFunc executes a single MCP tool against a live core.Service.
type ToolFunc func(ctx context.Context, svc *core.Service, args json.RawMessage) (any, error)

// Tool bundles public metadata with its execution handler.
type Tool struct {
	Meta    ToolMeta
	Handler ToolFunc
}

// ToolError is a structured, credential-free error returned as an MCP tool error.
type ToolError struct {
	Code        string         `json:"code"`
	Message     string         `json:"message"`
	Limitations []string       `json:"limitations,omitempty"`
	Details     map[string]any `json:"details,omitempty"`
}

func (e *ToolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

func newToolError(code, message string) error {
	return &ToolError{Code: code, Message: message}
}

func apiErr(err *core.ApiError) error {
	if err == nil {
		return nil
	}
	msg := err.Message
	if msg == "" {
		msg = err.Code
	}
	return &ToolError{
		Code:        err.Code,
		Message:     msg,
		Limitations: err.Limitations,
		Details:     err.Details,
	}
}

func goErr(code string, err error) error {
	if err == nil {
		return nil
	}
	var te *ToolError
	if errors.As(err, &te) {
		return te
	}
	var ae *core.ApiError
	if errors.As(err, &ae) {
		return apiErr(ae)
	}
	return &ToolError{Code: code, Message: err.Error()}
}

func decodeArgs[T any](raw json.RawMessage) (T, error) {
	var out T
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return out, nil
	}
	if trimmed[0] != '{' {
		return out, newToolError("invalid_request", "arguments must be a JSON object")
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, newToolError("invalid_request", fmt.Sprintf("invalid arguments: %v", err))
	}
	return out, nil
}

func requireConfirm(confirm bool, action string) error {
	if !confirm {
		return newToolError(
			"confirmation_required",
			fmt.Sprintf("%s is destructive; pass confirm=true to proceed", action),
		)
	}
	return nil
}

func requireNonEmpty(value, field string) error {
	if strings.TrimSpace(value) == "" {
		return newToolError("invalid_request", fmt.Sprintf("%s is required", field))
	}
	return nil
}

func normalizeNodeID(nodeID string) string {
	trimmed := strings.TrimSpace(nodeID)
	if trimmed == "" {
		return core.LocalNodeID
	}
	return trimmed
}

func isLocalNode(nodeID string) bool {
	return normalizeNodeID(nodeID) == core.LocalNodeID
}

func boolPtr(v bool) *bool { return &v }

func readOnlyAnnotations(title string, openWorld bool) ToolAnnotations {
	return ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    boolPtr(true),
		DestructiveHint: boolPtr(false),
		IdempotentHint:  boolPtr(true),
		OpenWorldHint:   boolPtr(openWorld),
	}
}

func writeAnnotations(title string, idempotent, openWorld bool) ToolAnnotations {
	return ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    boolPtr(false),
		DestructiveHint: boolPtr(false),
		IdempotentHint:  boolPtr(idempotent),
		OpenWorldHint:   boolPtr(openWorld),
	}
}

func destructiveAnnotations(title string, openWorld bool) ToolAnnotations {
	return ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    boolPtr(false),
		DestructiveHint: boolPtr(true),
		IdempotentHint:  boolPtr(false),
		OpenWorldHint:   boolPtr(openWorld),
	}
}

func objSchema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values, "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func numProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func strArrayProp(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string"},
		"description": desc,
	}
}

func objProp(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc}
}

func arrayProp(desc string, items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items, "description": desc}
}
