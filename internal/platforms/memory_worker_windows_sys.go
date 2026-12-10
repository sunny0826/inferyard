//go:build windows

package platforms

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	memWinStillActive            = 259
	memWinProcessBasicInfoClass  = 0
	memWinMaxSIDBytes            = 68
	memWinProcessQueryLimitedInf = 0x1000
)

var (
	memWinKernel32            = windows.NewLazySystemDLL("kernel32.dll")
	memWinPsapi               = windows.NewLazySystemDLL("psapi.dll")
	memWinNtdll               = windows.NewLazySystemDLL("ntdll.dll")
	memWinGlobalMemStatusEx   = memWinKernel32.NewProc("GlobalMemoryStatusEx")
	memWinK32GetProcMemInfo   = memWinKernel32.NewProc("K32GetProcessMemoryInfo")
	memWinPsapiGetProcMemInfo = memWinPsapi.NewProc("GetProcessMemoryInfo")
	memWinNtQueryInfoProc     = memWinNtdll.NewProc("NtQueryInformationProcess")
)

type memWinMemoryStatusEx struct {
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

type memWinProcessMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

type memWinProcessBasicInfo struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessID              uintptr
	InheritedFromUniqueProcessID uintptr
}

func memConfigureWorkerCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

func memGracefulTerminate(proc *os.Process) error {
	return proc.Kill()
}

func memWinProcessStart(pid int) (int64, error) {
	if pid <= 0 {
		return 0, windows.ERROR_INVALID_PARAMETER
	}
	h, err := windows.OpenProcess(memWinProcessQueryLimitedInf, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	return memWinHandleStart(h)
}

func memWinHandleStart(h windows.Handle) (int64, error) {
	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return 0, err
	}
	if exitCode != memWinStillActive {
		return 0, windows.ERROR_INVALID_PARAMETER
	}
	var ctime, etime, ktime, utime windows.Filetime
	if err := windows.GetProcessTimes(h, &ctime, &etime, &ktime, &utime); err != nil {
		return 0, err
	}
	ticks := (uint64(ctime.HighDateTime) << 32) | uint64(ctime.LowDateTime)
	if ticks == 0 || ticks > math.MaxInt64 {
		return 0, errors.New("invalid_creation_filetime")
	}
	return int64(ticks), nil
}

func memWinOwnerSession(pid int) (string, int, error) {
	if pid <= 0 {
		return "", 0, windows.ERROR_INVALID_PARAMETER
	}
	h, err := windows.OpenProcess(memWinProcessQueryLimitedInf, false, uint32(pid))
	if err != nil {
		return "", 0, err
	}
	defer windows.CloseHandle(h)

	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return "", 0, err
	}
	defer tok.Close()

	tu, err := tok.GetTokenUser()
	if err != nil || tu == nil || tu.User.Sid == nil {
		return "", 0, errors.New("token_user_unavailable")
	}
	sidLen := tu.User.Sid.Len()
	if sidLen <= 0 || sidLen > memWinMaxSIDBytes {
		return "", 0, errors.New("sid_unavailable")
	}
	sidBytes := unsafe.Slice((*byte)(unsafe.Pointer(tu.User.Sid)), sidLen)
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(pid), &session); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(sidBytes), int(session), nil
}

func memWinQueryPPID(h windows.Handle, fallback int) int {
	var pbi memWinProcessBasicInfo
	var retLen uint32
	r1, _, _ := memWinNtQueryInfoProc.Call(
		uintptr(h),
		uintptr(memWinProcessBasicInfoClass),
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 == 0 && pbi.InheritedFromUniqueProcessID <= math.MaxInt32 {
		return int(pbi.InheritedFromUniqueProcessID)
	}
	return fallback
}

func memWinQueryMemory(h windows.Handle) (int64, int64, bool, error) {
	var pmc memWinProcessMemoryCountersEx
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	proc := memWinK32GetProcMemInfo
	if proc.Find() != nil {
		proc = memWinPsapiGetProcMemInfo
	}
	r1, _, callErr := proc.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
	if r1 == 0 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return 0, 0, false, callErr
		}
		return 0, 0, false, errors.New("memory_info_failed")
	}
	rss := uint64(pmc.WorkingSetSize)
	priv := uint64(pmc.PrivateUsage)
	if rss > math.MaxInt64 {
		return 0, 0, false, errors.New("invalid_measurement")
	}
	if priv > math.MaxInt64 {
		return int64(rss), 0, false, nil
	}
	return int64(rss), int64(priv), true, nil
}

func memWinQueryExe(h windows.Handle) string {
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

func memWinExecutableIdentity(exePath string) any {
	if exePath == "" {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		return nil
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	p16, err := windows.UTF16PtrFromString(resolved)
	if err != nil {
		return nil
	}
	h, err := windows.CreateFile(
		p16, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0,
	)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return nil
	}
	ino := (uint64(fi.FileIndexHigh) << 32) | uint64(fi.FileIndexLow)
	if ino == 0 {
		return nil
	}
	return map[string]any{
		"key":  fmt.Sprintf("%s:%d:%d", strings.ToLower(resolved), fi.VolumeSerialNumber, ino),
		"name": filepath.Base(resolved),
		"path": resolved,
	}
}
