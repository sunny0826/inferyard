package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
)

func decodeStdioResponsesByID(t *testing.T, raw string) map[string]rpcResponse {
	t.Helper()
	out := make(map[string]rpcResponse)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		var resp rpcResponse
		if err := json.Unmarshal([]byte(trimmed), &resp); err != nil {
			t.Fatalf("invalid JSON-RPC response line %q: %v", trimmed, err)
		}
		out[strings.TrimSpace(string(resp.ID))] = resp
	}
	return out
}

func TestRunStdioDirectProtocolAndTools(t *testing.T) {
	svc := newTestCoreService(t)
	h := NewHandler(svc)

	input := strings.Join([]string{
		"",
		"   ",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"studio_status"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"reports_list"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"services_list"}}`,
		`{not-valid-json`,
		"",
	}, "\n") + "\n"

	var stdout bytes.Buffer
	if err := RunStdioDirect(context.Background(), h, strings.NewReader(input), &stdout); err != nil {
		t.Fatalf("RunStdioDirect: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	// 6 requests + 1 parse error = 7 lines; blank lines and notification produce zero lines.
	if len(lines) != 7 {
		t.Fatalf("expected 7 JSON-RPC lines, got %d:\n%s", len(lines), stdout.String())
	}
	byID := decodeStdioResponsesByID(t, stdout.String())

	if initResp, ok := byID["1"]; !ok || initResp.Error != nil {
		t.Fatalf("initialize failed: %+v", initResp)
	} else {
		raw, _ := json.Marshal(initResp.Result)
		if !strings.Contains(string(raw), ServerName) || !strings.Contains(string(raw), `"2025-06-18"`) {
			t.Fatalf("unexpected initialize result: %s", string(raw))
		}
	}

	if pingResp, ok := byID["2"]; !ok || pingResp.Error != nil {
		t.Fatalf("ping failed: %+v", pingResp)
	}

	if listResp, ok := byID["3"]; !ok || listResp.Error != nil {
		t.Fatalf("tools/list failed: %+v", listResp)
	} else {
		raw, _ := json.Marshal(listResp.Result)
		for _, toolName := range []string{"studio_status", "reports_list", "services_list"} {
			if !strings.Contains(string(raw), `"`+toolName+`"`) {
				t.Fatalf("tools/list missing %s: %s", toolName, string(raw))
			}
		}
	}

	for _, id := range []string{"4", "5", "6"} {
		resp, ok := byID[id]
		if !ok || resp.Error != nil {
			t.Fatalf("tool call id=%s failed: %+v", id, resp)
		}
		result, ok := resp.Result.(map[string]any)
		if !ok || result["isError"] == true || result["structuredContent"] == nil {
			t.Fatalf("unexpected tool result for id=%s: %+v", id, resp.Result)
		}
	}

	if parseErrResp, ok := byID["null"]; !ok || parseErrResp.Error == nil || parseErrResp.Error.Code != -32700 {
		t.Fatalf("expected JSON-RPC parse error -32700 for malformed JSON, got %+v", parseErrResp)
	}
}

func TestRunStdioDirectConcurrentAndCleanEOFDrain(t *testing.T) {
	svc := newTestCoreService(t)
	h := NewHandler(svc)

	started := make(chan struct{})
	unblock := make(chan struct{})
	h.index["test_direct_wait"] = Tool{
		Meta: ToolMeta{Name: "test_direct_wait", Description: "blocks until unblocked", InputSchema: objSchema(nil)},
		Handler: func(ctx context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(started)
			select {
			case <-unblock:
				return map[string]any{"waited": true}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	h.index["test_direct_release"] = Tool{
		Meta: ToolMeta{Name: "test_direct_release", Description: "releases waiter", InputSchema: objSchema(nil)},
		Handler: func(_ context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(unblock)
			return map[string]any{"released": true}, nil
		},
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()

	var stdout bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- RunStdioDirect(context.Background(), h, pr, &stdout)
	}()

	_, _ = pw.WriteString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"test_direct_wait\"}}\n")
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first request never started")
	}
	_, _ = pw.WriteString("{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"test_direct_release\"}}\n")
	_ = pw.Close()

	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("RunStdioDirect: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunStdioDirect deadlocked on concurrent dispatch")
	}

	byID := decodeStdioResponsesByID(t, stdout.String())
	if len(byID) != 2 {
		t.Fatalf("expected 2 responses, got %d:\n%s", len(byID), stdout.String())
	}
	if !strings.Contains(stdout.String(), `"waited":true`) || !strings.Contains(stdout.String(), `"released":true`) {
		t.Fatalf("missing concurrent outputs: %s", stdout.String())
	}
}

func TestRunStdioDirectEOFCancelContextCancelAndErrors(t *testing.T) {
	if err := RunStdioDirect(context.Background(), nil, strings.NewReader(""), &bytes.Buffer{}); err == nil {
		t.Fatal("expected error when handler is nil")
	}
	svc := newTestCoreService(t)
	h := NewHandler(svc)
	if err := RunStdioDirect(context.Background(), h, nil, &bytes.Buffer{}); err == nil {
		t.Fatal("expected error when stdin is nil")
	}

	// 1. Stdin EOF cancels still-blocked in-flight tool after drain timeout.
	startedEOF := make(chan struct{})
	cancelledEOF := make(chan struct{})
	h.index["test_direct_block_eof"] = Tool{
		Meta: ToolMeta{Name: "test_direct_block_eof", Description: "blocks", InputSchema: objSchema(nil)},
		Handler: func(ctx context.Context, _ *core.Service, _ json.RawMessage) (any, error) {
			close(startedEOF)
			<-ctx.Done()
			close(cancelledEOF)
			return nil, ctx.Err()
		},
	}

	pr1, pw1, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr1.Close()

	doneEOF := make(chan error, 1)
	go func() {
		doneEOF <- runStdioDirectWithTimeout(context.Background(), h, pr1, &bytes.Buffer{}, 50*time.Millisecond)
	}()
	_, _ = pw1.WriteString("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"test_direct_block_eof\"}}\n")
	<-startedEOF
	_ = pw1.Close()

	select {
	case <-cancelledEOF:
	case <-time.After(3 * time.Second):
		t.Fatal("blocked request not cancelled after EOF drain")
	}
	if runErr := <-doneEOF; runErr != nil {
		t.Fatalf("EOF drain returned error: %v", runErr)
	}

	// 2. Context cancellation exits cleanly even when stdin remains open.
	pr2, pw2, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr2.Close()
	defer pw2.Close()

	ctx, cancel := context.WithCancel(context.Background())
	doneCancel := make(chan error, 1)
	go func() {
		doneCancel <- RunStdioDirect(ctx, h, pr2, &bytes.Buffer{})
	}()
	cancel()
	select {
	case runErr := <-doneCancel:
		if runErr != nil {
			t.Fatalf("context cancel returned error: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunStdioDirect hung after ctx cancel with open stdin")
	}

	// 3. Oversized stdin line returns -32600 error JSON and errStdinLineTooLarge.
	var bigOut bytes.Buffer
	oversized := strings.Repeat("x", maxRPCBodyBytes+32) + "\n"
	if err := RunStdioDirect(context.Background(), h, strings.NewReader(oversized), &bigOut); !errors.Is(err, errStdinLineTooLarge) {
		t.Fatalf("expected errStdinLineTooLarge, got %v", err)
	}
	if !strings.Contains(bigOut.String(), "-32600") {
		t.Fatalf("expected JSON-RPC -32600 error on oversized line, got %q", bigOut.String())
	}

	// 4. Stdout write error propagates immediately.
	wantErr := errors.New("broken stdout")
	if err := RunStdioDirect(context.Background(), h, strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":9,\"method\":\"ping\"}\n"), failingWriter{err: wantErr}); !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
}
