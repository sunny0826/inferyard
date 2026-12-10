//go:build darwin

package platforms

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

const (
	darwinHostVMInfo64   = 4
	darwinSwapInSource   = "host_statistics64:swapins"
	darwinSwapOutSource  = "host_statistics64:swapouts"
	darwinSysctlStrMax   = 4096
	darwinBootIDMaxBytes = 128
)

type darwinLibSystemFuncs struct {
	sysctlbyname       func(name string, oldp unsafe.Pointer, oldlenp *uintptr, newp unsafe.Pointer, newlen uintptr) int32
	sysctl             func(name *int32, namelen uint32, oldp unsafe.Pointer, oldlenp *uintptr, newp unsafe.Pointer, newlen uintptr) int32
	machHostSelf       func() uint32
	hostStatistics64   func(host uint32, flavor int32, info unsafe.Pointer, count *uint32) int32
	hostPageSize       func(host uint32, pageSize *uintptr) int32
	machPortDeallocate func(task uint32, name uint32) int32
	taskSelfTrap       func() uint32
}

var loadDarwinLibSystem = sync.OnceValues(func() (darwinLibSystemFuncs, error) {
	handle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinLibSystemFuncs{}, err
	}
	var fn darwinLibSystemFuncs
	purego.RegisterLibFunc(&fn.sysctlbyname, handle, "sysctlbyname")
	purego.RegisterLibFunc(&fn.sysctl, handle, "sysctl")
	purego.RegisterLibFunc(&fn.machHostSelf, handle, "mach_host_self")
	purego.RegisterLibFunc(&fn.hostStatistics64, handle, "host_statistics64")
	purego.RegisterLibFunc(&fn.hostPageSize, handle, "host_page_size")
	purego.RegisterLibFunc(&fn.machPortDeallocate, handle, "mach_port_deallocate")
	purego.RegisterLibFunc(&fn.taskSelfTrap, handle, "task_self_trap")
	return fn, nil
})

// vmStatistics64 matches XNU <mach/vm_statistics.h> vm_statistics64_data_t (152 bytes).
type vmStatistics64 struct {
	FreeCount                  uint32
	ActiveCount                uint32
	InactiveCount              uint32
	WireCount                  uint32
	ZeroFillCount              uint64
	Reactivations              uint64
	Pageins                    uint64
	Pageouts                   uint64
	Faults                     uint64
	CowFaults                  uint64
	Lookups                    uint64
	Hits                       uint64
	Purges                     uint64
	PurgeableCount             uint32
	SpeculativeCount           uint32
	Decompressions             uint64
	Compressions               uint64
	Swapins                    uint64
	Swapouts                   uint64
	CompressorPageCount        uint32
	ThrottledCount             uint32
	ExternalPageCount          uint32
	InternalPageCount          uint32
	TotalUncompressedInCompBuf uint64
}

var (
	darwinStaticMu   sync.RWMutex
	darwinStrCache   = map[string]*string{}
	darwinIntCache   = map[string]*int64{}
	darwinBootIDOnce sync.Once
	darwinBootIDVal  string
	darwinBootIDErr  error
)

func sysctlRawDarwin(key string, bufSize int) ([]byte, bool) {
	if key == "" || strings.IndexByte(key, 0) >= 0 || bufSize <= 0 {
		return nil, false
	}
	fn, err := loadDarwinLibSystem()
	if err != nil {
		return nil, false
	}
	buf := make([]byte, bufSize)
	size := uintptr(bufSize)
	if fn.sysctlbyname(key, unsafe.Pointer(&buf[0]), &size, nil, 0) != 0 {
		return nil, false
	}
	if size == 0 || size > uintptr(bufSize) {
		return nil, false
	}
	return buf[:size], true
}

func sysctlStringDarwin(key string) (string, bool) {
	raw, ok := sysctlRawDarwin(key, darwinSysctlStrMax)
	if !ok || len(raw) == 0 || raw[len(raw)-1] != 0 {
		return "", false
	}
	body := raw[:len(raw)-1]
	for _, b := range body {
		if b == 0 {
			return "", false
		}
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "", false
	}
	return trimmed, true
}

func sysctlIntDarwin(key string) (int64, bool) {
	raw, ok := sysctlRawDarwin(key, 8)
	if !ok {
		return 0, false
	}
	switch len(raw) {
	case 4:
		return int64(binary.LittleEndian.Uint32(raw)), true
	case 8:
		v := binary.LittleEndian.Uint64(raw)
		if v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	default:
		return 0, false
	}
}

func cachedSysctlStringDarwin(key string) (string, bool) {
	darwinStaticMu.RLock()
	if cached, ok := darwinStrCache[key]; ok {
		darwinStaticMu.RUnlock()
		if cached == nil {
			return "", false
		}
		return *cached, true
	}
	darwinStaticMu.RUnlock()

	val, ok := sysctlStringDarwin(key)
	var ptr *string
	if ok {
		v := val
		ptr = &v
	}
	darwinStaticMu.Lock()
	darwinStrCache[key] = ptr
	darwinStaticMu.Unlock()
	return val, ok
}

func cachedSysctlIntDarwin(key string) (int64, bool) {
	darwinStaticMu.RLock()
	if cached, ok := darwinIntCache[key]; ok {
		darwinStaticMu.RUnlock()
		if cached == nil {
			return 0, false
		}
		return *cached, true
	}
	darwinStaticMu.RUnlock()

	val, ok := sysctlIntDarwin(key)
	var ptr *int64
	if ok {
		v := val
		ptr = &v
	}
	darwinStaticMu.Lock()
	darwinIntCache[key] = ptr
	darwinStaticMu.Unlock()
	return val, ok
}

func parseCanonicalUUID(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) != 36 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return "", false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", false
		}
	}
	return s, true
}

// BootID returns the macOS boot session UUID from kern.bootsessionuuid.
func BootID() (string, error) {
	darwinBootIDOnce.Do(func() {
		raw, ok := sysctlRawDarwin("kern.bootsessionuuid", darwinBootIDMaxBytes)
		if !ok {
			darwinBootIDErr = errors.New("boot_id_unavailable")
			return
		}
		trimmed := strings.TrimRight(string(raw), "\x00")
		parsed, valid := parseCanonicalUUID(trimmed)
		if !valid {
			darwinBootIDErr = fmt.Errorf("invalid boot_id")
			return
		}
		darwinBootIDVal = parsed
	})
	return darwinBootIDVal, darwinBootIDErr
}

// DiskFreeBytes returns available unprivileged bytes on the filesystem containing path.
func DiskFreeBytes(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	free := uint64(st.Bavail) * uint64(st.Bsize)
	if free > math.MaxInt64 {
		return 0, errors.New("disk_free_overflow")
	}
	return int64(free), nil
}

func utsFieldToString(buf []byte) string {
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

// ArchitectureName returns the OS hardware machine string matching Python platform.machine().
func ArchitectureName() string {
	var uts unix.Utsname
	if err := unix.Uname(&uts); err == nil {
		if s := strings.TrimSpace(utsFieldToString(uts.Machine[:])); s != "" {
			return s
		}
	}
	if runtime.GOARCH == "amd64" {
		return "x86_64"
	}
	return runtime.GOARCH
}

func kernelRelease() string {
	var uts unix.Utsname
	if err := unix.Uname(&uts); err == nil {
		return strings.TrimSpace(utsFieldToString(uts.Release[:]))
	}
	return ""
}

func hostVMSwapDarwin() (pageSize, swapins, swapouts, reclaimable int64, ok bool) {
	fn, err := loadDarwinLibSystem()
	if err != nil {
		return 0, 0, 0, 0, false
	}
	hostPort := fn.machHostSelf()
	if hostPort == 0 {
		return 0, 0, 0, 0, false
	}
	defer func() {
		fn.machPortDeallocate(fn.taskSelfTrap(), hostPort)
	}()

	var stats vmStatistics64
	count := uint32(unsafe.Sizeof(stats) / 4)
	if fn.hostStatistics64(hostPort, darwinHostVMInfo64, unsafe.Pointer(&stats), &count) != 0 {
		return 0, 0, 0, 0, false
	}
	needed := uint32((unsafe.Offsetof(stats.Swapouts) + unsafe.Sizeof(stats.Swapouts)) / 4)
	var page uintptr
	if count < needed || fn.hostPageSize(hostPort, &page) != 0 || page == 0 {
		return 0, 0, 0, 0, false
	}
	reclaimU64 := (uint64(stats.FreeCount) + uint64(stats.InactiveCount)) * uint64(page)
	if page > math.MaxInt64 || stats.Swapins > math.MaxInt64 || stats.Swapouts > math.MaxInt64 || reclaimU64 > math.MaxInt64 {
		return 0, 0, 0, 0, false
	}
	return int64(page), int64(stats.Swapins), int64(stats.Swapouts), int64(reclaimU64), true
}

// VMAvailableBytes estimates reclaimable macOS memory via host_statistics64 (free + inactive).
func VMAvailableBytes() (int64, bool) {
	pageSize, _, _, reclaimable, ok := hostVMSwapDarwin()
	if !ok || pageSize <= 0 || reclaimable < 0 {
		return 0, false
	}
	return reclaimable, true
}

// SwapSnapshot returns macOS host_statistics64 swapins/swapouts counters.
func SwapSnapshot() map[string]any {
	res := map[string]any{
		"pswpin":          nil,
		"pswpout":         nil,
		"page_size_bytes": nil,
		"source": map[string]any{
			"pswpin":  darwinSwapInSource,
			"pswpout": darwinSwapOutSource,
		},
	}
	pageSize, swapins, swapouts, _, ok := hostVMSwapDarwin()
	if !ok || pageSize <= 0 {
		return res
	}
	res["page_size_bytes"] = pageSize
	if swapins >= 0 {
		res["pswpin"] = swapins
	}
	if swapouts >= 0 {
		res["pswpout"] = swapouts
	}
	return res
}
