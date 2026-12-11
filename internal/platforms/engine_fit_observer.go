package platforms

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/evidence"
)

var (
	efResourceKeys   = []string{"process_tree_rss_bytes", "process_tree_cpu_seconds", "process_count"}
	efWinTempIgnored = map[string]bool{
		"N/A": true, "[N/A]": true, "Not Supported": true, "[Not Supported]": true,
	}
)

// EngineFitServiceBindingInput holds normalized fields for EngineFitFormatServiceBinding.
type EngineFitServiceBindingInput struct {
	PID                int
	StartTicks         int64
	Origin             string
	Address            string
	Port               int
	ExecutableSHA256   string
	RawArgv            []byte
	CWD                string
	HasCWD             bool
	Engine             string
	ModelPath          string
	ModelDevice        uint64
	ModelInode         uint64
	ModelSource        string
	ListenerInode      any
	ListenerIdentity   string
	ListenerSource     string
	ProcessStartSource string
	Extras             map[string]any
}

// EngineFitFormatServiceBinding constructs the canonical service binding document matching
// platforms/engine_fit_observer_io.py:format_service_binding.
func EngineFitFormatServiceBinding(in EngineFitServiceBindingInput) map[string]any {
	out := map[string]any{
		"pid":               in.PID,
		"start_ticks":       in.StartTicks,
		"origin":            in.Origin,
		"address":           in.Address,
		"port":              in.Port,
		"executable_sha256": in.ExecutableSHA256,
		"argv_sha256":       sha256Hex(in.RawArgv),
		"listener_inode":    in.ListenerInode,
		"model_binding": map[string]any{
			"engine": in.Engine,
			"path":   in.ModelPath,
			"device": efUint64JSONValue(in.ModelDevice),
			"inode":  efUint64JSONValue(in.ModelInode),
			"source": in.ModelSource,
		},
	}
	if in.HasCWD {
		out["cwd_sha256"] = sha256Hex([]byte(in.CWD))
	}
	if in.ListenerIdentity != "" {
		out["listener_identity"] = in.ListenerIdentity
	}
	if in.ListenerSource != "" {
		out["listener_source"] = in.ListenerSource
	}
	if in.ProcessStartSource != "" {
		out["process_start_source"] = in.ProcessStartSource
	}
	for k, v := range in.Extras {
		out[k] = v
	}
	return out
}

// EngineFitBuildResourceSnapshot builds a resource snapshot record with explicit missing_reasons,
// matching platforms/engine_fit_observer_io.py:build_resource_snapshot.
func EngineFitBuildResourceSnapshot(
	scope map[string]any,
	readMemory func() (int64, error),
	readTree func() (rss int64, cpu float64, count int, scopeExtra map[string]any, err error),
) map[string]any {
	scopeCopy := make(map[string]any, len(scope))
	for k, v := range scope {
		scopeCopy[k] = v
	}
	missing := map[string]any{}
	res := map[string]any{
		"memory_available_bytes":   nil,
		"process_tree_rss_bytes":   nil,
		"process_tree_cpu_seconds": nil,
		"process_count":            nil,
		"scope":                    scopeCopy,
		"missing_reasons":          missing,
	}
	if avail, err := readMemory(); err == nil {
		res["memory_available_bytes"] = avail
	} else {
		reason := "system_memory_unavailable"
		if pe, ok := err.(*evidence.PreflightError); ok && pe.Code != "" {
			reason = pe.Code
		}
		missing["memory_available_bytes"] = reason
	}
	rss, cpu, count, extra, err := readTree()
	if err == nil && (math.IsNaN(cpu) || math.IsInf(cpu, 0)) {
		err = preflightErr("engine_fit_process_counter_unavailable")
	}
	if err == nil {
		res["process_tree_rss_bytes"] = rss
		res["process_tree_cpu_seconds"] = cpu
		res["process_count"] = count
		for k, v := range extra {
			scopeCopy[k] = v
		}
	} else {
		reason := "engine_fit_resource_unreadable"
		if pe, ok := err.(*evidence.PreflightError); ok && pe.Code != "" {
			reason = pe.Code
		}
		for _, k := range efResourceKeys {
			missing[k] = reason
		}
	}
	return res
}

// EngineFitServiceOrigin extracts (rawURL, resolvedAddress, port) matching identity.py:service_origin.
func EngineFitServiceOrigin(rawURL string) (string, string, int, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", "", 0, preflightErr("engine_fit_service_identity_unavailable")
	}
	port := 80
	if parsed.Scheme == "https" {
		port = 443
	}
	if ps := parsed.Port(); ps != "" {
		p, pErr := strconv.Atoi(ps)
		if pErr != nil || p < 1 || p > 65535 {
			return "", "", 0, preflightErr("engine_fit_service_identity_unavailable")
		}
		port = p
	}
	addr := parsed.Hostname()
	if strings.EqualFold(addr, "localhost") {
		addrs, lErr := net.LookupHost("localhost")
		if lErr != nil || len(addrs) == 0 {
			return "", "", 0, preflightErr("localhost_resolved_outside_loopback")
		}
		sort.Strings(addrs)
		chosen := ""
		for _, a := range addrs {
			if a == "127.0.0.1" {
				chosen = a
				break
			}
			if chosen == "" {
				chosen = a
			}
		}
		addr = chosen
	}
	if ip, ipErr := netip.ParseAddr(addr); ipErr != nil || ip.Zone() != "" {
		return "", "", 0, preflightErr("engine_fit_service_identity_unavailable")
	}
	return rawURL, addr, port, nil
}

// efCanonicalNonZeroUUID normalizes a UUID string (with or without hyphens) and rejects nil UUIDs.
func efCanonicalNonZeroUUID(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "{")
	s = strings.TrimSuffix(s, "}")
	hexOnly := strings.ReplaceAll(s, "-", "")
	if len(hexOnly) != 32 {
		return "", false
	}
	allZero := true
	for i := 0; i < len(hexOnly); i++ {
		c := hexOnly[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", false
		}
		if c != '0' {
			allZero = false
		}
	}
	if allZero {
		return "", false
	}
	canonical := fmt.Sprintf("%s-%s-%s-%s-%s", hexOnly[0:8], hexOnly[8:12], hexOnly[12:16], hexOnly[16:20], hexOnly[20:32])
	return canonical, true
}

type efWinTempReading struct {
	source string
	value  any
	reason any
}

// efParseWindowsNvidiaTempCSV parses `nvidia-smi --query-gpu=index,temperature.gpu --format=csv,noheader,nounits`.
func efParseWindowsNvidiaTempCSV(raw string) ([]efWinTempReading, error) {
	r := csv.NewReader(strings.NewReader(raw))
	r.FieldsPerRecord = -1
	seen := map[int]bool{}
	var out []efWinTempReading
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(row) != 2 {
			return nil, fmt.Errorf("nvidia_temperature_invalid_output")
		}
		idxS, rep := strings.TrimSpace(row[0]), strings.TrimSpace(row[1])
		if idxS == "" || len(idxS) > 5 || !efAllASCIIDigits(idxS) {
			return nil, fmt.Errorf("nvidia_temperature_invalid_output")
		}
		idx, pErr := strconv.Atoi(idxS)
		if pErr != nil || seen[idx] || len(seen) >= 256 {
			return nil, fmt.Errorf("nvidia_temperature_invalid_output")
		}
		seen[idx] = true
		var val, reason any
		if efWinTempIgnored[rep] {
			reason = "nvidia_temperature_not_reported"
		} else {
			f, fErr := strconv.ParseFloat(rep, 64)
			if fErr != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < -273.15 || f > 200 {
				return nil, fmt.Errorf("nvidia_temperature_invalid_output")
			}
			val = f
		}
		out = append(out, efWinTempReading{
			source: fmt.Sprintf("nvidia-smi:gpu:%d:temperature.gpu", idx),
			value:  val,
			reason: reason,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("nvidia_temperature_no_devices")
	}
	return out, nil
}

func efUint64JSONValue(v uint64) any {
	if v <= math.MaxInt64 {
		return int64(v)
	}
	return new(big.Int).SetUint64(v)
}

func efAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
