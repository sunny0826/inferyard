//go:build !windows

package provisioning

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

type psFileFingerprint struct {
	ino     uint64
	mtimeNS int64
	size    int64
}

func psConfigureProcGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func psApplyNoWindow(_ *exec.Cmd) {}

func psPGIDAlive(pgid int) bool {
	if pgid <= 0 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func psPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func psTerminateProcessGroup(cmd *exec.Cmd, pgid int) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	groupID := pgid
	if groupID <= 0 {
		if g, err := syscall.Getpgid(cmd.Process.Pid); err == nil && g > 0 {
			groupID = g
		}
	}
	if groupID > 0 {
		for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
			if sig == syscall.SIGKILL && !psPGIDAlive(groupID) {
				break
			}
			_ = syscall.Kill(-groupID, sig)
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && psPGIDAlive(groupID) {
				time.Sleep(50 * time.Millisecond)
			}
		}
		return
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
}

func psIsLinkedPath(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func psStatDeviceID(path string) (uint64, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Dev), true
}

func psStatFingerprint(path string) (psFileFingerprint, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return psFileFingerprint{}, false
	}
	var ino uint64
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		ino = uint64(st.Ino)
	}
	return psFileFingerprint{
		ino:     ino,
		mtimeNS: info.ModTime().UnixNano(),
		size:    info.Size(),
	}, true
}

func psCurrentMacOSVersion(ctx context.Context) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func psSetConfigEnv(env map[string]string, configDir string) {
	env["XDG_CONFIG_HOME"] = configDir
}

func psFileExecutable(info os.FileInfo, system string) bool {
	if info == nil || !info.Mode().IsRegular() {
		return false
	}
	if system == "Windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

func psIsWindowsRuntime() bool { return false }
