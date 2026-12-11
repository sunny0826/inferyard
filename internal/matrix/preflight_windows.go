//go:build windows

package matrix

import (
	"context"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	matrixKernel32               = windows.NewLazySystemDLL("kernel32.dll")
	matrixProcGlobalMemoryStatus = matrixKernel32.NewProc("GlobalMemoryStatusEx")
)

type matrixWinMemoryStatusEx struct {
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

func defaultAvailableRAM(_ context.Context) int64 {
	var ms matrixWinMemoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, _ := matrixProcGlobalMemoryStatus.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 || ms.AvailPhys > math.MaxInt64 {
		return 0
	}
	return int64(ms.AvailPhys)
}

func defaultProcessNames(_ context.Context) map[string]struct{} {
	names := make(map[string]struct{})
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return names
	}
	defer func() { _ = windows.CloseHandle(snap) }()

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return names
	}
	for {
		name := normalizeProcessName(windows.UTF16ToString(entry.ExeFile[:]))
		if name != "" {
			names[name] = struct{}{}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return names
}
