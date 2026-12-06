package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// BridgeOptions configures the stdio MCP bridge (`inferyard-studio mcp`).
type BridgeOptions struct {
	EndpointPath string
}

// StdioBridge forwards newline-delimited JSON-RPC 2.0 over stdio to the running Studio MCP HTTP server.
type StdioBridge struct {
	endpointPath string
	client       *http.Client
	mu           sync.Mutex
	cached       *EndpointRecord
	sessionID    string
	protocolVer  string
}

// NewStdioBridge constructs a bridge targeting endpointPath (resolved via ResolveEndpointPath if empty).
func NewStdioBridge(opts BridgeOptions) (*StdioBridge, error) {
	path, err := ResolveEndpointPath(opts.EndpointPath)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy: nil, // Never route loopback MCP calls through HTTP(S)_PROXY.
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:    4,
		IdleConnTimeout: 60 * time.Second,
	}
	return &StdioBridge{
		endpointPath: path,
		client: &http.Client{
			Transport: transport,
		},
		protocolVer: DefaultProtocolVersion,
	}, nil
}

// RunStdioBridge serves newline-delimited JSON-RPC 2.0 from stdin to stdout until EOF or ctx cancellation.
func RunStdioBridge(ctx context.Context, opts BridgeOptions, stdin io.Reader, stdout, stderr io.Writer) error {
	bridge, err := NewStdioBridge(opts)
	if err != nil {
		return err
	}
	return bridge.Serve(ctx, stdin, stdout, stderr)
}

// Serve loops over lines from stdin and writes JSON-RPC responses to stdout.
func (b *StdioBridge) Serve(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) error {
	reader := bufio.NewReaderSize(stdin, 1<<20)
	for {
		if ctx.Err() != nil {
			return nil
		}
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				reply := b.Dispatch(ctx, trimmed)
				if len(reply) > 0 {
					if _, wErr := stdout.Write(append(reply, '\n')); wErr != nil {
						return wErr
					}
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "inferyard-studio mcp: read stdin: %v\n", err)
			}
			return err
		}
	}
}

// Dispatch forwards one JSON-RPC payload to the active Studio instance, falling back gracefully if Studio is offline.
func (b *StdioBridge) Dispatch(ctx context.Context, payload []byte) []byte {
	reply, err := b.forwardWithReconnect(ctx, payload)
	if err == nil {
		return reply
	}
	offline := NewOfflineHandler(fmt.Sprintf("endpoint %s: %v", b.endpointPath, err))
	fallback, _, _ := offline.HandlePayload(ctx, payload)
	return fallback
}

func (b *StdioBridge) forwardWithReconnect(ctx context.Context, payload []byte) ([]byte, error) {
	rec, fromCache, err := b.loadEndpoint(false)
	if err != nil {
		return nil, err
	}
	reply, statusCode, err := b.post(ctx, rec, payload)
	if err == nil && statusCode != http.StatusUnauthorized {
		return reply, nil
	}
	// If the cached endpoint failed (e.g. Studio restarted on a new port/token), reload once from disk.
	if fromCache {
		rec2, _, reloadErr := b.loadEndpoint(true)
		if reloadErr != nil {
			return nil, reloadErr
		}
		if rec2.URL != rec.URL || rec2.Token != rec.Token {
			reply, statusCode, err = b.post(ctx, rec2, payload)
			if err == nil && statusCode != http.StatusUnauthorized {
				return reply, nil
			}
		}
	}
	if err != nil {
		b.invalidateCache()
		return nil, err
	}
	b.invalidateCache()
	return nil, fmt.Errorf("studio MCP rejected authentication (HTTP %d)", statusCode)
}

func (b *StdioBridge) loadEndpoint(forceReload bool) (EndpointRecord, bool, error) {
	b.mu.Lock()
	if !forceReload && b.cached != nil {
		rec := *b.cached
		b.mu.Unlock()
		return rec, true, nil
	}
	b.mu.Unlock()

	rec, err := ReadEndpointRecord(b.endpointPath)
	if err != nil {
		return EndpointRecord{}, false, err
	}
	b.mu.Lock()
	b.cached = &rec
	b.mu.Unlock()
	return rec, false, nil
}

func (b *StdioBridge) invalidateCache() {
	b.mu.Lock()
	b.cached = nil
	b.sessionID = ""
	b.mu.Unlock()
}

func (b *StdioBridge) post(ctx context.Context, rec EndpointRecord, payload []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rec.URL, bytes.NewReader(payload))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+rec.Token)

	b.mu.Lock()
	if b.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", b.sessionID)
	}
	if b.protocolVer != "" {
		req.Header.Set("MCP-Protocol-Version", b.protocolVer)
	}
	b.mu.Unlock()

	resp, err := b.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.StatusCode, nil
	}
	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, resp.StatusCode, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("studio MCP HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	b.mu.Lock()
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		b.sessionID = sid
	}
	if ver := strings.TrimSpace(resp.Header.Get("MCP-Protocol-Version")); ver != "" {
		b.protocolVer = ver
	}
	b.mu.Unlock()
	return bytes.TrimSpace(body), resp.StatusCode, nil
}
