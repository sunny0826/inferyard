package mcp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"inferyard/studio/internal/core"
)

const (
	// MCPHTTPPath is the Streamable HTTP endpoint path served on loopback.
	MCPHTTPPath       = "/mcp"
	maxRPCBodyBytes   = 4 << 20 // 4 MiB
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 60 * time.Second
)

// ServerOptions configures the Studio-embedded local MCP HTTP server.
type ServerOptions struct {
	// EndpointPath overrides where mcp-endpoint.json is written.
	// Defaults to EndpointPathForConfigDir(svc.ConfigDir()).
	EndpointPath string
	// ListenAddr defaults to "127.0.0.1:0".
	ListenAddr string
}

// LocalServer hosts the MCP Streamable HTTP endpoint inside a running Studio instance.
type LocalServer struct {
	handler      *Handler
	httpServer   *http.Server
	listener     net.Listener
	port         int
	token        string
	endpointPath string
	record       EndpointRecord
	closeOnce    sync.Once
}

// StartLocalServer binds a loopback-only Streamable HTTP MCP server and writes the 0600 discovery file.
func StartLocalServer(svc *core.Service, opts ServerOptions) (*LocalServer, error) {
	if svc == nil {
		return nil, errors.New("core service is required")
	}
	token, err := generateToken()
	if err != nil {
		return nil, fmt.Errorf("generate MCP token: %w", err)
	}
	listenAddr := strings.TrimSpace(opts.ListenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, fmt.Errorf("listen local MCP server: %w", err)
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, errors.New("local MCP listener did not return a TCP address")
	}
	endpointPath := strings.TrimSpace(opts.EndpointPath)
	if endpointPath == "" {
		endpointPath = EndpointPathForConfigDir(svc.ConfigDir())
	}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", tcpAddr.Port, MCPHTTPPath)
	rec := EndpointRecord{
		Version:   core.Version,
		PID:       os.Getpid(),
		URL:       url,
		Token:     token,
		ConfigDir: svc.ConfigDir(),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	srv := &LocalServer{
		handler:      NewHandler(svc),
		listener:     ln,
		port:         tcpAddr.Port,
		token:        token,
		endpointPath: endpointPath,
		record:       rec,
	}
	mux := http.NewServeMux()
	mux.HandleFunc(MCPHTTPPath, srv.handleMCP)
	srv.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
	}
	if err := WriteEndpointRecord(endpointPath, rec); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("write MCP endpoint record: %w", err)
	}
	go func() {
		_ = srv.httpServer.Serve(ln)
	}()
	return srv, nil
}

// Endpoint returns the active discovery record (including loopback URL and bearer token).
func (s *LocalServer) Endpoint() EndpointRecord { return s.record }

// EndpointPath returns the filesystem path of mcp-endpoint.json.
func (s *LocalServer) EndpointPath() string { return s.endpointPath }

// Close shuts down the HTTP listener and removes mcp-endpoint.json if still owned by this instance.
func (s *LocalServer) Close(ctx context.Context) error {
	var closeErr error
	s.closeOnce.Do(func() {
		if ctx == nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
		}
		err1 := s.httpServer.Shutdown(ctx)
		err2 := RemoveEndpointIfOwned(s.endpointPath, s.record.PID, s.record.Token)
		if err1 != nil && !errors.Is(err1, http.ErrServerClosed) {
			closeErr = err1
		} else if err2 != nil {
			closeErr = err2
		}
	})
	return closeErr
}

func (s *LocalServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	if !s.validHost(r.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	// Reject browser cross-origin calls; native MCP clients and the stdio bridge omit Origin.
	if strings.TrimSpace(r.Header.Get("Origin")) != "" {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if !s.authorized(r.Header.Get("Authorization")) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="inferyard-studio-mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	switch r.Method {
	case http.MethodPost:
		s.handlePost(w, r)
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "SSE stream not offered; use POST JSON-RPC", http.StatusMethodNotAllowed)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *LocalServer) handlePost(w http.ResponseWriter, r *http.Request) {
	reqProto := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
	if reqProto != "" && !isSupportedProtocolVersion(reqProto) {
		http.Error(w, "unsupported MCP-Protocol-Version", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRPCBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	reply, isInit, negotiated := s.handler.HandlePayload(r.Context(), body)
	respProto := negotiated
	if !isInit && reqProto != "" {
		respProto = reqProto
	}
	w.Header().Set("MCP-Protocol-Version", respProto)
	if len(reply) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(reply)
}

func (s *LocalServer) authorized(header string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	provided := strings.TrimSpace(header[len(prefix):])
	if len(provided) != len(s.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) == 1
}

func (s *LocalServer) validHost(hostHeader string) bool {
	if strings.TrimSpace(hostHeader) == "" {
		return false
	}
	host, portStr, err := net.SplitHostPort(hostHeader)
	if err != nil {
		return false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port != s.port {
		return false
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}
