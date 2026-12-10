//go:build darwin

package platforms

import (
	"bytes"
	"math"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	memDarwinProcAllPIDs    = 1
	memDarwinProcUIDOnly    = 4
	memDarwinProcPIDTBSD    = 3
	memDarwinProcPIDTask    = 4
	memDarwinBSDInfoSize    = 136
	memDarwinTaskInfoSize   = 96
	memDarwinPIDPathMaxSize = 4096
	memDarwinSZOMB          = 5
	memDarwinHostVMInfo64   = 4
	memDarwinVMInfo64Count  = 104
	memDarwinCFUTF8         = 0x08000100
	memDarwinMaxPlistBytes  = 1024 * 1024
)

type memDarwinSyms struct {
	procListAllPIDs uintptr
	procListPIDs    uintptr
	procPIDInfo     uintptr
	procPIDPath     uintptr

	machHostSelf       func() uint32
	taskSelfTrap       func() uint32
	hostStatistics64   uintptr
	hostPageSize       uintptr
	machPortDeallocate func(task, name uint32) int32

	cfReady         bool
	cfDataCreate    uintptr
	cfPlistCreate   uintptr
	cfGetTypeID     func(uintptr) uintptr
	cfDictGetTypeID func() uintptr
	cfStrGetTypeID  func() uintptr
	cfStrCreateCStr uintptr
	cfDictGetValue  func(uintptr, uintptr) uintptr
	cfStrGetCStr    uintptr
	cfRelease       func(uintptr)
	cfErr           error
	initErr         error
}

var (
	memDarwinOnce sync.Once
	memDarwinLib  memDarwinSyms
)

func memLoadDarwinLib() (*memDarwinSyms, error) {
	memDarwinOnce.Do(func() {
		libproc, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_LAZY)
		if err != nil {
			memDarwinLib.initErr = err
			return
		}
		libSys, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
		if err != nil {
			memDarwinLib.initErr = err
			return
		}
		if memDarwinLib.procListAllPIDs, err = purego.Dlsym(libproc, "proc_listallpids"); err != nil {
			memDarwinLib.initErr = err
			return
		}
		if memDarwinLib.procListPIDs, err = purego.Dlsym(libproc, "proc_listpids"); err != nil {
			memDarwinLib.initErr = err
			return
		}
		if memDarwinLib.procPIDInfo, err = purego.Dlsym(libproc, "proc_pidinfo"); err != nil {
			memDarwinLib.initErr = err
			return
		}
		if memDarwinLib.procPIDPath, err = purego.Dlsym(libproc, "proc_pidpath"); err != nil {
			memDarwinLib.initErr = err
			return
		}
		purego.RegisterLibFunc(&memDarwinLib.machHostSelf, libSys, "mach_host_self")
		purego.RegisterLibFunc(&memDarwinLib.taskSelfTrap, libSys, "task_self_trap")
		purego.RegisterLibFunc(&memDarwinLib.machPortDeallocate, libSys, "mach_port_deallocate")
		if memDarwinLib.hostStatistics64, err = purego.Dlsym(libSys, "host_statistics64"); err != nil {
			memDarwinLib.initErr = err
			return
		}
		if memDarwinLib.hostPageSize, err = purego.Dlsym(libSys, "host_page_size"); err != nil {
			memDarwinLib.initErr = err
			return
		}
		memInitDarwinCF(&memDarwinLib)
	})
	if memDarwinLib.initErr != nil {
		return nil, memDarwinLib.initErr
	}
	return &memDarwinLib, nil
}

func memInitDarwinCF(s *memDarwinSyms) {
	cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY)
	if err != nil {
		s.cfErr = err
		return
	}
	if s.cfDataCreate, err = purego.Dlsym(cf, "CFDataCreate"); err != nil {
		s.cfErr = err
		return
	}
	if s.cfPlistCreate, err = purego.Dlsym(cf, "CFPropertyListCreateWithData"); err != nil {
		s.cfErr = err
		return
	}
	if s.cfStrCreateCStr, err = purego.Dlsym(cf, "CFStringCreateWithCString"); err != nil {
		s.cfErr = err
		return
	}
	if s.cfStrGetCStr, err = purego.Dlsym(cf, "CFStringGetCString"); err != nil {
		s.cfErr = err
		return
	}
	purego.RegisterLibFunc(&s.cfGetTypeID, cf, "CFGetTypeID")
	purego.RegisterLibFunc(&s.cfDictGetTypeID, cf, "CFDictionaryGetTypeID")
	purego.RegisterLibFunc(&s.cfStrGetTypeID, cf, "CFStringGetTypeID")
	purego.RegisterLibFunc(&s.cfDictGetValue, cf, "CFDictionaryGetValue")
	purego.RegisterLibFunc(&s.cfRelease, cf, "CFRelease")
	s.cfReady = true
}

func memDarwinVMAvailable(lib *memDarwinSyms) (int64, bool) {
	host := lib.machHostSelf()
	if host == 0 {
		return 0, false
	}
	defer lib.machPortDeallocate(lib.taskSelfTrap(), host)
	var stats [memDarwinVMInfo64Count]uint32
	count := uint32(memDarwinVMInfo64Count)
	kr, _, _ := purego.SyscallN(
		lib.hostStatistics64,
		uintptr(host),
		uintptr(memDarwinHostVMInfo64),
		uintptr(unsafe.Pointer(&stats[0])),
		uintptr(unsafe.Pointer(&count)),
	)
	runtime.KeepAlive(&stats)
	runtime.KeepAlive(&count)
	if int32(kr) != 0 || count < 3 {
		return 0, false
	}
	var pageSize uintptr
	krPage, _, _ := purego.SyscallN(
		lib.hostPageSize,
		uintptr(host),
		uintptr(unsafe.Pointer(&pageSize)),
	)
	runtime.KeepAlive(&pageSize)
	if int32(krPage) != 0 || pageSize == 0 {
		return 0, false
	}
	avail := (uint64(stats[0]) + uint64(stats[2])) * uint64(pageSize)
	if avail > math.MaxInt64 {
		return 0, false
	}
	return int64(avail), true
}

func memDarwinIsAPPLPlist(lib *memDarwinSyms, raw []byte) bool {
	if !lib.cfReady || len(raw) == 0 {
		return false
	}
	cfData, _, _ := purego.SyscallN(lib.cfDataCreate, 0, uintptr(unsafe.Pointer(&raw[0])), uintptr(len(raw)))
	runtime.KeepAlive(raw)
	if cfData == 0 {
		return false
	}
	defer lib.cfRelease(cfData)
	plist, _, _ := purego.SyscallN(lib.cfPlistCreate, 0, cfData, 0, 0, 0)
	if plist == 0 {
		return false
	}
	defer lib.cfRelease(plist)
	if lib.cfGetTypeID(plist) != lib.cfDictGetTypeID() {
		return false
	}
	keyBytes := append([]byte("CFBundlePackageType"), 0)
	cfKey, _, _ := purego.SyscallN(lib.cfStrCreateCStr, 0, uintptr(unsafe.Pointer(&keyBytes[0])), uintptr(memDarwinCFUTF8))
	runtime.KeepAlive(keyBytes)
	if cfKey == 0 {
		return false
	}
	defer lib.cfRelease(cfKey)
	val := lib.cfDictGetValue(plist, cfKey)
	if val == 0 || lib.cfGetTypeID(val) != lib.cfStrGetTypeID() {
		return false
	}
	var valBuf [64]byte
	ok, _, _ := purego.SyscallN(lib.cfStrGetCStr, val, uintptr(unsafe.Pointer(&valBuf[0])), uintptr(len(valBuf)), uintptr(memDarwinCFUTF8))
	runtime.KeepAlive(&valBuf)
	return byte(ok) != 0 && memCStr(valBuf[:]) == "APPL"
}

func memCStr(raw []byte) string {
	if idx := bytes.IndexByte(raw, 0); idx >= 0 {
		raw = raw[:idx]
	}
	return string(raw)
}
