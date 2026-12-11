package adapters

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
)

var (
	fitCommonMetrics = map[string][]string{
		"llama-cpp": {"llamacpp:requests_processing", "llamacpp:requests_deferred"},
		"mlx-lm":    {"engine_fit:num_requests_running", "engine_fit:num_requests_waiting", "engine_fit:poisoned"},
	}
	fitRequiredMetrics = map[string][]string{
		"vllm":      {"vllm:num_requests_running", "vllm:num_requests_waiting"},
		"llama-cpp": {"llamacpp:requests_processing", "llamacpp:requests_deferred"},
		"mlx-lm":    {"engine_fit:num_requests_running", "engine_fit:num_requests_waiting", "engine_fit:poisoned"},
	}
	fitOptionalMetrics = map[string][]string{
		"vllm": {"vllm:num_requests_swapped"},
	}
	fitMetricPrefixRe = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*`)
	fitSampleRe       = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(?:\{(.*)\})?[ \t]+(\S+)(?:[ \t]+(\S+))?$`)
	fitLabelRe        = regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*=\s*"((?:[^"\\\n]|\\[\\"n])*)"\s*`)
)

func fitErr(reason string) error {
	return &FitTransportError{Reason: reason}
}

// ParseFitJSONBody parses strict UTF-8 JSON (rejecting lone UTF-16 surrogates, duplicate keys,
// non-finite numbers, non-object roots, and objects carrying an "error" key).
func ParseFitJSONBody(text string) (map[string]any, error) {
	if !utf8.ValidString(text) || fitHasLoneSurrogateEscape(text) {
		return nil, fitErr("invalid_json")
	}
	return ParseLocalJSONBody(text)
}

func fitHasLoneSurrogateEscape(s string) bool {
	inStr := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !inStr {
			if b == '"' {
				inStr = true
			}
			continue
		}
		if b == '"' {
			inStr = false
			continue
		}
		if b != '\\' {
			continue
		}
		if i+1 >= len(s) {
			return false
		}
		if s[i+1] != 'u' {
			i++
			continue
		}
		code, ok := fitParseHex4(s, i+2)
		if !ok {
			i++
			continue
		}
		i += 5
		if code >= 0xDC00 && code <= 0xDFFF {
			return true
		}
		if code >= 0xD800 && code <= 0xDBFF {
			if i+6 >= len(s) || s[i+1] != '\\' || s[i+2] != 'u' {
				return true
			}
			low, okLow := fitParseHex4(s, i+3)
			if !okLow || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 6
		}
	}
	return false
}

func fitParseHex4(s string, start int) (uint16, bool) {
	if start+4 > len(s) {
		return 0, false
	}
	var out uint16
	for j := 0; j < 4; j++ {
		c := s[start+j]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		out = (out << 4) | d
	}
	return out, true
}

func fitCommonService(engine string, payload map[string]any, servedModel string) (map[string]any, error) {
	var (
		rawVer  any
		pattern *regexp.Regexp
		source  string
	)
	if engine == "llama-cpp" {
		rawVer, pattern, source = payload["build_info"], llamaBuildRe, "/props"
	} else {
		if payload["engine_fit_protocol"] != "mlx-lm.v1" {
			return nil, fitErr("mlx_service_protocol_unverified")
		}
		rawVer, pattern, source = payload["version"], semverRe, "/version"
	}
	ver, ok := rawVer.(string)
	if !ok || !pattern.MatchString(ver) {
		return nil, fitErr("engine_version_unverified")
	}
	return map[string]any{
		"engine":         engine,
		"version":        ver,
		"served_model":   servedModel,
		"version_source": source,
	}, nil
}

type fitLabelPair struct {
	key string
	val string
}

func fitUnescapeLabelValue(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			i++
			if raw[i] == 'n' {
				b.WriteByte('\n')
			} else {
				b.WriteByte(raw[i])
			}
			continue
		}
		b.WriteByte(raw[i])
	}
	return b.String()
}

func fitParseLabels(raw string) ([]fitLabelPair, string, error) {
	values := map[string]string{}
	rem := raw
	for strings.TrimSpace(rem) != "" {
		m := fitLabelRe.FindStringSubmatchIndex(rem)
		if m == nil {
			return nil, "", fitErr("invalid_metrics_labels")
		}
		k := rem[m[2]:m[3]]
		v := fitUnescapeLabelValue(rem[m[4]:m[5]])
		if _, dup := values[k]; dup {
			return nil, "", fitErr("invalid_metrics_labels")
		}
		values[k] = v
		rem = rem[m[1]:]
		if rem != "" {
			if !strings.HasPrefix(rem, ",") {
				return nil, "", fitErr("invalid_metrics_labels")
			}
			rem = rem[1:]
		}
	}
	pairs := make([]fitLabelPair, 0, len(values))
	for k, v := range values {
		pairs = append(pairs, fitLabelPair{key: k, val: v})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
	asAny := make(map[string]any, len(pairs))
	for _, p := range pairs {
		asAny[p.key] = p.val
	}
	canon, err := canonicaljson.MarshalCompact(asAny)
	if err != nil {
		return nil, "", fitErr("invalid_metrics_labels")
	}
	return pairs, string(canon), nil
}

type fitMetricSeries struct {
	metric string
	pairs  []fitLabelPair
	value  float64
}

func fitCompareLabelPairs(a, b []fitLabelPair) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i].key != b[i].key {
			return strings.Compare(a[i].key, b[i].key)
		}
		if a[i].val != b[i].val {
			return strings.Compare(a[i].val, b[i].val)
		}
	}
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return 0
}

// ParseFitIdleMetrics parses Prometheus exposition text for engine-fit idle gauges,
// matching cli/src/inferyard/adapters/engine_fit.py:_idle_metrics.
func ParseFitIdleMetrics(engine, text string) (map[string]any, error) {
	required, ok := fitRequiredMetrics[engine]
	if !ok {
		return nil, fitErr("unsupported_engine")
	}
	relevant := make(map[string]bool, len(required)+len(fitOptionalMetrics[engine]))
	labelSets := make(map[string]map[string]bool, len(required)+len(fitOptionalMetrics[engine]))
	for _, n := range required {
		relevant[n] = true
		labelSets[n] = map[string]bool{}
	}
	for _, n := range fitOptionalMetrics[engine] {
		relevant[n] = true
		labelSets[n] = map[string]bool{}
	}

	seen := map[string]bool{}
	var series []fitMetricSeries
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		prefix := fitMetricPrefixRe.FindString(line)
		if prefix == "" || !relevant[prefix] {
			continue
		}
		m := fitSampleRe.FindStringSubmatch(line)
		if m == nil {
			return nil, fitErr("invalid_metrics_sample")
		}
		name, rawLabels, rawVal, rawTS := m[1], m[2], m[3], m[4]
		pairs, labelKey, err := fitParseLabels(rawLabels)
		if err != nil {
			return nil, err
		}
		ident := name + "\x00" + labelKey
		if seen[ident] {
			return nil, fitErr("duplicate_metrics_series")
		}
		val, vErr := strconv.ParseFloat(rawVal, 64)
		if vErr != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || math.Trunc(val) != val {
			return nil, fitErr("invalid_metrics_value")
		}
		if rawTS != "" {
			ts, tErr := strconv.ParseFloat(rawTS, 64)
			if tErr != nil || math.IsNaN(ts) || math.IsInf(ts, 0) {
				return nil, fitErr("invalid_metrics_value")
			}
		}
		seen[ident] = true
		labelSets[name][labelKey] = true
		series = append(series, fitMetricSeries{metric: name, pairs: pairs, value: val})
	}
	for _, n := range required {
		if len(labelSets[n]) == 0 {
			return nil, fitErr("missing_idle_metrics")
		}
	}
	firstSet := labelSets[required[0]]
	for _, n := range required[1:] {
		if !fitStringSetEqual(labelSets[n], firstSet) {
			return nil, fitErr("incomplete_idle_metrics_series")
		}
	}
	sort.Slice(series, func(i, j int) bool {
		if series[i].metric != series[j].metric {
			return series[i].metric < series[j].metric
		}
		return fitCompareLabelPairs(series[i].pairs, series[j].pairs) < 0
	})
	allZero := true
	values := make([]map[string]any, len(series))
	for i, s := range series {
		if s.value != 0 {
			allZero = false
		}
		lbls := make(map[string]any, len(s.pairs))
		for _, p := range s.pairs {
			lbls[p.key] = p.val
		}
		values[i] = map[string]any{"metric": s.metric, "labels": lbls, "value": s.value}
	}
	return map[string]any{"idle": allZero, "source": "/metrics", "values": values}, nil
}

func fitStringSetEqual(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}
