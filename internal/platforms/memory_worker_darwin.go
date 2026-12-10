//go:build darwin

package platforms

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

func memPlatformSupported() bool { return true }

func memPlatformIsWindows() bool { return false }

func memFallbackHost(_ int, rowCount int) map[string]any {
	return map[string]any{
		"memory_total":     memReading(nil, memMacOSMemTotalSource, "deadline"),
		"memory_available": memReading(nil, memMacOSMemAvailSource, "deadline"),
		"total_pids":       rowCount,
	}
}

func memRunPlatformWorker(w io.Writer, maxProcesses int) int {
	lib, err := memLoadDarwinLib()
	if err != nil {
		_ = memEmitLine(w, "error", nil)
		return 1
	}
	pids, err := memDarwinListPIDs(lib)
	if err != nil {
		_ = memEmitLine(w, "error", nil)
		return 1
	}
	if err := memEmitLine(w, "host", memDarwinBuildHost(lib, pids)); err != nil {
		return 1
	}
	limit := len(pids)
	var trunc any
	if limit > maxProcesses {
		limit = maxProcesses
		trunc = "process_limit"
	}
	for _, pid := range pids[:limit] {
		if err := memEmitLine(w, "process", memDarwinObservePID(lib, pid)); err != nil {
			return 1
		}
	}
	if err := memEmitLine(w, "done", trunc); err != nil {
		return 1
	}
	return 0
}

func memDarwinListPIDs(lib *memDarwinSyms) ([]int, error) {
	r1, _, _ := purego.SyscallN(lib.procListAllPIDs, 0, 0)
	hint := int(int32(r1))
	if hint <= 0 {
		hint = 128
	}
	capPIDs := hint + 64
	if capPIDs < 128 {
		capPIDs = 128
	}
	for capPIDs <= 262144 {
		buf := make([]int32, capPIDs)
		gotR1, _, _ := purego.SyscallN(
			lib.procListAllPIDs,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)*4),
		)
		runtime.KeepAlive(buf)
		got := int(int32(gotR1))
		if got < 0 {
			return nil, errors.New("proc_listallpids failed")
		}
		if got < capPIDs || capPIDs == 262144 {
			seen := make(map[int]struct{}, got)
			out := make([]int, 0, got)
			for i := 0; i < got && i < len(buf); i++ {
				pid := int(buf[i])
				if pid < 0 {
					continue
				}
				if _, dup := seen[pid]; dup {
					continue
				}
				seen[pid] = struct{}{}
				out = append(out, pid)
			}
			return out, nil
		}
		capPIDs *= 2
	}
	return nil, errors.New("proc_listallpids overflow")
}

func memDarwinBuildHost(lib *memDarwinSyms, pids []int) map[string]any {
	total := memReading(nil, memMacOSMemTotalSource, "host_memory_unavailable")
	if v, err := unix.SysctlUint64("hw.memsize"); err == nil && v <= math.MaxInt64 {
		total = memReading(int64(v), memMacOSMemTotalSource, nil)
	}
	avail := memReading(nil, memMacOSMemAvailSource, "host_memory_unavailable")
	if v, ok := memDarwinVMAvailable(lib); ok {
		avail = memReading(v, memMacOSMemAvailSource, nil)
	}
	return map[string]any{
		"memory_total":     total,
		"memory_available": avail,
		"total_pids":       len(pids),
	}
}

type memDarwinBasic struct {
	ruid    int
	ppid    int
	startUs int64
	name    string
}

func memDarwinReadBasic(lib *memDarwinSyms, pid int) (memDarwinBasic, string) {
	if pid <= 0 {
		return memDarwinBasic{}, "identity_or_query_unavailable"
	}
	var buf [memDarwinBSDInfoSize]byte
	r1, _, errnoVal := purego.SyscallN(
		lib.procPIDInfo,
		uintptr(int32(pid)),
		uintptr(memDarwinProcPIDTBSD),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	runtime.KeepAlive(&buf)
	if int32(r1) >= memDarwinBSDInfoSize {
		if binary.LittleEndian.Uint32(buf[4:8]) == memDarwinSZOMB {
			return memDarwinBasic{}, "process_exited"
		}
		ppid := int(binary.LittleEndian.Uint32(buf[16:20]))
		ruid := int(binary.LittleEndian.Uint32(buf[28:32]))
		name := memCStr(buf[64:96])
		if name == "" {
			name = memCStr(buf[48:64])
		}
		sec := binary.LittleEndian.Uint64(buf[120:128])
		usec := binary.LittleEndian.Uint64(buf[128:136])
		startUs := int64(sec)*1_000_000 + int64(usec)
		if startUs <= 0 {
			return memDarwinBasic{}, "identity_or_query_unavailable"
		}
		return memDarwinBasic{ruid: ruid, ppid: ppid, startUs: startUs, name: name}, ""
	}
	if syscall.Errno(errnoVal) == syscall.ESRCH {
		return memDarwinBasic{}, "process_exited"
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil {
		if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.EINVAL) {
			return memDarwinBasic{}, "process_exited"
		}
		if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
			return memDarwinBasic{}, "access_denied"
		}
		return memDarwinBasic{}, "identity_or_query_unavailable"
	}
	if kp.Proc.P_stat == memDarwinSZOMB {
		return memDarwinBasic{}, "process_exited"
	}
	startUs := kp.Proc.P_starttime.Sec*1_000_000 + int64(kp.Proc.P_starttime.Usec)
	if startUs <= 0 {
		return memDarwinBasic{}, "identity_or_query_unavailable"
	}
	return memDarwinBasic{
		ruid:    int(kp.Eproc.Pcred.P_ruid),
		ppid:    int(kp.Eproc.Ppid),
		startUs: startUs,
		name:    memCStr(kp.Proc.P_comm[:]),
	}, ""
}

func memDarwinStartIdentity(lib *memDarwinSyms) func(int) (int64, error) {
	return func(pid int) (int64, error) {
		b, reason := memDarwinReadBasic(lib, pid)
		if reason != "" {
			return 0, errors.New(reason)
		}
		return b.startUs, nil
	}
}

func memDarwinObservePID(lib *memDarwinSyms, pid int) map[string]any {
	row := map[string]any{
		"pid": pid, "start_identity": nil, "parent_pid": 0,
		"parent_start_identity": nil, "parent_identity_missing_reason": nil,
		"name": "unavailable", "uid": nil, "executable": nil, "bundle": nil,
		"rss": memReading(nil, memMacOSRSSSource, "unavailable"), "missing_reason": nil,
	}
	startFn := memDarwinStartIdentity(lib)
	finalize := func(reason string) map[string]any {
		row["missing_reason"] = reason
		row["rss"] = memReading(nil, memMacOSRSSSource, reason)
		row["bundle"] = nil
		row["start_identity"] = nil
		row["parent_start_identity"] = nil
		row["parent_identity_missing_reason"] = nil
		return row
	}
	basic, reason := memDarwinReadBasic(lib, pid)
	if reason != "" {
		return finalize(reason)
	}
	row["uid"] = basic.ruid
	row["start_identity"] = basic.startUs
	row["parent_pid"] = basic.ppid
	if basic.name != "" {
		row["name"] = basic.name
	}

	var pathBuf [memDarwinPIDPathMaxSize]byte
	pRet, _, pErr := purego.SyscallN(
		lib.procPIDPath, uintptr(int32(pid)),
		uintptr(unsafe.Pointer(&pathBuf[0])), uintptr(len(pathBuf)),
	)
	runtime.KeepAlive(&pathBuf)
	var exe string
	if int32(pRet) > 0 {
		exe = string(pathBuf[:int32(pRet)])
		row["executable"] = exe
		base := filepath.Base(exe)
		if basic.name == "" || (len(basic.name) >= 15 && strings.HasPrefix(base, basic.name)) {
			row["name"] = base
		}
	} else {
		e := syscall.Errno(pErr)
		if e == syscall.EPERM || e == syscall.EACCES {
			return finalize("access_denied")
		}
		if e == syscall.ESRCH {
			return finalize("process_exited")
		}
	}

	row["parent_start_identity"], row["parent_identity_missing_reason"] = memParentIdentity(basic.ppid, startFn)

	var taskBuf [memDarwinTaskInfoSize]byte
	tRet, _, tErr := purego.SyscallN(
		lib.procPIDInfo, uintptr(int32(pid)), uintptr(memDarwinProcPIDTask), 0,
		uintptr(unsafe.Pointer(&taskBuf[0])), uintptr(len(taskBuf)),
	)
	runtime.KeepAlive(&taskBuf)
	if int32(tRet) < memDarwinTaskInfoSize {
		e := syscall.Errno(tErr)
		if e == syscall.EPERM || e == syscall.EACCES {
			return finalize("access_denied")
		}
		if e == syscall.ESRCH {
			return finalize("process_exited")
		}
		return finalize("identity_or_query_unavailable")
	}
	rssU64 := binary.LittleEndian.Uint64(taskBuf[8:16])
	if rssU64 > math.MaxInt64 {
		return finalize("identity_or_query_unavailable")
	}
	row["rss"] = memReading(int64(rssU64), memMacOSRSSSource, nil)
	row["bundle"] = memDarwinBundleIdentity(lib, exe)

	after, afterReason := memDarwinReadBasic(lib, pid)
	if afterReason != "" {
		return finalize(afterReason)
	}
	memReconcileParent(row, after.ppid, startFn, false)
	if after.startUs != basic.startUs || after.ruid != basic.ruid {
		return finalize("identity_changed")
	}
	return row
}

func memDarwinBundleIdentity(lib *memDarwinSyms, executable string) any {
	if executable == "" {
		return nil
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return nil
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return nil
	}
	var outermost string
	cur := filepath.Dir(resolved)
	for {
		if strings.HasSuffix(cur, ".app") {
			outermost = cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	if outermost == "" {
		return nil
	}
	plistPath := filepath.Join(outermost, "Contents", "Info.plist")
	info, err := os.Stat(plistPath)
	if err != nil || info.Size() <= 0 || info.Size() > memDarwinMaxPlistBytes {
		return nil
	}
	raw, err := os.ReadFile(plistPath)
	if err != nil || !memDarwinIsAPPLPlist(lib, raw) {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Stat(outermost, &st); err != nil {
		return nil
	}
	stem := strings.TrimSuffix(filepath.Base(outermost), ".app")
	return map[string]any{
		"key":  fmt.Sprintf("%s:%d:%d", outermost, st.Dev, st.Ino),
		"name": stem,
		"path": outermost,
	}
}
