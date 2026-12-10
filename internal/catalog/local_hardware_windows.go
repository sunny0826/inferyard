//go:build windows

package catalog

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

type memoryStatusEx struct {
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

func detectLocalHardwarePlatform(diskPath string) HardwareProfile {
	hw := HardwareProfile{
		Platform: "Windows",
		Backend:  "cpu",
	}
	k32 := windows.NewLazySystemDLL("kernel32.dll")
	proc := k32.NewProc("GlobalMemoryStatusEx")
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r, _, _ := proc.Call(uintptr(unsafe.Pointer(&ms))); r != 0 {
		hw.RAMTotalBytes = int64(ms.TotalPhys)
		avail := int64(ms.AvailPhys)
		hw.RAMAvailableBytes = &avail
	}
	if p, err := windows.UTF16PtrFromString(diskPath); err == nil {
		var freeBytes, totalBytes, totalFreeBytes uint64
		if err := windows.GetDiskFreeSpaceEx(p, &freeBytes, &totalBytes, &totalFreeBytes); err == nil {
			free := int64(freeBytes)
			hw.DiskFreeBytes = &free
		}
	}
	if vram, name, ok := probeNVIDIAGPU(); ok {
		hw.Backend = "cuda"
		hw.VRAMBytes = vram
		hw.GPULabel = name
	}
	return hw
}
