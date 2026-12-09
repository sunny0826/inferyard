package remotenode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	defaultServicePortStart = 48857
	defaultReadyTimeout     = 180 * time.Second
	defaultProbeInterval    = 250 * time.Millisecond
	defaultAdoptedInterval  = 2 * time.Second
	maxProbeBodyBytes       = 65536
)

var loopbackProbeTransport = &http.Transport{
	Proxy:               nil,
	DisableKeepAlives:   true,
	MaxIdleConns:        4,
	IdleConnTimeout:     5 * time.Second,
	TLSHandshakeTimeout: 2 * time.Second,
}

func isServicePortAvailable(port int, lanAccess bool) bool {
	hosts := []string{"127.0.0.1"}
	if lanAccess {
		hosts = []string{"127.0.0.1", "0.0.0.0"}
	}
	for _, host := range hosts {
		ln, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", host, port))
		if err != nil {
			return false
		}
		_ = ln.Close()
	}
	return true
}

func allocateServicePort(reserved map[int]struct{}, lanAccess bool) (int, error) {
	for port := defaultServicePortStart; port <= 65535; port++ {
		if _, used := reserved[port]; used {
			continue
		}
		if isServicePortAvailable(port, lanAccess) {
			return port, nil
		}
	}
	return 0, errors.New("no free loopback port")
}

func probeHTTPGet(ctx context.Context, rawURL string, timeout time.Duration) (int, []byte) {
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil
	}
	client := &http.Client{Transport: loopbackProbeTransport, Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxProbeBodyBytes))
	return resp.StatusCode, body
}

func extractServedModel(body []byte) string {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil || len(payload.Data) == 0 {
		return ""
	}
	return strings.TrimSpace(payload.Data[0].ID)
}

func probeServedModelOnce(ctx context.Context, port int, timeout time.Duration) string {
	status, body := probeHTTPGet(ctx, fmt.Sprintf("http://127.0.0.1:%d/v1/models", port), timeout)
	if status != http.StatusOK {
		return ""
	}
	return extractServedModel(body)
}

func probeServiceOnce(ctx context.Context, port int, timeout time.Duration) (bool, string) {
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	status, _ := probeHTTPGet(ctx, base+"/health", timeout)
	if status == http.StatusOK {
		return true, probeServedModelOnce(ctx, port, timeout)
	}
	if status == http.StatusNotFound || status == http.StatusMethodNotAllowed {
		mStatus, mBody := probeHTTPGet(ctx, base+"/v1/models", timeout)
		if mStatus == http.StatusOK {
			return true, extractServedModel(mBody)
		}
	}
	return false, ""
}

func waitForServiceReady(
	ctx context.Context,
	port int,
	isAlive func() bool,
	timeout time.Duration,
	interval time.Duration,
) (bool, string, string) {
	if timeout < 50*time.Millisecond {
		timeout = 50 * time.Millisecond
	}
	if interval <= 0 {
		interval = defaultProbeInterval
	}
	deadline := time.Now().Add(timeout)
	backoff := []time.Duration{
		5 * time.Millisecond,
		10 * time.Millisecond,
		25 * time.Millisecond,
		50 * time.Millisecond,
		200 * time.Millisecond,
	}
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return false, "", "cancelled"
		}
		if !isAlive() {
			return false, "", "exited"
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false, "", "timeout"
		}
		reqTimeout := min(1500*time.Millisecond, max(remaining, 100*time.Millisecond))
		if ready, served := probeServiceOnce(ctx, port, reqTimeout); ready {
			return true, served, ""
		}
		if !isAlive() {
			return false, "", "exited"
		}
		remaining = time.Until(deadline)
		if remaining <= 0 {
			return false, "", "timeout"
		}
		step := min(backoff[min(attempt, len(backoff)-1)], interval, remaining)
		if !sleepWithContext(ctx, step) {
			return false, "", "cancelled"
		}
	}
}

func sanitizedLogTail(logPath string, maxLines int) []string {
	if logPath == "" || maxLines <= 0 {
		return nil
	}
	raw, err := readLogTail(logPath, defaultServiceLogLimitBytes)
	if err != nil || raw == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(strings.ReplaceAll(line, "\r", ""))
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 512 {
			trimmed = trimmed[:512]
		}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) > maxLines {
		cleaned = cleaned[len(cleaned)-maxLines:]
	}
	return cleaned
}
