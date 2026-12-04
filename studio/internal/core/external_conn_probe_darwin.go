//go:build darwin

package core

import (
	"encoding/binary"
	"math"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	darwinProcPIDListFDs      = 1
	darwinProcPIDTaskInfo     = 4
	darwinProcPIDFDSocketInfo = 3
	darwinProxFDTypeSocket    = 2
	darwinSockInfoTCP         = 2
	darwinTCPStateListen      = 1
	darwinTCPStateEstablished = 4
	darwinSocketFDInfoSize    = 792
	darwinProcTaskInfoSize    = 96
	darwinGiBBytes            = 1024.0 * 1024.0 * 1024.0
)

type darwinLibprocFuncs struct {
	pidinfo   func(pid int32, flavor int32, arg uint64, buf unsafe.Pointer, size int32) int32
	pidfdinfo func(pid int32, fd int32, flavor int32, buf unsafe.Pointer, size int32) int32
}

var loadDarwinLibproc = sync.OnceValues(func() (darwinLibprocFuncs, error) {
	handle, err := purego.Dlopen("/usr/lib/libproc.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinLibprocFuncs{}, err
	}
	var fn darwinLibprocFuncs
	purego.RegisterLibFunc(&fn.pidinfo, handle, "proc_pidinfo")
	purego.RegisterLibFunc(&fn.pidfdinfo, handle, "proc_pidfdinfo")
	return fn, nil
})

type darwinProcFDInfo struct {
	FD     int32
	FDType uint32
}

// probeServerPortIdleNative checks in microseconds via libproc whether the known server
// process(es) hold a LISTEN socket on port with zero ESTABLISHED client connections.
// If any ESTABLISHED socket exists or no LISTEN socket is observed on excludePIDs,
// it returns ok=false so the caller falls back to the full lsof client formatter.
func probeServerPortIdleNative(port int, excludePIDs []int) (ExternalConnProbe, bool) {
	if port <= 0 || port > 65535 || len(excludePIDs) == 0 {
		return ExternalConnProbe{}, false
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return ExternalConnProbe{}, false
	}
	sawListen := false
	var sockBuf [darwinSocketFDInfoSize]byte
	for _, pid := range uniquePositivePIDs(excludePIDs) {
		if pid <= 0 || pid > math.MaxInt32 {
			continue
		}
		capBytes := fn.pidinfo(int32(pid), darwinProcPIDListFDs, 0, nil, 0)
		if capBytes <= 0 {
			continue
		}
		maxFDs := int(capBytes)/8 + 16
		fds := make([]darwinProcFDInfo, maxFDs)
		got := fn.pidinfo(int32(pid), darwinProcPIDListFDs, 0, unsafe.Pointer(&fds[0]), int32(len(fds)*8))
		if got <= 0 {
			continue
		}
		count := int(got) / 8
		for i := range count {
			if fds[i].FDType != darwinProxFDTypeSocket {
				continue
			}
			n := fn.pidfdinfo(int32(pid), fds[i].FD, darwinProcPIDFDSocketInfo, unsafe.Pointer(&sockBuf[0]), darwinSocketFDInfoSize)
			if n != darwinSocketFDInfoSize {
				continue
			}
			soiKind := int32(binary.LittleEndian.Uint32(sockBuf[256:260]))
			if soiKind != darwinSockInfoTCP {
				continue
			}
			lport := int(binary.BigEndian.Uint16(sockBuf[268:270]))
			if lport != port {
				continue
			}
			tcpState := int32(binary.LittleEndian.Uint32(sockBuf[344:348]))
			switch tcpState {
			case darwinTCPStateListen:
				sawListen = true
			case darwinTCPStateEstablished:
				return ExternalConnProbe{}, false
			}
		}
	}
	if !sawListen {
		return ExternalConnProbe{}, false
	}
	return ExternalConnProbe{Status: ExclusivityExclusive, Port: port}, true
}

func sampleProcessTreeRSSNativeGB(pids []int) (*float64, bool) {
	if len(pids) == 0 {
		return nil, true
	}
	fn, err := loadDarwinLibproc()
	if err != nil {
		return nil, false
	}
	var totalBytes uint64
	found := false
	var taskBuf [darwinProcTaskInfoSize]byte
	for _, pid := range pids {
		if pid <= 0 || pid > math.MaxInt32 {
			continue
		}
		n := fn.pidinfo(int32(pid), darwinProcPIDTaskInfo, 0, unsafe.Pointer(&taskBuf[0]), darwinProcTaskInfoSize)
		if n != darwinProcTaskInfoSize {
			continue
		}
		rss := binary.LittleEndian.Uint64(taskBuf[8:16])
		if rss > 0 {
			totalBytes += rss
			found = true
		}
	}
	if !found || totalBytes == 0 {
		return nil, true
	}
	rawGB := float64(totalBytes) / darwinGiBBytes
	rounded := math.Round(rawGB*100) / 100
	if rounded <= 0 {
		rounded = 0.01
	}
	return &rounded, true
}
