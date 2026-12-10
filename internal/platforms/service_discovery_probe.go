package platforms

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
)

const (
	discoveryHealthMaxBytes = 16 * 1024
	discoveryModelsMaxBytes = 1024 * 1024
	discoveryProbeTimeout   = 2 * time.Second
)

func isExcludedLocalService(processName, executable string) bool {
	stem := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(processName)), ".exe")
	if stem == "magpie" ||
		strings.HasPrefix(stem, "magpie-") ||
		strings.HasPrefix(stem, "magpie_") ||
		strings.HasPrefix(stem, "magpie ") {
		return true
	}
	trimmed := strings.TrimSpace(executable)
	if trimmed == "" {
		return false
	}
	rawParts := strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' })
	parts := make([]string, len(rawParts))
	for i, part := range rawParts {
		lower := strings.ToLower(part)
		if lower == "magpie.app" {
			return true
		}
		parts[i] = lower
	}
	for i := 0; i < len(parts)-1; i++ {
		if parts[i+1] == "magpie" && (parts[i] == ".cache" || parts[i] == "application support") {
			return true
		}
	}
	return false
}

func newDiscoveryHTTPClient() (*http.Client, func()) {
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   discoveryProbeTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   discoveryProbeTimeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   discoveryProbeTimeout,
		Jar:       nil,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return client, transport.CloseIdleConnections
}

func isProbeTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func classifyProbeErr(ctx context.Context, err error, prefix string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if isProbeTimeout(err) {
		return prefix + "_timeout", nil
	}
	return prefix + "_unreachable", nil
}

func readBounded(r io.Reader, limit int) ([]byte, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	if len(raw) > limit {
		return nil, true, nil
	}
	return raw, false, nil
}

func doProbeGet(
	ctx context.Context,
	client *http.Client,
	targetURL string,
	prefix string,
	maxBytes int,
) (category string, raw []byte, oversized bool, failReason string, err error) {
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if reqErr != nil {
		return "", nil, false, prefix + "_unreachable", nil
	}
	resp, doErr := client.Do(req)
	if doErr != nil {
		reason, cancelErr := classifyProbeErr(ctx, doErr, prefix)
		return "", nil, false, reason, cancelErr
	}
	defer resp.Body.Close()

	cat := resp.StatusCode / 100
	if cat < 1 || cat > 5 {
		return "", nil, false, prefix + "_unreachable", nil
	}
	category = fmt.Sprintf("%dxx", cat)
	if category != "2xx" {
		return category, nil, false, "", nil
	}
	body, tooLarge, readErr := readBounded(resp.Body, maxBytes)
	if readErr != nil {
		reason, cancelErr := classifyProbeErr(ctx, readErr, prefix)
		return "", nil, false, reason, cancelErr
	}
	return category, body, tooLarge, "", nil
}

func strataHealthMetadata(raw []byte) map[string]any {
	if len(bytes.TrimSpace(raw)) == 0 || !utf8.Valid(raw) {
		return nil
	}
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil
	}
	_, hasLoaded := obj["loaded"]
	_, hasMaxCtx := obj["max_context"]
	if !hasLoaded && !hasMaxCtx {
		return nil
	}
	var loadedVal any
	if b, isBool := obj["loaded"].(bool); isBool {
		loadedVal = b
	}
	var maxCtxVal any
	if num, isNum := obj["max_context"].(json.Number); isNum {
		if n, parseErr := strconv.ParseInt(string(num), 10, 64); parseErr == nil && n > 0 {
			maxCtxVal = n
		}
	}
	return map[string]any{"loaded": loadedVal, "max_context": maxCtxVal}
}

func parseModelsPayload(raw []byte) ([]string, string) {
	if !utf8.Valid(raw) {
		return nil, "models_invalid_response"
	}
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, "models_invalid_response"
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, "models_invalid_response"
	}
	entries, ok := obj["data"].([]any)
	if !ok {
		return nil, "models_invalid_response"
	}
	if len(entries) == 0 {
		return nil, "models_empty"
	}
	seen := make(map[string]struct{}, len(entries))
	models := make([]string, 0, len(entries))
	for _, entry := range entries {
		item, isObj := entry.(map[string]any)
		if !isObj {
			return nil, "models_invalid_response"
		}
		id, isStr := item["id"].(string)
		if !isStr || strings.TrimSpace(id) == "" {
			return nil, "models_invalid_response"
		}
		if _, dup := seen[id]; !dup {
			seen[id] = struct{}{}
			models = append(models, id)
		}
	}
	return models, ""
}

func getHealth(ctx context.Context, client *http.Client, targetURL string) (any, map[string]any, string, error) {
	category, raw, oversized, failReason, err := doProbeGet(ctx, client, targetURL, "health", discoveryHealthMaxBytes)
	if err != nil {
		return nil, nil, "", err
	}
	if failReason != "" {
		return nil, nil, failReason, nil
	}
	if category != "2xx" || oversized {
		return category, nil, "", nil
	}
	return category, strataHealthMetadata(raw), "", nil
}

func getModels(ctx context.Context, client *http.Client, targetURL string) ([]string, string, error) {
	category, raw, oversized, failReason, err := doProbeGet(ctx, client, targetURL, "models", discoveryModelsMaxBytes)
	if err != nil {
		return nil, "", err
	}
	if failReason != "" {
		return nil, failReason, nil
	}
	if category != "2xx" {
		return nil, "models_http_" + category, nil
	}
	if oversized {
		return nil, "models_response_too_large", nil
	}
	models, reason := parseModelsPayload(raw)
	return models, reason, nil
}

func probeEndpoint(ctx context.Context, client *http.Client, baseURL string, ambiguous bool) (map[string]any, error) {
	health, healthMeta, healthReason, err := getHealth(ctx, client, baseURL+"/health")
	if err != nil {
		return nil, err
	}
	models, modelsReason, err := getModels(ctx, client, baseURL+"/v1/models")
	if err != nil {
		return nil, err
	}
	var modelsVal any
	if models != nil {
		modelsVal = models
	}
	var reasonVal any
	if modelsReason != "" {
		reasonVal = modelsReason
	} else if healthReason != "" {
		reasonVal = healthReason
	}
	entry := map[string]any{
		"url":                baseURL,
		"health":             health,
		"models":             modelsVal,
		"reason":             reasonVal,
		"ambiguous_listener": ambiguous,
	}
	if healthMeta != nil {
		entry["loaded"] = healthMeta["loaded"]
		entry["max_context"] = healthMeta["max_context"]
	}
	return entry, nil
}

func probeProcesses(
	ctx context.Context,
	processes []listenerProcess,
	owners map[int]map[int]struct{},
	clientFactory func() (*http.Client, func()),
) ([]map[string]any, error) {
	if len(processes) == 0 {
		return []map[string]any{}, nil
	}
	sortedProcs := append([]listenerProcess(nil), processes...)
	sort.Slice(sortedProcs, func(i, j int) bool { return sortedProcs[i].PID < sortedProcs[j].PID })

	client, cleanup := clientFactory()
	if cleanup != nil {
		defer cleanup()
	}

	probes := make(map[string]map[string]any)
	services := make([]map[string]any, 0, len(sortedProcs))
	for _, proc := range sortedProcs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		endpoints := make([]map[string]any, 0, len(proc.Listeners))
		for _, ep := range proc.Listeners {
			url := endpointURL(ep.Host, ep.Port)
			cached, ok := probes[url]
			if !ok {
				probed, err := probeEndpoint(ctx, client, url, len(owners[ep.Port]) > 1)
				if err != nil {
					return nil, err
				}
				probes[url] = probed
				cached = probed
			}
			endpoints = append(endpoints, cloneMap(cached))
		}
		services = append(services, map[string]any{
			"pid":                 proc.PID,
			"process_name":        proc.ProcessName,
			"process_start_ticks": proc.ProcessStartTicks,
			"endpoints":           endpoints,
		})
	}
	return services, nil
}

func decodeLinuxSocketAddress(encoded string, ipv6 bool) (netip.Addr, error) {
	wantHexLen := 8
	if ipv6 {
		wantHexLen = 32
	}
	if len(encoded) != wantHexLen {
		return netip.Addr{}, errors.New("invalid_hex_address_length")
	}
	raw, err := hex.DecodeString(encoded)
	if err != nil {
		return netip.Addr{}, err
	}
	if !ipv6 {
		return netip.AddrFrom4([4]byte{raw[3], raw[2], raw[1], raw[0]}), nil
	}
	var out [16]byte
	for i := 0; i < 16; i += 4 {
		out[i], out[i+1], out[i+2], out[i+3] = raw[i+3], raw[i+2], raw[i+1], raw[i]
	}
	return netip.AddrFrom16(out), nil
}

func parseLinuxTCPLine(line string, ipv6 bool) (string, listenerEndpoint, bool, error) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return "", listenerEndpoint{}, false, errors.New("short_tcp_line")
	}
	if fields[3] != "0A" {
		return "", listenerEndpoint{}, false, nil
	}
	if len(fields) < 10 {
		return "", listenerEndpoint{}, false, errors.New("missing_tcp_inode")
	}
	encoded, portHex, ok := strings.Cut(fields[1], ":")
	if !ok || strings.Contains(portHex, ":") {
		return "", listenerEndpoint{}, false, errors.New("invalid_local_address")
	}
	addr, err := decodeLinuxSocketAddress(encoded, ipv6)
	if err != nil {
		return "", listenerEndpoint{}, false, err
	}
	port, err := strconv.ParseUint(portHex, 16, 32)
	if err != nil || port < 1 || port > 65535 {
		return "", listenerEndpoint{}, false, errors.New("invalid_port")
	}
	host, isLoopback := loopbackHostAddr(addr)
	if !isLoopback {
		return "", listenerEndpoint{}, false, nil
	}
	return fields[9], listenerEndpoint{Host: host, Port: int(port)}, true, nil
}

func parseLinuxTCPTable(
	raw []byte,
	ipv6 bool,
	sockets map[string]listenerEndpoint,
	limitations map[string]struct{},
) bool {
	if !utf8.Valid(raw) {
		limitations["listener_table_incomplete"] = struct{}{}
		return false
	}
	text := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if text == "" {
		return true
	}
	for _, line := range strings.Split(text, "\n")[1:] {
		inode, ep, matched, parseErr := parseLinuxTCPLine(line, ipv6)
		if parseErr != nil {
			limitations["listener_table_incomplete"] = struct{}{}
			continue
		}
		if matched {
			sockets[inode] = ep
		}
	}
	return true
}
