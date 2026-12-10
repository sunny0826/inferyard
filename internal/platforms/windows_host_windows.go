//go:build windows

package platforms

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	windowsAVXFeatureMinBuild     uint32 = 19041
	windowsPFAVX2Instructions     uint32 = 40
	windowsPFAVX512FInstructions  uint32 = 41
	windowsStillActive            uint32 = 259
	windowsRelationProcessorCore  uint32 = 0
	windowsACLineOffline          byte   = 0
	windowsACLineOnline           byte   = 1
	windowsACLineUnknown          byte   = 255
)

var (
	modKernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	procGlobalMemoryStatusEx         = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemPowerStatus         = modKernel32.NewProc("GetSystemPowerStatus")
	procIsProcessorFeaturePresent    = modKernel32.NewProc("IsProcessorFeaturePresent")
	procGetLogicalProcessorInfoEx    = modKernel32.NewProc("GetLogicalProcessorInformationEx")
)

type winMemoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type winSystemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

// ArchitectureName returns the Windows architecture string matching Python platform.machine().
func ArchitectureName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "AMD64"
	case "arm64":
		return "ARM64"
	case "386":
		return "x86"
	default:
		return runtime.GOARCH
	}
}

func windowsVersionNumbers() (major, minor, build uint32) {
	v := windows.RtlGetVersion()
	if v == nil {
		return 0, 0, 0
	}
	return v.MajorVersion, v.MinorVersion, v.BuildNumber
}

func kernelRelease() string {
	major, _, build := windowsVersionNumbers()
	if major == 10 && build >= 22000 {
		return "11"
	}
	if major > 0 {
		return fmt.Sprintf("%d", major)
	}
	return ""
}

// BootID is not available as a kernel boot UUID on Windows.
func BootID() (string, error) {
	return "", errors.ErrUnsupported
}

// DiskFreeBytes returns available bytes to the caller via GetDiskFreeSpaceEx.
// GetDiskFreeSpaceExW requires a directory path, so existing non-directory files
// are queried via their parent directory (matching Python shutil.disk_usage).
func DiskFreeBytes(path string) (int64, error) {
	info, statErr := os.Stat(path)
	queryPath := windowsDiskFreeQueryPath(
		path,
		statErr == nil && info.IsDir(),
		statErr,
		filepath.Dir,
		filepath.VolumeName,
	)
	ptr, err := windows.UTF16PtrFromString(queryPath)
	if err != nil {
		return 0, err
	}
	var freeBytes, totalBytes, totalFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeBytes, &totalBytes, &totalFreeBytes); err != nil {
		return 0, err
	}
	if freeBytes > math.MaxInt64 {
		return 0, errors.New("disk_free_overflow")
	}
	return int64(freeBytes), nil
}

// StartTicks returns the exact process creation FILETIME (100ns ticks since 1601) via GetProcessTimes.
func StartTicks(pid int) (int64, error) {
	if pid <= 0 {
		return 0, os.ErrNotExist
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return 0, os.ErrNotExist
		}
		return 0, err
	}
	defer windows.CloseHandle(handle)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(handle, &exitCode); err != nil {
		return 0, err
	}
	if exitCode != windowsStillActive {
		return 0, os.ErrNotExist
	}
	var creation, exitTime, kernelTime, userTime windows.Filetime
	if err := windows.GetProcessTimes(handle, &creation, &exitTime, &kernelTime, &userTime); err != nil {
		return 0, err
	}
	ticks := (uint64(creation.HighDateTime) << 32) | uint64(creation.LowDateTime)
	if ticks > math.MaxInt64 {
		return 0, errors.New("invalid_filetime")
	}
	return int64(ticks), nil
}

// ProcessExecutable returns the full executable image path for pid via QueryFullProcessImageName.
func ProcessExecutable(pid int) (string, error) {
	if pid <= 0 {
		return "", os.ErrNotExist
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buf := make([]uint16, 4096)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:size]), nil
}

func readWindowsCPUModel() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	val, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(val), nil
}

func physicalCPUsWindows() (int64, bool) {
	var length uint32
	r, _, err := procGetLogicalProcessorInfoEx.Call(
		uintptr(windowsRelationProcessorCore),
		0,
		uintptr(unsafe.Pointer(&length)),
	)
	if r != 0 || length == 0 || !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
		return 0, false
	}
	buf := make([]byte, length)
	r, _, _ = procGetLogicalProcessorInfoEx.Call(
		uintptr(windowsRelationProcessorCore),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&length)),
	)
	if r == 0 || length < 8 {
		return 0, false
	}
	var cores int64
	offset := uint32(0)
	for offset+8 <= length {
		entrySize := *(*uint32)(unsafe.Pointer(&buf[offset+4]))
		if entrySize < 8 || offset+entrySize > length {
			break
		}
		cores++
		offset += entrySize
	}
	if cores <= 0 {
		return 0, false
	}
	return cores, true
}

func readWindowsMemory() (totalPhys, availPhys, pageFileTotal int64, ok bool) {
	var ms winMemoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 {
		return 0, 0, 0, false
	}
	if ms.TotalPhys > math.MaxInt64 || ms.AvailPhys > math.MaxInt64 {
		return 0, 0, 0, false
	}
	var pageFile uint64
	if ms.TotalPageFile >= ms.TotalPhys {
		pageFile = ms.TotalPageFile - ms.TotalPhys
	}
	if pageFile > math.MaxInt64 {
		return int64(ms.TotalPhys), int64(ms.AvailPhys), -1, true
	}
	return int64(ms.TotalPhys), int64(ms.AvailPhys), int64(pageFile), true
}

func readWindowsACOnline() (*bool, bool) {
	var st winSystemPowerStatus
	r, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return nil, false
	}
	switch st.ACLineStatus {
	case windowsACLineOnline:
		t := true
		return &t, true
	case windowsACLineOffline:
		f := false
		return &f, true
	case windowsACLineUnknown:
		return nil, true
	default:
		return nil, true
	}
}

func hostSnapshotPlatform(_ context.Context) map[string]any {
	values := map[string]any{
		"logical_cpus": int64(runtime.NumCPU()),
	}
	missing := map[string]any{}

	if phys, ok := physicalCPUsWindows(); ok {
		values["physical_cpus"] = phys
	} else {
		values["physical_cpus"] = nil
		missing["physical_cpus"] = "not_reported"
	}

	if cpuModel, err := readWindowsCPUModel(); err == nil {
		values["cpu_model"] = cpuModel
	} else {
		missing["cpu_model"] = "registry_unavailable"
	}

	if total, avail, pageFile, ok := readWindowsMemory(); ok {
		values["memory_total_bytes"] = total
		values["mem_available_bytes"] = avail
		if pageFile >= 0 {
			values["page_file_total_bytes"] = pageFile
		} else {
			values["page_file_total_bytes"] = nil
			missing["page_file_total_bytes"] = "invalid_output"
		}
	} else {
		missing["memory_total_bytes"] = "query_failed"
		missing["memory_available_bytes"] = "query_failed"
		values["page_file_total_bytes"] = nil
		missing["page_file_total_bytes"] = "query_failed"
	}

	if acPtr, ok := readWindowsACOnline(); ok {
		if acPtr != nil {
			values["ac_online"] = *acPtr
		} else {
			values["ac_online"] = nil
		}
	} else {
		missing["ac_online"] = "query_failed"
	}

	values["sources"] = map[string]any{
		"cpu_model":              "Windows_registry:ProcessorNameString",
		"logical_cpus":           "os.cpu_count",
		"physical_cpus":          "psutil.cpu_count",
		"memory_total_bytes":     "psutil.virtual_memory",
		"memory_available_bytes": "psutil.virtual_memory",
		"page_file_total_bytes":  "psutil.swap_memory",
		"ac_online":              "psutil.sensors_battery",
	}
	values["missing"] = missing
	return values
}

func cpuFeaturesPlatform() (map[string]any, string, map[string]string) {
	const source = "kernel32:IsProcessorFeaturePresent"
	_, _, build := windowsVersionNumbers()
	if build == 0 {
		return missingCPUFeatures(source, "windows_build_unavailable")
	}
	if build < windowsAVXFeatureMinBuild {
		return missingCPUFeatures(source, "unsupported_windows_build")
	}
	avx2, _, _ := procIsProcessorFeaturePresent.Call(uintptr(windowsPFAVX2Instructions))
	avx512, _, _ := procIsProcessorFeaturePresent.Call(uintptr(windowsPFAVX512FInstructions))
	return map[string]any{
		"avx2":   avx2 != 0,
		"avx512": avx512 != 0,
	}, source, map[string]string{}
}

// EnvironmentSnapshot returns the Windows runtime environment snapshot matching windows_identity.py.
func EnvironmentSnapshot(ctx context.Context, constants map[string]any) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var total, avail any
	if t, a, _, ok := readWindowsMemory(); ok {
		total, avail = t, a
	}
	var acVal any
	if acPtr, ok := readWindowsACOnline(); ok && acPtr != nil {
		acVal = *acPtr
	}
	osRel := constantValue(constants, "os_release", func() any {
		maj, minV, bld := windowsVersionNumbers()
		ver := ""
		if maj > 0 {
			ver = fmt.Sprintf("%d.%d.%d", maj, minV, bld)
		}
		return map[string]any{"ID": "Windows", "VERSION_ID": ver}
	})
	cpuModel := constantValue(constants, "cpu_model", func() any {
		if s, err := readWindowsCPUModel(); err == nil && s != "" {
			return s
		}
		return nil
	})
	durabilityVal := constantValue(constants, "evidence_durability", func() any {
		return durabilityMeta()
	})
	overrides := map[string]any{
		"memory_source":       "GlobalMemoryStatusEx:ullAvailPhys",
		"ac_online":           acVal,
		"evidence_durability": durabilityVal,
		"limitations":         []string{"windows_thermal_power_policy_and_swap_counters_unavailable"},
	}
	return baseEnvironmentSnapshot(constants, "Windows", osRel, cpuModel, total, avail, overrides), nil
}
