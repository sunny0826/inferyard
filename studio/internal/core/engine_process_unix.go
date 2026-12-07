//go:build darwin || linux

package core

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

func lockOwnerFile(f *os.File) error {
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
			return err
		}
	}
}

func unlockOwnerFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

func isolateEngineProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

func configureSubprocessGroup(cmd *exec.Cmd) {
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
	var output boundedProcessOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return output.String(), nil
}

func engineProcessTable() ([]engineProcessRow, error) {
	out, err := runPSBounded("-axo", "pid=,ppid=,pgid=")
	if err != nil {
		return nil, err
	}
	var rows []engineProcessRow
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
		rows = append(rows, engineProcessRow{vals[0], vals[1], vals[2]})
	}
	return rows, nil
}

func readEngineProcessGroup(pid int64) (int64, error) {
	out, err := runPSBounded("-p", strconv.FormatInt(pid, 10), "-o", "pgid=")
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

func readEngineProcessParent(pid int64) (int64, error) {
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
