package platforms

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

func readProcBootIDFrom(procRoot string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, "sys", "kernel", "random", "boot_id"))
	if err != nil {
		return "", err
	}
	val := strings.TrimSpace(string(raw))
	if val == "" || len(val) > 128 {
		return "", errors.New("boot_identity_unavailable")
	}
	return val, nil
}

func readProcStartTicksFrom(procRoot string, pid int) (int64, error) {
	if pid <= 0 {
		return 0, os.ErrNotExist
	}
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		return 0, err
	}
	text := string(raw)
	idx := strings.LastIndexByte(text, ')')
	if idx < 0 || idx+1 >= len(text) {
		return 0, errors.New("invalid_proc_stat")
	}
	fields := strings.Fields(text[idx+1:])
	if len(fields) <= 19 {
		return 0, errors.New("invalid_proc_stat")
	}
	return strconv.ParseInt(fields[19], 10, 64)
}

func readProcSingleRSSFrom(procRoot string, pid int, startTicks int64) (int64, string) {
	t1, err := readProcStartTicksFrom(procRoot, pid)
	if err != nil {
		return 0, "source_unavailable"
	}
	if t1 != startTicks {
		return 0, "source_changed"
	}
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "status"))
	if err != nil {
		return 0, "source_unavailable"
	}
	var value int64 = -1
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[2] == "kB" {
			if kb, pErr := strconv.ParseInt(fields[1], 10, 64); pErr == nil && kb >= 0 {
				value = kb * 1024
			}
		}
	}
	t2, err := readProcStartTicksFrom(procRoot, pid)
	if err != nil {
		return 0, "source_unavailable"
	}
	if t2 != startTicks {
		return 0, "source_changed"
	}
	if value < 0 {
		return 0, "sensor_unavailable"
	}
	return value, ""
}

func readProcMemAvailableFrom(procRoot string) (int64, error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, "meminfo"))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == "MemAvailable:" && fields[2] == "kB" {
			kb, pErr := strconv.ParseInt(fields[1], 10, 64)
			if pErr == nil && kb >= 0 {
				return kb * 1024, nil
			}
		}
	}
	return 0, preflightErr("system_memory_unavailable")
}

func readProcCPUFrom(procRoot string, pid int, startTicks int64) (procCPUCounters, string) {
	raw, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "stat"))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return procCPUCounters{}, "permission_denied"
		}
		return procCPUCounters{}, "source_unavailable"
	}
	text := string(raw)
	idx := strings.LastIndexByte(text, ')')
	if idx < 0 || idx+1 >= len(text) {
		return procCPUCounters{}, "invalid_counter"
	}
	fields := strings.Fields(text[idx+1:])
	if len(fields) <= 19 {
		return procCPUCounters{}, "invalid_counter"
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return procCPUCounters{}, "invalid_counter"
	}
	if ticks != startTicks {
		return procCPUCounters{}, "source_changed"
	}
	user, uErr := strconv.ParseInt(fields[11], 10, 64)
	sys, sErr := strconv.ParseInt(fields[12], 10, 64)
	if uErr != nil || sErr != nil || user < 0 || sys < 0 {
		return procCPUCounters{}, "invalid_counter"
	}
	after, aErr := readProcStartTicksFrom(procRoot, pid)
	if aErr != nil {
		return procCPUCounters{}, "source_unavailable"
	}
	if after != startTicks {
		return procCPUCounters{}, "source_changed"
	}
	return procCPUCounters{userTicks: user, systemTicks: sys}, ""
}

func readProcHostCPUFrom(procRoot string) ([]int64, error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, "stat"))
	if err != nil {
		return nil, err
	}
	firstLine, _, _ := strings.Cut(string(raw), "\n")
	fields := strings.Fields(firstLine)
	if len(fields) < 9 || fields[0] != "cpu" {
		return nil, errors.New("invalid_host_cpu_counters")
	}
	out := make([]int64, 8)
	for i := 0; i < 8; i++ {
		v, pErr := strconv.ParseInt(fields[i+1], 10, 64)
		if pErr != nil || v < 0 {
			return nil, errors.New("invalid_host_cpu_counters")
		}
		out[i] = v
	}
	return out, nil
}

func readProcSwapFrom(procRoot string) (map[string]int64, error) {
	raw, err := os.ReadFile(filepath.Join(procRoot, "vmstat"))
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	vals := map[string]int64{}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		key := fields[0]
		if key != "pswpin" && key != "pswpout" {
			continue
		}
		counts[key]++
		v, pErr := strconv.ParseInt(fields[1], 10, 64)
		if pErr != nil || v < 0 {
			vals[key] = -1
			continue
		}
		vals[key] = v
	}
	out := map[string]int64{}
	for _, key := range []string{"pswpin", "pswpout"} {
		if counts[key] == 1 && vals[key] >= 0 {
			out[key] = vals[key]
		}
	}
	return out, nil
}

func parseProcEnviron(raw []byte, key string) (string, bool) {
	var foundVal string
	found := false
	for _, entry := range bytes.Split(raw, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		eq := bytes.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		if string(entry[:eq]) == key {
			foundVal = string(entry[eq+1:])
			found = true
		}
	}
	return foundVal, found
}

func parseKernProcArgs2Env(raw []byte, key string) (string, bool, error) {
	if len(raw) < 4 {
		return "", false, errors.New("procargs2_truncated")
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	if argc <= 0 || argc > 65536 {
		return "", false, errors.New("procargs2_invalid_argc")
	}
	pos := 4
	nul := bytes.IndexByte(raw[pos:], 0)
	if nul < 0 {
		return "", false, errors.New("procargs2_missing_exec_path")
	}
	pos += nul
	for pos < len(raw) && raw[pos] == 0 {
		pos++
	}
	for i := 0; i < argc; i++ {
		if pos >= len(raw) {
			return "", false, errors.New("procargs2_truncated_argv")
		}
		end := bytes.IndexByte(raw[pos:], 0)
		if end < 0 {
			return "", false, nil
		}
		pos += end + 1
	}
	var foundVal string
	found := false
	for pos < len(raw) && raw[pos] != 0 {
		end := bytes.IndexByte(raw[pos:], 0)
		var entry []byte
		if end < 0 {
			entry = raw[pos:]
			pos = len(raw)
		} else {
			entry = raw[pos : pos+end]
			pos += end + 1
		}
		if eq := bytes.IndexByte(entry, '='); eq > 0 && string(entry[:eq]) == key {
			foundVal = string(entry[eq+1:])
			found = true
		}
	}
	return foundVal, found, nil
}

func parseUTF16EnvBlock(u16 []uint16, key string) (string, bool) {
	var foundVal string
	found := false
	pos := 0
	for pos < len(u16) {
		if u16[pos] == 0 {
			break
		}
		end := pos
		for end < len(u16) && u16[end] != 0 {
			end++
		}
		entry := string(utf16.Decode(u16[pos:end]))
		if len(entry) > 0 && entry[0] != '=' {
			if k, v, ok := strings.Cut(entry, "="); ok && strings.EqualFold(k, key) {
				foundVal = v
				found = true
			}
		}
		pos = end + 1
	}
	return foundVal, found
}
