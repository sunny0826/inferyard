//go:build darwin

package platforms

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	darwinProcAllPIDs         uint32 = 1
	darwinProcUIDOnly         uint32 = 4
	darwinProcPIDTBSDInfo     int32  = 3
	darwinProcPIDTaskInfo     int32  = 4
	darwinProcPIDRegionPath   int32  = 8
	darwinProcTaskInfoSize    int32  = 96
	darwinRegionPathInfoSize  int32  = 1272
	darwinProcPIDPathMaxSize  uint32 = 4096
	darwinCTLKern             int32  = 1
	darwinKernProcArgs2       int32  = 49
	darwinDefaultArgMax              = 262144
)

type darwinLibprocFuncs struct {
	pidinfo       func(pid int32, flavor int32, arg uint64, buf unsafe.Pointer, size int32) int32
	pidpath       func(pid int32, buf unsafe.Pointer, bufsize uint32) int32
	listpids      func(kind uint32, typeinfo uint32, buf unsafe.Pointer, bufsize int32) int32
	listchildpids func(ppid int32, buf unsafe.Pointer, bufsize int32) int32
}

var loadDarwinLibproc = sync.OnceValues(func() (darwinLibprocFuncs, error) {
	handle, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinLibprocFuncs{}, err
	}
	var fn darwinLibprocFuncs
	purego.RegisterLibFunc(&fn.pidinfo, handle, "proc_pidinfo")
	purego.RegisterLibFunc(&fn.pidpath, handle, "proc_pidpath")
	purego.RegisterLibFunc(&fn.listpids, handle, "proc_listpids")
	purego.RegisterLibFunc(&fn.listchildpids, handle, "proc_listchildpids")
	return fn, nil
})

type darwinProcBSDInfo struct {
	Flags, Status, ExitStatus, PID, PPID, UID, GID, RUID, RGID, SVUID, SVGID, Reserved uint32
	Comm                                                                               [16]byte
	Name                                                                               [32]byte
	Files, PGID, JobCount, Device, TPGID                                               uint32
	Nice                                                                               int32
	Seconds, Microseconds                                                              uint64
}

// StartTicks returns the monotonic-style process start timestamp in microseconds via PROC_PIDTBSDINFO.
func StartTicks(pid int) (int64, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, os.ErrNotExist
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return 0, err
	}
	var info darwinProcBSDInfo
	size := int32(unsafe.Sizeof(info))
	if fn.pidinfo(int32(pid), darwinProcPIDTBSDInfo, 0, unsafe.Pointer(&info), size) != size {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return 0, os.ErrNotExist
		}
		return 0, os.ErrPermission
	}
	if info.Status == 5 { // SZOMB
		return 0, os.ErrNotExist
	}
	return int64(math.RoundToEven((float64(info.Seconds) + float64(info.Microseconds)/1e6) * 1e6)), nil
}

// ProcessExecutable returns the executable path for pid via proc_pidpath.
func ProcessExecutable(pid int) (string, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return "", os.ErrNotExist
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return "", err
	}
	buf := make([]byte, darwinProcPIDPathMaxSize)
	n := fn.pidpath(int32(pid), unsafe.Pointer(&buf[0]), darwinProcPIDPathMaxSize)
	if n <= 0 {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return "", os.ErrNotExist
		}
		return "", os.ErrPermission
	}
	if int(n) > len(buf) {
		n = int32(len(buf))
	}
	return string(buf[:n]), nil
}

func parseKernProcArgs2(raw []byte) ([]string, error) {
	if len(raw) < 4 {
		return nil, errors.New("procargs2_truncated")
	}
	argc := int(binary.LittleEndian.Uint32(raw[:4]))
	if argc <= 0 || argc > 65536 {
		return nil, errors.New("procargs2_invalid_argc")
	}
	pos := 4
	// Skip exec_path C string.
	nul := bytes.IndexByte(raw[pos:], 0)
	if nul < 0 {
		return nil, errors.New("procargs2_missing_exec_path")
	}
	pos += nul
	// Skip NUL padding between exec_path and argv[0].
	for pos < len(raw) && raw[pos] == 0 {
		pos++
	}
	args := make([]string, 0, argc)
	for len(args) < argc && pos < len(raw) {
		end := bytes.IndexByte(raw[pos:], 0)
		if end < 0 {
			args = append(args, string(raw[pos:]))
			break
		}
		args = append(args, string(raw[pos:pos+end]))
		pos += end + 1
	}
	if len(args) == 0 {
		return nil, errors.New("procargs2_empty_args")
	}
	return args, nil
}

// ProcessArguments returns argv for pid via KERN_PROCARGS2, verifying process identity stability.
func ProcessArguments(pid int) ([]string, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return nil, os.ErrNotExist
	}
	before, err := StartTicks(pid)
	if err != nil {
		return nil, err
	}
	fn, err := loadDarwinLibSystem()
	if err != nil {
		return nil, err
	}
	argMax := darwinDefaultArgMax
	if v, ok := cachedSysctlIntDarwin("kern.argmax"); ok && v >= 4096 && v <= 4*1024*1024 {
		argMax = int(v)
	}
	mib := [3]int32{darwinCTLKern, darwinKernProcArgs2, int32(pid)}
	buf := make([]byte, argMax)
	size := uintptr(len(buf))
	if fn.sysctl(&mib[0], 3, unsafe.Pointer(&buf[0]), &size, nil, 0) != 0 || size < 4 {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return nil, os.ErrNotExist
		}
		return nil, os.ErrPermission
	}
	args, err := parseKernProcArgs2(buf[:size])
	if err != nil {
		return nil, err
	}
	after, err := StartTicks(pid)
	if err != nil || after != before {
		return nil, errors.New("service_process_identity_changed")
	}
	return args, nil
}

func listPIDsByKind(kind, typeinfo uint32) ([]int, error) {
	fn, err := loadDarwinLibproc()
	if err != nil {
		return nil, err
	}
	byteHint := fn.listpids(kind, typeinfo, nil, 0)
	if byteHint <= 0 {
		return nil, errors.New("proc_listpids_failed")
	}
	capCount := max(int(byteHint)/4, 64) + 64
	buf := make([]int32, capCount)
	actual := fn.listpids(kind, typeinfo, unsafe.Pointer(&buf[0]), int32(len(buf)*4))
	if actual <= 0 {
		return nil, errors.New("proc_listpids_failed")
	}
	count := min(int(actual)/4, len(buf))
	pids := make([]int, 0, count)
	for i := 0; i < count; i++ {
		if buf[i] > 0 {
			pids = append(pids, int(buf[i]))
		}
	}
	return pids, nil
}

// ListAllPIDs returns all visible positive PIDs via proc_listpids(PROC_ALL_PIDS).
func ListAllPIDs() ([]int, error) {
	return listPIDsByKind(darwinProcAllPIDs, 0)
}

// ListUIDPIDs returns positive PIDs owned by uid via proc_listpids(PROC_UID_ONLY).
func ListUIDPIDs(uid int) ([]int, error) {
	if uid < 0 {
		uid = os.Getuid()
	}
	return listPIDsByKind(darwinProcUIDOnly, uint32(uid))
}

// ListChildPIDs returns direct child PIDs of ppid via proc_listchildpids.
func ListChildPIDs(ppid int) ([]int, error) {
	if ppid <= 0 || ppid > math.MaxInt32 {
		return nil, os.ErrNotExist
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return nil, err
	}
	for capacity := 128; capacity <= 65536; capacity *= 2 {
		buf := make([]int32, capacity)
		count := fn.listchildpids(int32(ppid), unsafe.Pointer(&buf[0]), int32(len(buf)*4))
		if count < 0 {
			return nil, errors.New("proc_listchildpids_failed")
		}
		if int(count) < capacity {
			out := make([]int, 0, count)
			for i := 0; i < int(count); i++ {
				if buf[i] > 0 {
					out = append(out, int(buf[i]))
				}
			}
			return out, nil
		}
	}
	return nil, errors.New("proc_listchildpids_overflow")
}

// ProcessRSS returns resident memory bytes for pid via PROC_PIDTASKINFO.
func ProcessRSS(pid int) (uint64, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, os.ErrNotExist
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return 0, err
	}
	var taskBuf [darwinProcTaskInfoSize]byte
	if fn.pidinfo(int32(pid), darwinProcPIDTaskInfo, 0, unsafe.Pointer(&taskBuf[0]), darwinProcTaskInfoSize) != darwinProcTaskInfoSize {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return 0, os.ErrNotExist
		}
		return 0, os.ErrPermission
	}
	return binary.LittleEndian.Uint64(taskBuf[8:16]), nil
}

// HasMappedInode checks whether (device, inode) is mapped into pid via PROC_PIDREGIONPATHINFO.
func HasMappedInode(pid int, device uint32, inode uint64) (bool, error) {
	if pid <= 0 || pid > math.MaxInt32 || inode == 0 {
		return false, os.ErrInvalid
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return false, err
	}
	var buf [darwinRegionPathInfoSize]byte
	var addr uint64
	sawAny := false
	for {
		if fn.pidinfo(int32(pid), darwinProcPIDRegionPath, addr, unsafe.Pointer(&buf[0]), darwinRegionPathInfoSize) <= 0 {
			if sawAny {
				return false, nil
			}
			return false, errors.New("proc_region_unreadable")
		}
		sawAny = true
		priAddr := binary.LittleEndian.Uint64(buf[80:88])
		priSize := binary.LittleEndian.Uint64(buf[88:96])
		vstDev := binary.LittleEndian.Uint32(buf[96:100])
		vstIno := binary.LittleEndian.Uint64(buf[104:112])
		if vstIno == inode && vstDev == device {
			return true, nil
		}
		next := priAddr + priSize
		if next <= addr {
			return false, nil
		}
		addr = next
	}
}
