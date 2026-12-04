//go:build darwin || linux

package core

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func isolateEngineProcess(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

func engineProcessTable() ([]engineProcessRow, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,pgid=")
	var output boundedProcessOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	var rows []engineProcessRow
	for _, line := range strings.Split(output.String(), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 {
			return nil, os.ErrInvalid
		}
		values := [3]int64{}
		for i, field := range fields {
			n, err := strconv.ParseInt(field, 10, 64)
			if err != nil || n < 0 {
				return nil, os.ErrInvalid
			}
			values[i] = n
		}
		rows = append(rows, engineProcessRow{values[0], values[1], values[2]})
	}
	return rows, nil
}

func readEngineProcessGroup(pid int64) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.FormatInt(pid, 10), "-o", "pgid=")
	var output boundedProcessOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(output.String()), 10, 64)
}

func readEngineProcessParent(pid int64) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.FormatInt(pid, 10), "-o", "ppid=")
	var output boundedProcessOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return 0, err
	}
	actual, err := strconv.ParseInt(strings.TrimSpace(output.String()), 10, 64)
	if err != nil || actual < 0 {
		return 0, os.ErrInvalid
	}
	return actual, nil
}
