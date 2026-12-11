package matrix

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

func (t *MCPTools) awaitStart(proc SpawnedProcess, logPath string, offset int64, token string) error {
	timeout := t.StartTimeout
	if timeout <= 0 {
		timeout = mcpStartTimeout
	}
	interval := t.PollInterval
	if interval <= 0 {
		interval = mcpPollInterval
	}
	marker := StartedMarker + " token=" + token + " "
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		exited, code := proc.Poll()
		lines := readLogLinesFrom(logPath, offset)
		if exited {
			if code == ExitComplete || code == ExitPartial {
				return nil
			}
			if last := lastMatrixResult(lines); last != nil {
				if lims, ok := asStringSlice(last["limitations"]); ok && len(lims) > 0 {
					return &ToolError{Message: strings.Join(lims, ", ")}
				}
			}
			return &ToolError{Message: "matrix_start_failed"}
		}
		for _, line := range lines {
			if strings.HasPrefix(line, marker) {
				return nil
			}
		}
		time.Sleep(interval)
	}
	return &ToolError{Message: "matrix_start_unconfirmed; check matrix_status before starting again"}
}

func extractStateProgress(stateDoc map[string]any) any {
	if stateDoc == nil {
		return nil
	}
	trialsMap := asMap(stateDoc["trials"])
	if trialsMap == nil {
		return nil
	}
	counts := make(map[string]int, len(mcpTrialStates))
	for _, st := range mcpTrialStates {
		counts[st] = 0
	}
	for _, v := range trialsMap {
		if tm := asMap(v); tm != nil {
			if st := asString(tm["status"]); st != "" {
				if _, ok := counts[st]; ok {
					counts[st]++
				}
			}
		}
	}
	return counts
}

func readOptionalJSONDict(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil
	}
	return doc
}

func splitLogLines(raw []byte) []string {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if text == "" {
		return []string{}
	}
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return []string{}
	}
	return strings.Split(text, "\n")
}

func readLogLinesFrom(path string, offset int64) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{}
	}
	defer func() { _ = f.Close() }()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return []string{}
		}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return []string{}
	}
	return splitLogLines(raw)
}

func hasStartedBefore(f *os.File, endOffset, maxScanBytes int64) bool {
	needleNL := append([]byte("\n"), mcpStartedMarkerRaw...)
	overlap := int64(len(needleNL))
	floor := endOffset - maxScanBytes
	if floor < 0 {
		floor = 0
	}
	pos := endOffset
	var tail []byte
	for pos > floor {
		readStart := pos - 65536
		if readStart < floor {
			readStart = floor
		}
		buf := make([]byte, pos-readStart)
		if _, err := f.ReadAt(buf, readStart); err != nil && !errors.Is(err, io.EOF) {
			return false
		}
		window := append(buf, tail...)
		if bytes.Contains(window, needleNL) || (readStart == 0 && bytes.HasPrefix(window, mcpStartedMarkerRaw)) {
			return true
		}
		if int64(len(window)) > overlap {
			tail = append([]byte(nil), window[:overlap]...)
		} else {
			tail = append([]byte(nil), window...)
		}
		pos = readStart
	}
	return false
}

func tailStatusLog(path string, maxBytes, maxScanBytes int64) ([]string, []string) {
	f, err := os.Open(path)
	if err != nil {
		return []string{}, nil
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return []string{}, nil
	}
	size := info.Size()
	start := size - maxBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, size-start)
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return []string{}, nil
	}
	if start > 0 {
		if nl := bytes.IndexByte(buf, '\n'); nl >= 0 {
			buf = buf[nl+1:]
		} else {
			buf = nil
		}
	}
	lines := splitLogLines(buf)
	if attempt := currentAttemptLines(lines); attempt != nil || start == 0 {
		return lines, attempt
	}
	scanEnd := start + int64(len(mcpStartedMarkerRaw)) + 1
	if scanEnd > size {
		scanEnd = size
	}
	if hasStartedBefore(f, scanEnd, maxScanBytes) {
		return lines, lines
	}
	return lines, nil
}

func currentAttemptLines(lines []string) []string {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], StartedMarker) {
			return lines[i:]
		}
	}
	return nil
}

func lastMatrixResult(lines []string) map[string]any {
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var doc map[string]any
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil || doc == nil {
			continue
		}
		if asString(doc["command"]) != "matrix run" {
			continue
		}
		lims, _ := asStringSlice(doc["limitations"])
		if len(lims) == 1 && lims[0] == "matrix_already_running" {
			continue
		}
		return doc
	}
	return nil
}
