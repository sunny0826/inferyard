//go:build darwin || linux

package proctree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// LockFile acquires an exclusive advisory lock on f, retrying across EINTR.
func LockFile(f *os.File) error {
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
			return err
		}
	}
}

// UnlockFile releases the advisory lock on f.
func UnlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// IsolateProcess places cmd into its own session so it survives parent signal groups cleanly.
func IsolateProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

// ConfigureSubprocessGroup puts cmd in its own process group and configures cancellation to SIGKILL the group.
func ConfigureSubprocessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
}

func runPSBounded(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", args...)
	var output BoundedOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return output.String(), nil
}

// Table returns a snapshot of all processes with PID, PPID, and PGID.
func Table() ([]Row, error) {
	out, err := runPSBounded("-axo", "pid=,ppid=,pgid=")
	if err != nil {
		return nil, err
	}
	var rows []Row
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return nil, os.ErrInvalid
		}
		var vals [3]int64
		for i, field := range fields {
			n, err := strconv.ParseInt(field, 10, 64)
			if err != nil || n < 0 {
				return nil, os.ErrInvalid
			}
			vals[i] = n
		}
		rows = append(rows, Row{PID: vals[0], Parent: vals[1], Group: vals[2]})
	}
	return rows, nil
}

// ReadGroup returns the OS process group ID for pid.
func ReadGroup(pid int64) (int64, error) {
	out, err := runPSBounded("-p", strconv.FormatInt(pid, 10), "-o", "pgid=")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

// ReadParent returns the OS parent PID for pid.
func ReadParent(pid int64) (int64, error) {
	out, err := runPSBounded("-p", strconv.FormatInt(pid, 10), "-o", "ppid=")
	if err != nil {
		return 0, err
	}
	actual, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || actual < 0 {
		return 0, os.ErrInvalid
	}
	return actual, nil
}
