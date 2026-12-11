//go:build windows

package platforms

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"inferyard/internal/evidence"
)

const (
	efWinFileTypeDisk  = 1
	efWinFileBasicInfo = 0
	efWinFileStdInfo   = 1
	efWinFileIDInfo    = 18
)

var (
	efWinKernel32            = windows.NewLazySystemDLL("kernel32.dll")
	efWinGetFileInfoByHandle = efWinKernel32.NewProc("GetFileInformationByHandleEx")
)

type efWinBasicInfo struct {
	Creation   int64
	Access     int64
	Write      int64
	Change     int64
	Attributes uint32
	_          uint32
}

type efWinStandardInfo struct {
	Allocation    int64
	Size          int64
	Links         uint32
	DeletePending byte
	Directory     byte
	_             uint16
}

type efWinIDInfo struct {
	Volume uint64
	ID     [16]byte
}

func engineFitMachineIdentityPlatform() (string, string, error) {
	k, err := registry.OpenKey(
		registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`,
		registry.QUERY_VALUE|registry.WOW64_64KEY,
	)
	if err != nil {
		return "", "", preflightErr("engine_fit_host_identity_unavailable")
	}
	defer k.Close()
	raw, _, err := k.GetStringValue("MachineGuid")
	if err != nil {
		return "", "", preflightErr("engine_fit_host_identity_unavailable")
	}
	if canon, ok := efCanonicalNonZeroUUID(raw); ok {
		return canon, "Windows_registry:MachineGuid", nil
	}
	return "", "", preflightErr("engine_fit_host_identity_unavailable")
}

func engineFitHostHardwarePlatform() (string, int64, int64, error) {
	hw := hostSnapshotPlatform(context.Background())
	cpuModel := asString(hw["cpu_model"])
	logicalCPUs, okCores := strictInt(hw["logical_cpus"])
	memTotal, okMem := strictInt(hw["memory_total_bytes"])
	if cpuModel == "" || !okCores || logicalCPUs <= 0 || !okMem || memTotal <= 0 {
		return "", 0, 0, preflightErr("engine_fit_host_hardware_unavailable")
	}
	return cpuModel, logicalCPUs, memTotal, nil
}

func efWinHandleStamp(h windows.Handle) (efFileStamp, error) {
	ft, err := windows.GetFileType(h)
	if err != nil || ft != efWinFileTypeDisk {
		return efFileStamp{}, preflightErr("engine_fit_not_regular_file")
	}
	var basic efWinBasicInfo
	var std efWinStandardInfo
	var id efWinIDInfo
	for _, item := range []struct {
		class uintptr
		ptr   unsafe.Pointer
		size  uintptr
	}{
		{efWinFileBasicInfo, unsafe.Pointer(&basic), unsafe.Sizeof(basic)},
		{efWinFileStdInfo, unsafe.Pointer(&std), unsafe.Sizeof(std)},
		{efWinFileIDInfo, unsafe.Pointer(&id), unsafe.Sizeof(id)},
	} {
		r, _, callErr := efWinGetFileInfoByHandle.Call(uintptr(h), item.class, uintptr(item.ptr), item.size)
		if r == 0 {
			if callErr != nil && callErr != syscall.Errno(0) {
				return efFileStamp{}, callErr
			}
			return efFileStamp{}, errors.New("file_info_unavailable")
		}
	}
	if basic.Attributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		std.Directory != 0 || std.Size < 0 {
		return efFileStamp{}, preflightErr("engine_fit_not_regular_file")
	}
	if std.DeletePending != 0 {
		return efFileStamp{}, preflightErr("engine_fit_file_changed")
	}
	return efFileStamp{
		Dev:      id.Volume,
		InoLo:    binary.LittleEndian.Uint64(id.ID[0:8]),
		InoHi:    binary.LittleEndian.Uint64(id.ID[8:16]),
		Mode:     basic.Attributes,
		Size:     std.Size,
		MtimeNS:  basic.Write,
		CtimeNS:  basic.Change,
		CreateNS: basic.Creation,
		IsReg:    true,
	}, nil
}

func efWinOpenStamp(p string) (efFileStamp, error) {
	f, err := os.Open(p)
	if err != nil {
		return efFileStamp{}, err
	}
	defer f.Close()
	return efWinHandleStamp(windows.Handle(f.Fd()))
}

func engineFitPathStamp(p string, lstat bool) (efFileStamp, error) {
	var (
		info os.FileInfo
		err  error
	)
	if lstat {
		info, err = os.Lstat(p)
	} else {
		info, err = os.Stat(p)
	}
	if err != nil {
		return efFileStamp{}, err
	}
	dev, ino, _ := FileDeviceInode(p)
	var attrs uint32
	var createNS int64
	if fad, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && fad != nil {
		attrs = fad.FileAttributes
		createNS = fad.CreationTime.Nanoseconds()
	}
	return efFileStamp{
		Dev:      dev,
		InoLo:    ino,
		Mode:     uint32(info.Mode()) ^ attrs,
		Size:     info.Size(),
		MtimeNS:  info.ModTime().UnixNano(),
		CreateNS: createNS,
		IsReg:    info.Mode().IsRegular(),
		IsDir:    info.IsDir(),
	}, nil
}

func engineFitStableFileDigestPlatform(p string) (string, int64, error) {
	before, err := engineFitPathStamp(p, false)
	if err != nil {
		return "", 0, err
	}
	link, err := engineFitPathStamp(p, true)
	if err != nil {
		return "", 0, err
	}
	if !before.IsReg {
		return "", 0, preflightErr("engine_fit_not_regular_file")
	}
	resolved, err := evidence.ResolvePathStrict(p)
	if err != nil {
		return "", 0, err
	}
	expected, err := efWinOpenStamp(resolved)
	if err != nil {
		return "", 0, err
	}
	f, err := os.Open(resolved)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st1, err := efWinHandleStamp(windows.Handle(f.Fd()))
	if err != nil || st1 != expected {
		return "", 0, preflightErr("engine_fit_file_changed")
	}
	digest, err := EngineFitBoundedStreamSHA256(f, expected.Size)
	if err != nil {
		return "", 0, err
	}
	st2, err := efWinHandleStamp(windows.Handle(f.Fd()))
	if err != nil || st2 != expected {
		return "", 0, preflightErr("engine_fit_file_changed")
	}
	afterResolved, errR := evidence.ResolvePathStrict(p)
	afterOpen, errO := efWinOpenStamp(afterResolved)
	afterStat, err1 := engineFitPathStamp(p, false)
	afterLink, err2 := engineFitPathStamp(p, true)
	if errR != nil || errO != nil || afterOpen != expected ||
		err1 != nil || err2 != nil || afterStat != before || afterLink != link {
		return "", 0, preflightErr("engine_fit_file_changed")
	}
	return digest, expected.Size, nil
}

func efWinCheckDeadline(deadline time.Time) error {
	if !time.Now().Before(deadline) {
		return preflightErr("engine_fit_windows_observation_timeout")
	}
	return nil
}

func efWinVerifyListener(pid int, address string, port int) (string, error) {
	targetAddr, err := netip.ParseAddr(address)
	if err != nil || targetAddr.Zone() != "" {
		return "", preflightErr("endpoint_pid_mismatch")
	}
	owner, err := verifyTCPListenerOwnerPlatform(targetAddr, port, pid, map[int]struct{}{pid: {}})
	if err != nil || owner != pid {
		return "", preflightErr("endpoint_pid_mismatch")
	}
	return fmt.Sprintf("windows:tcp:%s:%d:pid:%d", address, port, pid), nil
}

func efWinReadState(pid int, deadline time.Time) (LiveProcessSnapshot, []byte, error) {
	if err := efWinCheckDeadline(deadline); err != nil {
		return LiveProcessSnapshot{}, nil, err
	}
	snap, err := InspectLiveProcess(pid)
	if err != nil {
		return LiveProcessSnapshot{}, nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	if !snap.SameUser {
		return LiveProcessSnapshot{}, nil, preflightErr("engine_fit_service_user_mismatch")
	}
	if len(snap.Argv) == 0 || len(snap.Argv) > 1024 {
		return LiveProcessSnapshot{}, nil, preflightErr("engine_fit_arguments_unavailable")
	}
	raw := efJoinRawArgv(snap.Argv)
	if len(raw) > 128*1024 {
		return LiveProcessSnapshot{}, nil, preflightErr("engine_fit_arguments_unavailable")
	}
	if err := efWinCheckDeadline(deadline); err != nil {
		return LiveProcessSnapshot{}, nil, err
	}
	return snap, raw, nil
}

func engineFitBindServicePlatform(engine, modelPath string, pid int, rawURL string) (map[string]any, error) {
	if engine != "llama-cpp" || pid < 1 {
		return nil, preflightErr("engine_fit_windows_engine_unavailable")
	}
	deadline := time.Now().Add(10 * time.Second)
	origin, address, port, err := EngineFitServiceOrigin(rawURL)
	if err != nil {
		return nil, err
	}
	snap, rawArgv, err := efWinReadState(pid, deadline)
	if err != nil {
		return nil, err
	}
	startup, source, extras, err := EngineFitStartupBinding(engine, snap.Argv, snap.Executable, snap.CWD)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	model, err := EngineFitValidateModel(startup, modelPath, source)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	modelDev, modelIno, okID := FileDeviceInode(model)
	if !okID {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	exeBefore, err := engineFitPathStamp(snap.Executable, false)
	if err != nil {
		return nil, preflightErr("engine_fit_service_identity_unavailable")
	}
	exeDigest, _, err := EngineFitStableFileDigest(snap.Executable)
	if err != nil {
		return nil, efToPreflight(err, "engine_fit_service_identity_unavailable")
	}
	listenerID, err := efWinVerifyListener(pid, address, port)
	if err != nil {
		return nil, err
	}
	afterSnap, _, errS := efWinReadState(pid, deadline)
	afterExe, errE := engineFitPathStamp(snap.Executable, false)
	afterDev, afterIno, okAfterID := FileDeviceInode(model)
	stStartup, sErr1 := os.Stat(startup)
	stModel, sErr2 := os.Stat(model)
	afterListener, errL := efWinVerifyListener(pid, address, port)
	if errS != nil || !sameLiveSnapshot(afterSnap, snap) ||
		errE != nil || afterExe != exeBefore ||
		!okAfterID || afterDev != modelDev || afterIno != modelIno ||
		sErr1 != nil || sErr2 != nil || !os.SameFile(stStartup, stModel) ||
		errL != nil || afterListener != listenerID {
		return nil, preflightErr("engine_fit_service_identity_changed")
	}
	if err := efWinCheckDeadline(deadline); err != nil {
		return nil, err
	}
	return EngineFitFormatServiceBinding(EngineFitServiceBindingInput{
		PID: pid, StartTicks: snap.StartTicks, Origin: origin, Address: address, Port: port,
		ExecutableSHA256: exeDigest, RawArgv: rawArgv, CWD: snap.CWD, HasCWD: true,
		Engine: engine, ModelPath: model, ModelDevice: modelDev, ModelInode: modelIno,
		ModelSource: source, ListenerInode: nil, ListenerIdentity: listenerID,
		ListenerSource: EngineFitWindowsListenerSource, ProcessStartSource: EngineFitWindowsStartSource,
		Extras: extras,
	}), nil
}
