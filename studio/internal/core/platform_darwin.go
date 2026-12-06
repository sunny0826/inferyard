//go:build darwin

package core

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"inferyard/studio/internal/l10n"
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
	darwinScutilProxyCacheTTL = 5 * time.Second
	darwinRenameSwap   uint32 = 0x00000002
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

func classifyDarwinPSState(raw string) (deadOrZombie bool, exiting bool) {
	state := strings.TrimSpace(raw)
	if state == "" || strings.HasPrefix(state, "Z") {
		return true, false
	}
	return false, strings.Contains(state, "E")
}

func isZombieOrExitedDarwinPID(pid int64) bool {
	deadline := time.Now().Add(2 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.FormatInt(pid, 10), "-o", "state=").Output()
		cancel()
		if err != nil {
			return syscall.Kill(int(pid), 0) == syscall.ESRCH
		}
		dead, exiting := classifyDarwinPSState(string(out))
		if dead {
			return true
		}
		if !exiting || time.Now().After(deadline) {
			return exiting
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func processStartTicks(pid int64) (int64, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return 0, os.ErrNotExist
	}
	fn, err := loadDarwinLibproc()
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
		if killErr == syscall.ESRCH || (killErr == nil && isZombieOrExitedDarwinPID(pid)) {
			return 0, os.ErrNotExist
		}
		return 0, os.ErrPermission
	}
	if info.Status == 5 {
		return 0, os.ErrNotExist
	}
	return int64(math.RoundToEven((float64(info.Seconds) + float64(info.Microseconds)/1e6) * 1e6)), nil
}

type darwinProcFDInfo struct {
	FD     int32
	FDType uint32
}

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
		fds := make([]darwinProcFDInfo, int(capBytes)/8+16)
		got := fn.pidinfo(int32(pid), darwinProcPIDListFDs, 0, unsafe.Pointer(&fds[0]), int32(len(fds)*8))
		if got <= 0 {
			continue
		}
		for i := range int(got) / 8 {
			if fds[i].FDType != darwinProxFDTypeSocket {
				continue
			}
			if fn.pidfdinfo(int32(pid), fds[i].FD, darwinProcPIDFDSocketInfo, unsafe.Pointer(&sockBuf[0]), darwinSocketFDInfoSize) != darwinSocketFDInfoSize {
				continue
			}
			if int32(binary.LittleEndian.Uint32(sockBuf[256:260])) != darwinSockInfoTCP || int(binary.BigEndian.Uint16(sockBuf[268:270])) != port {
				continue
			}
			switch int32(binary.LittleEndian.Uint32(sockBuf[344:348])) {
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
		if fn.pidinfo(int32(pid), darwinProcPIDTaskInfo, 0, unsafe.Pointer(&taskBuf[0]), darwinProcTaskInfoSize) != darwinProcTaskInfoSize {
			continue
		}
		if rss := binary.LittleEndian.Uint64(taskBuf[8:16]); rss > 0 {
			totalBytes += rss
			found = true
		}
	}
	if !found || totalBytes == 0 {
		return nil, true
	}
	rounded := max(math.Round((float64(totalBytes)/darwinGiBBytes)*100)/100, 0.01)
	return &rounded, true
}

var (
	darwinScutilProxyMu    sync.Mutex
	darwinScutilProxyValue osDownloadProxyConfig
	darwinScutilProxyUntil time.Time
)

func readOSDownloadProxy() osDownloadProxyConfig {
	nowTime := time.Now()
	darwinScutilProxyMu.Lock()
	if !darwinScutilProxyUntil.IsZero() && nowTime.Before(darwinScutilProxyUntil) {
		cached := darwinScutilProxyValue
		darwinScutilProxyMu.Unlock()
		return cached
	}
	darwinScutilProxyMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var val osDownloadProxyConfig
	if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output(); err == nil {
		val = parseDarwinScutilProxy(string(out))
	}
	darwinScutilProxyMu.Lock()
	darwinScutilProxyValue, darwinScutilProxyUntil = val, time.Now().Add(darwinScutilProxyCacheTTL)
	darwinScutilProxyMu.Unlock()
	return val
}

type darwinSwapFunc func(appDir, stageApp string) error

type darwinRenamexFuncs struct {
	renamex  func(from, to string, flags uint32) int32
	errnoPtr func() *int32
}

var loadDarwinRenamex = sync.OnceValues(func() (darwinRenamexFuncs, error) {
	handle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinRenamexFuncs{}, err
	}
	renamexSym, err := purego.Dlsym(handle, "renamex_np")
	if err != nil {
		return darwinRenamexFuncs{}, err
	}
	errnoSym, err := purego.Dlsym(handle, "__error")
	if err != nil {
		return darwinRenamexFuncs{}, err
	}
	var fns darwinRenamexFuncs
	purego.RegisterFunc(&fns.renamex, renamexSym)
	purego.RegisterFunc(&fns.errnoPtr, errnoSym)
	return fns, nil
})

func inspectPlatformInstallTarget(exePath string) updateInstallTarget {
	appDir, blockCode, blockMsg := resolveDarwinAppBundle(exePath)
	return updateInstallTarget{
		ExePath: exePath, AppPath: appDir, InstallDir: filepath.Dir(appDir),
		CanSelfUpdate: blockCode == "", BlockCode: blockCode, BlockMessage: blockMsg,
	}
}

func applyPlatformUpdate(ctx context.Context, plan platformApplyPlan) error {
	return applyDarwinUpdate(ctx, plan, renamexSwapDarwin)
}

func applyDarwinUpdate(ctx context.Context, plan platformApplyPlan, swapFn darwinSwapFunc) error {
	appDir := plan.AppPath
	if appDir == "" {
		var code, msg string
		if appDir, code, msg = resolveDarwinAppBundle(plan.ExePath); code != "" {
			return &updateCheckError{code: code, message: msg}
		}
	}
	parentDir := filepath.Dir(appDir)
	if err := checkDirWritable(parentDir); err != nil {
		return newUpdateErr("update_path_unwritable", "core.update.err.darwin_dir_unwritable_replace", err)
	}
	mountDir := filepath.Join(plan.StagingDir, "mount")
	if err := os.MkdirAll(mountDir, 0o700); err != nil {
		return newUpdateErr("update_apply_failed", "core.update.err.darwin_mount_dir_failed", err)
	}
	defer func() { _ = os.RemoveAll(mountDir) }()

	if out, err := plan.RunCmd(ctx, "hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mountDir, plan.ArtifactPath); err != nil {
		return &updateCheckError{code: "update_dmg_attach_failed", message: l10n.TRf("core.update.err.darwin_dmg_attach_failed", "detail", stringsTrimmedTail(string(out), err)), cause: err}
	}
	mounted := true
	detachDMG := func() {
		if !mounted {
			return
		}
		mounted = false
		detachCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := plan.RunCmd(detachCtx, "hdiutil", "detach", mountDir); err != nil {
			_, _ = plan.RunCmd(detachCtx, "hdiutil", "detach", "-force", mountDir)
		}
	}
	defer detachDMG()

	mountedApp := filepath.Join(mountDir, "InferYard Studio.app")
	exeName := filepath.Base(plan.ExePath)
	if exeName == "" || exeName == "." {
		exeName = "inferyard-studio"
	}
	if st, err := os.Stat(filepath.Join(mountedApp, "Contents", "MacOS", exeName)); err != nil || !st.Mode().IsRegular() {
		if st2, err2 := os.Stat(filepath.Join(mountedApp, "Contents", "MacOS", "inferyard-studio")); err2 != nil || !st2.Mode().IsRegular() {
			return newUpdateErr("update_dmg_invalid", "core.update.err.darwin_dmg_invalid")
		}
	}

	stageApp := filepath.Join(parentDir, "."+filepath.Base(appDir)+".new-"+uuid()[:8])
	cleanupStage := true
	defer func() {
		if cleanupStage {
			_ = os.RemoveAll(stageApp)
		}
	}()
	if out, err := plan.RunCmd(ctx, "ditto", mountedApp, stageApp); err != nil {
		return &updateCheckError{code: "update_apply_failed", message: l10n.TRf("core.update.err.darwin_copy_bundle_failed", "detail", stringsTrimmedTail(string(out), err)), cause: err}
	}
	_, _ = plan.RunCmd(ctx, "xattr", "-dr", "com.apple.quarantine", stageApp)
	detachDMG()

	if err := swapFn(appDir, stageApp); err != nil {
		key := "core.update.err.darwin_swap_failed"
		if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.ENOSYS) {
			key = "core.update.err.darwin_atomic_swap_unsupported"
		}
		return newUpdateErr("update_apply_failed", key, err)
	}
	cleanupStage = false
	_ = os.RemoveAll(stageApp)
	if plan.StagingDir != "" {
		_ = os.RemoveAll(plan.StagingDir)
	}
	if plan.Shutdown != nil {
		_ = plan.Shutdown()
	}
	if !plan.SkipRelaunch {
		if err := spawnDarwinRelaunch(os.Getpid(), appDir); err != nil {
			return newUpdateErr("update_relaunch_failed", "core.update.err.relaunch_failed_reopen", err)
		}
	}
	if plan.RequestQuit != nil {
		plan.RequestQuit()
	}
	return nil
}

func renamexSwapDarwin(pathA, pathB string) error {
	if strings.IndexByte(pathA, 0) >= 0 || strings.IndexByte(pathB, 0) >= 0 {
		return syscall.EINVAL
	}
	fns, err := loadDarwinRenamex()
	if err != nil {
		return syscall.ENOSYS
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	*fns.errnoPtr() = 0
	if fns.renamex(pathA, pathB, darwinRenameSwap) == 0 {
		return nil
	}
	if eno := syscall.Errno(*fns.errnoPtr()); eno != 0 {
		return eno
	}
	return syscall.EIO
}

func spawnDarwinRelaunch(pid int, appDir string) error {
	script := `pid="$1"; app="$2"; i=0; while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 150 ]; do sleep 0.1; i=$((i+1)); done; exec open -n "$app"`
	cmd := exec.Command("/bin/sh", "-c", script, "relaunch", strconv.Itoa(pid), appDir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func stringsTrimmedTail(out string, err error) string {
	for _, s := range []string{out, err.Error()} {
		if len(s) > 0 {
			if len(s) > 160 {
				return s[len(s)-160:]
			}
			return s
		}
	}
	return "unknown error"
}
