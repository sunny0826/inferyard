//go:build darwin

package proctree

import (
	"context"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

type darwinLibprocTicks struct {
	pidinfo func(pid int32, flavor int32, arg uint64, buf unsafe.Pointer, size int32) int32
}

var loadDarwinLibprocTicks = sync.OnceValues(func() (darwinLibprocTicks, error) {
	handle, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinLibprocTicks{}, err
	}
	var fn darwinLibprocTicks
	purego.RegisterLibFunc(&fn.pidinfo, handle, "proc_pidinfo")
	return fn, nil
})

// ClassifyDarwinPSState interprets a macOS `ps -o state=` output string.
func ClassifyDarwinPSState(raw string) (deadOrZombie bool, exiting bool) {
	state := strings.TrimSpace(raw)
	if state == "" || strings.HasPrefix(state, "Z") {
		return true, false
	}
	return false, strings.Contains(state, "E")
}

// IsZombieOrExitedDarwinPID reports whether pid on macOS is dead, zombie, or finished exiting.
func IsZombieOrExitedDarwinPID(pid int64) bool {
	deadline := time.Now().Add(2 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.FormatInt(pid, 10), "-o", "state=").Output()
		cancel()
		if err != nil {
			return syscall.Kill(int(pid), 0) == syscall.ESRCH
		}
		dead, exiting := ClassifyDarwinPSState(string(out))
		if dead {
			return true
		}
		if !exiting || time.Now().After(deadline) {
			return exiting
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// StartTicks returns a monotonic process start timestamp (microseconds) for pid on macOS,
// or os.ErrNotExist when the process has exited or become a zombie.
func StartTicks(pid int64) (int64, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, os.ErrNotExist
	}
	fn, err := loadDarwinLibprocTicks()
	if err != nil {
		return 0, err
	}
	var info struct {
		Flags, Status, ExitStatus, PID, PPID, UID, GID, RUID, RGID, SVUID, SVGID, Reserved uint32
		Comm                                                                               [16]byte
		Name                                                                               [32]byte
		Files, PGID, JobCount, Device, TPGID                                               uint32
		Nice                                                                               int32
		Seconds, Microseconds                                                              uint64
	}
	size := int32(unsafe.Sizeof(info))
	if fn.pidinfo(int32(pid), 3, 0, unsafe.Pointer(&info), size) != size {
		killErr := syscall.Kill(int(pid), 0)
		if killErr == syscall.ESRCH || (killErr == nil && IsZombieOrExitedDarwinPID(pid)) {
			return 0, os.ErrNotExist
		}
		return 0, os.ErrPermission
	}
	if info.Status == 5 {
		return 0, os.ErrNotExist
	}
	return int64(math.RoundToEven((float64(info.Seconds) + float64(info.Microseconds)/1e6) * 1e6)), nil
}
