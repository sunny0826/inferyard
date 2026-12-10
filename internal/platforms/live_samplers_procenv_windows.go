//go:build windows

package platforms

import (
	"errors"
	"math"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winEnvMaxBytes   uintptr = 4 * 1024 * 1024
	winEnvChunkBytes uintptr = 32 * 1024
)

// ReadProcessEnvVar inspects one live process environment variable on Windows via
// NtQueryInformationProcess -> PEB -> RTL_USER_PROCESS_PARAMETERS.Environment.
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
	u16, err := readWindowsProcessEnvBlock(pid)
	if err != nil {
		return "", false, err
	}
	val, ok := parseUTF16EnvBlock(u16, key)
	after, err := ProcessStartTicks(pid)
	if err != nil || after != before {
		return "", false, preflightErr("service_process_identity_changed")
	}
	return val, ok, nil
}

func readWindowsProcessEnvBlock(pid int) ([]uint16, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	defer windows.CloseHandle(h)

	var pbi windows.PROCESS_BASIC_INFORMATION
	var retLen uint32
	if err := windows.NtQueryInformationProcess(
		h, windows.ProcessBasicInformation, unsafe.Pointer(&pbi), uint32(unsafe.Sizeof(pbi)), &retLen,
	); err != nil {
		return nil, err
	}
	if pbi.PebBaseAddress == nil {
		return nil, errors.New("peb_unavailable")
	}
	var peb windows.PEB
	var nRead uintptr
	if err := windows.ReadProcessMemory(
		h, uintptr(unsafe.Pointer(pbi.PebBaseAddress)), (*byte)(unsafe.Pointer(&peb)), unsafe.Sizeof(peb), &nRead,
	); err != nil || nRead != unsafe.Sizeof(peb) {
		return nil, errors.New("peb_read_failed")
	}
	if peb.ProcessParameters == nil {
		return nil, errors.New("process_parameters_unavailable")
	}
	var params windows.RTL_USER_PROCESS_PARAMETERS
	if err := windows.ReadProcessMemory(
		h, uintptr(unsafe.Pointer(peb.ProcessParameters)), (*byte)(unsafe.Pointer(&params)), unsafe.Sizeof(params), &nRead,
	); err != nil || nRead != unsafe.Sizeof(params) {
		return nil, errors.New("process_parameters_read_failed")
	}
	if params.Environment == nil {
		return nil, errors.New("process_environment_unavailable")
	}
	envAddr := uintptr(params.Environment)
	maxBytes := params.EnvironmentSize
	if maxBytes == 0 {
		var mbi windows.MemoryBasicInformation
		if qErr := windows.VirtualQueryEx(h, envAddr, &mbi, unsafe.Sizeof(mbi)); qErr == nil && mbi.RegionSize > 0 {
			regionEnd := mbi.BaseAddress + mbi.RegionSize
			if regionEnd > envAddr {
				maxBytes = regionEnd - envAddr
			}
		}
	}
	if maxBytes == 0 || maxBytes > winEnvMaxBytes {
		maxBytes = winEnvMaxBytes
	}
	maxBytes &^= 1

	var all []uint16
	var offset uintptr
	prevZero := false
	for offset < maxBytes {
		toRead := maxBytes - offset
		if toRead > winEnvChunkBytes {
			toRead = winEnvChunkBytes
		}
		chunk := make([]uint16, int(toRead/2))
		var got uintptr
		rErr := windows.ReadProcessMemory(
			h, envAddr+offset, (*byte)(unsafe.Pointer(&chunk[0])), toRead, &got,
		)
		if got < 2 {
			if len(all) == 0 && rErr != nil {
				return nil, errors.New("environment_read_failed")
			}
			break
		}
		nUnits := int(got / 2)
		chunk = chunk[:nUnits]
		done := false
		for i, w := range chunk {
			if w == 0 && (prevZero || (len(all) == 0 && i == 0)) {
				all = append(all, chunk[:i+1]...)
				done = true
				break
			}
			prevZero = (w == 0)
		}
		if done {
			break
		}
		all = append(all, chunk...)
		offset += uintptr(nUnits * 2)
		if rErr != nil {
			break
		}
	}
	return all, nil
}

func readNativeBootID() (string, error) { return "", errors.ErrUnsupported }

func readNativeClockTicksPerSecond() (int64, bool) { return 0, false }

func readNativePageSize() (int64, bool) {
	ps := int64(os.Getpagesize())
	return ps, ps > 0
}

func readNativeMemAvailable() (int64, string) {
	_, avail, _, ok := readWindowsMemory()
	if !ok || avail < 0 {
		return 0, "sensor_unavailable"
	}
	return avail, ""
}

func readNativeSingleRSS(pid int, startTicks int64) (int64, string, bool, bool) {
	if pid <= 0 {
		return 0, "source_unavailable", false, true
	}
	t1, err := StartTicks(pid)
	if err != nil {
		perm := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, os.ErrPermission)
		gone := errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_PARAMETER)
		return 0, "source_unavailable", perm, gone
	}
	if t1 != startTicks {
		return 0, "source_changed", false, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		perm := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, os.ErrPermission)
		gone := errors.Is(err, windows.ERROR_INVALID_PARAMETER)
		return 0, "source_unavailable", perm, gone
	}
	rss, _, _, mErr := memWinQueryMemory(h)
	_ = windows.CloseHandle(h)
	if mErr != nil {
		perm := errors.Is(mErr, windows.ERROR_ACCESS_DENIED) || errors.Is(mErr, os.ErrPermission)
		return 0, "source_unavailable", perm, false
	}
	t2, err := StartTicks(pid)
	if err != nil {
		perm := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, os.ErrPermission)
		gone := errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_PARAMETER)
		return 0, "source_unavailable", perm, gone
	}
	if t2 != startTicks {
		return 0, "source_changed", false, false
	}
	if rss < 0 || uint64(rss) > math.MaxInt64 {
		return 0, "sensor_unavailable", false, false
	}
	return rss, "", false, false
}

func readNativeProcessCPU(int, int64) (procCPUCounters, string) {
	return procCPUCounters{}, "source_unavailable"
}

func readNativeHostCPU() ([]int64, string) {
	return nil, "source_unavailable"
}

func readNativeSwap(int64) (map[string]int64, string) {
	return nil, "source_unavailable"
}

func listRecursiveChildPIDs(rootPID int) ([]int, error) {
	if rootPID <= 0 {
		return nil, os.ErrNotExist
	}
	_, entries, err := memWinListPIDs()
	if err != nil {
		return nil, err
	}
	childrenByParent := make(map[int][]int, len(entries))
	for pid, ent := range entries {
		if pid > 0 && ent.ppid > 0 && pid != ent.ppid {
			childrenByParent[ent.ppid] = append(childrenByParent[ent.ppid], pid)
		}
	}
	seen := map[int]struct{}{rootPID: {}}
	out := make([]int, 0)
	for queue := []int{rootPID}; len(queue) > 0 && len(seen) < maxWorkerTreeNodes; queue = queue[1:] {
		for _, child := range childrenByParent[queue[0]] {
			if _, ok := seen[child]; !ok {
				seen[child] = struct{}{}
				out = append(out, child)
				queue = append(queue, child)
			}
		}
	}
	return out, nil
}

func newPlatformSensors(_, _ string) liveSensors {
	return newNoopLinuxSensors()
}
