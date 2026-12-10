//go:build linux

package platforms

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync"
	"unsafe"
)

const linuxATClkTck = 17

var loadLinuxClkTck = sync.OnceValue(func() int64 {
	raw, err := os.ReadFile("/proc/self/auxv")
	if err == nil {
		word := int(unsafe.Sizeof(uintptr(0)))
		for off := 0; off+2*word <= len(raw); off += 2 * word {
			var tag, val uint64
			if word == 8 {
				tag = binary.NativeEndian.Uint64(raw[off : off+8])
				val = binary.NativeEndian.Uint64(raw[off+8 : off+16])
			} else {
				tag = uint64(binary.NativeEndian.Uint32(raw[off : off+4]))
				val = uint64(binary.NativeEndian.Uint32(raw[off+4 : off+8]))
			}
			if tag == 0 {
				break
			}
			if tag == linuxATClkTck && val > 0 {
				return int64(val)
			}
		}
	}
	return 100
})

// ReadProcessEnvVar inspects one live process environment variable on Linux via /proc/<pid>/environ.
func ReadProcessEnvVar(pid int, key string) (string, bool, error) {
	if pid <= 0 {
		return "", false, os.ErrNotExist
	}
	if key == "" || strings.ContainsAny(key, "=\x00") {
		return "", false, os.ErrInvalid
	}
	before, err := ProcessStartTicks(pid)
	if err != nil {
		return "", false, err
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return "", false, err
	}
	val, ok := parseProcEnviron(raw, key)
	after, err := ProcessStartTicks(pid)
	if err != nil || after != before {
		return "", false, preflightErr("service_process_identity_changed")
	}
	return val, ok, nil
}

func readNativeBootID() (string, error) { return BootID() }

func readNativeClockTicksPerSecond() (int64, bool) {
	hz := loadLinuxClkTck()
	return hz, hz > 0
}

func readNativePageSize() (int64, bool) {
	ps := int64(os.Getpagesize())
	return ps, ps > 0
}

func readNativeMemAvailable() (int64, string) {
	v, err := readProcMemAvailableFrom("/proc")
	if err != nil {
		return 0, "sensor_unavailable"
	}
	return v, ""
}

func readNativeSingleRSS(pid int, startTicks int64) (int64, string, bool, bool) {
	v, reason := readProcSingleRSSFrom("/proc", pid, startTicks)
	return v, reason, false, false
}

func readNativeProcessCPU(pid int, startTicks int64) (procCPUCounters, string) {
	return readProcCPUFrom("/proc", pid, startTicks)
}

func readNativeHostCPU() ([]int64, string) {
	vals, err := readProcHostCPUFrom("/proc")
	if err != nil {
		return nil, "source_unavailable"
	}
	return vals, ""
}

func readNativeSwap(_ int64) (map[string]int64, string) {
	vals, err := readProcSwapFrom("/proc")
	if err != nil {
		return nil, "source_unavailable"
	}
	return vals, ""
}

func listRecursiveChildPIDs(rootPID int) ([]int, error) {
	if rootPID <= 0 {
		return nil, os.ErrNotExist
	}
	seen := map[int]struct{}{rootPID: {}}
	out := make([]int, 0)
	for queue := []int{rootPID}; len(queue) > 0 && len(seen) < maxWorkerTreeNodes; queue = queue[1:] {
		kids, err := listDirectChildrenPlatform(queue[0])
		if err != nil {
			continue
		}
		for k := range kids {
			if k <= 0 {
				continue
			}
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				out = append(out, k)
				queue = append(queue, k)
			}
		}
	}
	return out, nil
}

type linuxSensorsAdapter struct {
	inner *LinuxSensors
}

func (a *linuxSensorsAdapter) Metadata() map[string]any { return a.inner.Metadata() }

func (a *linuxSensorsAdapter) Collect(phase any, requestID any) []map[string]any {
	return a.inner.Collect(phase, requestID)
}

func (a *linuxSensorsAdapter) Close() {}

func newPlatformSensors(collectorID, sysRoot string) liveSensors {
	if collectorID == "linux-resource.v2" {
		return &linuxSensorsAdapter{inner: NewLinuxSensors(sysRoot, 256)}
	}
	return newNoopLinuxSensors()
}
