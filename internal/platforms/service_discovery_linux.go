//go:build linux

package platforms

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func readLinuxTCPTable(
	procRoot, table string,
	ipv6 bool,
	sockets map[string]listenerEndpoint,
	limitations map[string]struct{},
) bool {
	raw, err := os.ReadFile(filepath.Join(procRoot, "net", table))
	if err != nil {
		if !os.IsNotExist(err) || !ipv6 {
			limitations["listener_table_incomplete"] = struct{}{}
		}
		return false
	}
	return parseLinuxTCPTable(raw, ipv6, sockets, limitations)
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func collectLinuxListenersFromProc(
	ctx context.Context,
	procRoot string,
	startTicksFn func(int) (int64, error),
) ([]listenerProcess, map[string]struct{}, error) {
	sockets := make(map[string]listenerEndpoint)
	limitations := make(map[string]struct{})
	readable := 0
	if readLinuxTCPTable(procRoot, "tcp", false, sockets, limitations) {
		readable++
	}
	if readLinuxTCPTable(procRoot, "tcp6", true, sockets, limitations) {
		readable++
	}
	if readable == 0 {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}
	if len(sockets) == 0 {
		return nil, limitations, nil
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, nil, &discoveryError{code: "listener_enumeration_failed"}
	}
	var pidNames []string
	for _, ent := range entries {
		if isAllASCIIDigits(ent.Name()) {
			pidNames = append(pidNames, ent.Name())
		}
	}
	sort.Strings(pidNames)

	processes := make([]listenerProcess, 0)
	owned := make(map[string]struct{})
	for _, pidStr := range pidNames {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 {
			continue
		}
		ticks, err := startTicksFn(pid)
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		pidDir := filepath.Join(procRoot, pidStr)
		fdEntries, err := os.ReadDir(filepath.Join(pidDir, "fd"))
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		var matchedInodes []string
		var matchedEndpoints []listenerEndpoint
		fdReadFailed := false
		for _, fdEnt := range fdEntries {
			target, linkErr := os.Readlink(filepath.Join(pidDir, "fd", fdEnt.Name()))
			if linkErr != nil {
				limitations["listener_ownership_incomplete"] = struct{}{}
				if os.IsNotExist(linkErr) {
					continue
				}
				fdReadFailed = true
				break
			}
			if strings.HasPrefix(target, "socket:[") && strings.HasSuffix(target, "]") {
				inode := target[len("socket:[") : len(target)-1]
				if ep, exists := sockets[inode]; exists {
					matchedInodes = append(matchedInodes, inode)
					matchedEndpoints = append(matchedEndpoints, ep)
				}
			}
		}
		if fdReadFailed || len(matchedEndpoints) == 0 {
			continue
		}
		exe, err := os.Readlink(filepath.Join(pidDir, "exe"))
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		name := executableBaseName(exe)
		afterTicks, err := startTicksFn(pid)
		if err != nil {
			limitations["listener_ownership_incomplete"] = struct{}{}
			continue
		}
		if name == "" || ticks <= 0 || afterTicks != ticks {
			limitations["process_identity_unavailable"] = struct{}{}
			continue
		}
		processes = append(processes, buildListenerProcess(pid, name, ticks, matchedEndpoints, exe))
		for _, inode := range matchedInodes {
			owned[inode] = struct{}{}
		}
	}
	for inode := range sockets {
		if _, ok := owned[inode]; !ok {
			limitations["listener_ownership_incomplete"] = struct{}{}
			break
		}
	}
	return processes, limitations, nil
}

func collectListenersPlatform(ctx context.Context) ([]listenerProcess, map[string]struct{}, error) {
	return collectLinuxListenersFromProc(ctx, "/proc", StartTicks)
}
