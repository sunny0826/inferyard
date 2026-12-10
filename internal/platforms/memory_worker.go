package platforms

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"time"
	"unicode/utf16"

	"inferyard/internal/contracts/canonicaljson"
)

const (
	memDefaultMaxProcesses = 4096
	memDefaultDeadline     = 5 * time.Second

	memMacOSIdentitySource   = "psutil:macos:raw_kernel_starttime:microseconds"
	memMacOSRSSSource        = "psutil:Process.memory_info:rss_bytes"
	memMacOSMemTotalSource   = "psutil:virtual_memory:total_bytes"
	memMacOSMemAvailSource   = "psutil:virtual_memory:available_bytes"
	memWindowsIdentitySource = "GetProcessTimes:creation_FILETIME_100ns_since_1601"
	memWindowsRSSSource      = "psutil:Windows:WorkingSetSize:bytes"
	memWindowsPrivateSource  = "psutil:Windows:PrivateUsage:bytes"
	memWindowsMemTotalSource = "GlobalMemoryStatusEx:ullTotalPhys"
	memWindowsMemAvailSource = "GlobalMemoryStatusEx:ullAvailPhys"
)

var memErrCollectorFailed = errors.New("memory_collector_failed")

// RunSampleMemoryWorker executes the bounded child memory sampler protocol on w.
// It ignores SIGINT so the parent controls teardown cleanly and emits compact
// ASCII JSONL [tag, payload] lines flushed after every record.
func RunSampleMemoryWorker(w io.Writer, maxProcesses int) int {
	signal.Ignore(os.Interrupt)
	if w == nil {
		w = os.Stdout
	}
	if maxProcesses <= 0 {
		maxProcesses = memDefaultMaxProcesses
	}
	return memRunPlatformWorker(w, maxProcesses)
}

func memReading(value any, source string, missingReason any) map[string]any {
	return map[string]any{
		"value":          value,
		"source":         source,
		"missing_reason": missingReason,
	}
}

func memParentIdentity(pid int, startFn func(int) (int64, error)) (any, any) {
	if pid <= 0 {
		return nil, nil
	}
	start, err := startFn(pid)
	if err != nil || start <= 0 {
		return nil, "parent_identity_unavailable"
	}
	return start, nil
}

func memReconcileParent(
	row map[string]any,
	finalPID int,
	startFn func(int) (int64, error),
	checkAfterChild bool,
) {
	finalStart, finalReason := memParentIdentity(finalPID, startFn)
	origPPID, _ := memStrictInt(row["parent_pid"])
	changed := int64(finalPID) != origPPID
	if !changed && finalStart != nil && row["parent_start_identity"] != nil {
		fs, okF := memStrictInt(finalStart)
		ps, okP := memStrictInt(row["parent_start_identity"])
		cs, okC := memStrictInt(row["start_identity"])
		if !okF || !okP || fs != ps || (checkAfterChild && okC && fs > cs) {
			changed = true
		}
	}
	if changed {
		row["parent_pid"] = finalPID
		row["parent_start_identity"] = nil
		row["parent_identity_missing_reason"] = "parent_identity_changed"
		return
	}
	if row["parent_identity_missing_reason"] != nil || finalReason != nil {
		row["parent_start_identity"] = nil
		if row["parent_identity_missing_reason"] == nil {
			row["parent_identity_missing_reason"] = finalReason
		}
	}
}

func memEmitLine(w io.Writer, tag string, payload any) error {
	raw, err := canonicaljson.Marshal([]any{tag, payload}, canonicaljson.Options{})
	if err != nil {
		return err
	}
	ascii := memEscapeNonASCII(raw)
	ascii = append(ascii, '\n')
	if _, err := w.Write(ascii); err != nil {
		return err
	}
	type memFlusher interface{ Flush() error }
	if f, ok := w.(memFlusher); ok {
		return f.Flush()
	}
	return nil
}

func memEscapeNonASCII(raw []byte) []byte {
	hasNonASCII := false
	for _, b := range raw {
		if b >= 0x80 {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		return raw
	}
	var out bytes.Buffer
	out.Grow(len(raw) + 16)
	for _, r := range string(raw) {
		if r < 0x80 {
			out.WriteByte(byte(r))
		} else if r <= 0xFFFF {
			_, _ = fmt.Fprintf(&out, `\u%04x`, r)
		} else {
			r1, r2 := utf16.EncodeRune(r)
			_, _ = fmt.Fprintf(&out, `\u%04x\u%04x`, r1, r2)
		}
	}
	return out.Bytes()
}

func memStrictInt(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint:
		if uint64(x) <= 1<<63-1 {
			return int64(x), true
		}
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		if x <= 1<<63-1 {
			return int64(x), true
		}
	case json.Number:
		s := string(x)
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c == '.' || c == 'e' || c == 'E' {
				return 0, false
			}
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	}
	return 0, false
}
