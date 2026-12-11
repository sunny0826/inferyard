//go:build windows

package extensions

import (
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL   = windows.NewLazySystemDLL("kernel32.dll")
	procQPC       = kernel32DLL.NewProc("QueryPerformanceCounter")
	procQPF       = kernel32DLL.NewProc("QueryPerformanceFrequency")
	qpfOnce       sync.Once
	qpfFreq       int64
)

func queryPerfFrequency() int64 {
	qpfOnce.Do(func() {
		var freq int64
		if r1, _, _ := procQPF.Call(uintptr(unsafe.Pointer(&freq))); r1 != 0 && freq > 0 {
			qpfFreq = freq
		}
	})
	return qpfFreq
}

func monotonicNS() int64 {
	freq := queryPerfFrequency()
	if freq > 0 {
		var counter int64
		if r1, _, _ := procQPC.Call(uintptr(unsafe.Pointer(&counter))); r1 != 0 && counter > 0 {
			sec := counter / freq
			rem := counter % freq
			ns := sec*1_000_000_000 + (rem*1_000_000_000)/freq
			if ns > 0 {
				return ns
			}
		}
	}
	return fallbackMonotonicNS()
}

func processCPUNS() int64 {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err != nil {
		return 0
	}
	kTicks := (int64(kernel.HighDateTime) << 32) | int64(kernel.LowDateTime)
	uTicks := (int64(user.HighDateTime) << 32) | int64(user.LowDateTime)
	if total := (kTicks + uTicks) * 100; total >= 0 {
		return total
	}
	return 0
}

func gracefulTerminate(proc *os.Process) error {
	if proc == nil {
		return nil
	}
	return proc.Kill()
}

func openExclusiveNoFollow(path string) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, os.ErrPermission
		}
		return nil, os.ErrExist
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
}

func syncDir(_ string) error {
	return nil
}
