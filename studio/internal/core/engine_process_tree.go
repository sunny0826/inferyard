package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"inferyard/studio/internal/l10n"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type engineProcessIdentity struct {
	PID        int64 `json:"pid"`
	StartTicks int64 `json:"start_ticks"`
}

type engineProcessRow struct{ pid, parent, group int64 }

var blockedEngineLoaderEnv = map[string]bool{
	"DYLD_INSERT_LIBRARIES": true,
	"DYLD_LIBRARY_PATH":     true,
	"DYLD_FRAMEWORK_PATH":   true,
	"LD_PRELOAD":            true,
	"PYTHONINSPECT":         true,
	"PYTHONSTARTUP":         true,
}

var (
	secretEngineEnvPattern = regexp.MustCompile(`(?:PASSWORD|PASSWD|SECRET|API_?KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_KEY|BEARER|MYSQL_PWD)|(?:^|_)TOKEN(?:$|_)`)
	urlAuthorityPattern    = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#"]+)`)
)

func hasEmbeddedURLCredentials(value string) bool {
	for _, match := range urlAuthorityPattern.FindAllStringSubmatch(value, -1) {
		if len(match) > 1 && strings.Contains(match[1], "@") {
			return true
		}
	}
	return false
}

func isBlockedEngineEnv(key, value string) bool {
	upper := strings.ToUpper(key)
	if blockedEngineLoaderEnv[upper] {
		return true
	}
	if secretEngineEnvPattern.MatchString(upper) && strings.TrimSpace(value) != "" {
		return true
	}
	return hasEmbeddedURLCredentials(value)
}

func configureEngineProcess(cmd *exec.Cmd, startup Startup) error {
	if !startup.Local {
		if startup.WorkingDirectory != "" {
			cmd.Dir = startup.WorkingDirectory
		}
		return nil
	}
	cmd.Dir = startup.WorkingDirectory
	environment := map[string]string{}
	for _, pair := range os.Environ() {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" || isBlockedEngineEnv(key, value) {
			continue
		}
		environment[key] = value
	}
	if runtime.GOOS != "windows" && len(environment["TMPDIR"]) > 60 {
		if info, err := os.Stat("/tmp"); err == nil && info.IsDir() {
			environment["TMPDIR"] = "/tmp"
		}
	}
	for key, value := range startup.Environment {
		if isBlockedEngineEnv(key, value) {
			continue
		}
		environment[key] = value
	}
	if startup.Family == "vllm" && !startup.LANAccess {
		if strings.TrimSpace(environment["VLLM_HOST_IP"]) == "" {
			environment["VLLM_HOST_IP"] = "127.0.0.1"
		}
		if strings.TrimSpace(environment["GLOO_SOCKET_IFNAME"]) == "" {
			for _, name := range []string{"lo0", "lo"} {
				if iface, err := net.InterfaceByName(name); err == nil && iface.Flags&net.FlagLoopback != 0 {
					environment["GLOO_SOCKET_IFNAME"] = name
					break
				}
			}
		}
	}
	keys := make([]string, 0, len(environment))
	for key := range environment {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	cmd.Env = make([]string, 0, len(keys))
	for _, key := range keys {
		cmd.Env = append(cmd.Env, key+"="+environment[key])
	}
	return isolateEngineProcess(cmd)
}

type boundedProcessOutput struct{ bytes.Buffer }

func (b *boundedProcessOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 4<<20 {
		return 0, os.ErrInvalid
	}
	return b.Buffer.Write(p)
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

var engineProcessGroupReader = func(pid int64) (int64, error) {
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

func (s *Service) confirmEngineGroupMember(p engineProcessIdentity, group int64) error {
	actual, err := engineProcessGroupReader(p.PID)
	if err != nil || actual != group {
		if err != nil {
			return err
		}
		return os.ErrInvalid
	}
	same, err := s.sameEngineProcess(p)
	if err != nil {
		return err
	}
	if !same {
		return os.ErrInvalid
	}
	return nil
}

func (s *Service) sameEngineProcess(p engineProcessIdentity) (bool, error) {
	ticks, err := s.processTicks(p.PID)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || ticks <= 0 {
		if err == nil {
			err = os.ErrInvalid
		}
		return false, err
	}
	return ticks == p.StartTicks, nil
}

func ownerProcesses(owner engineOwner) []engineProcessIdentity {
	return append([]engineProcessIdentity{{owner.PID, owner.StartTicks}}, owner.Workers...)
}

func (s *Service) refreshEngineTree(owner *engineOwner, path string) error {
	return s.refreshEngineTreeMode(owner, path, false)
}

func (s *Service) refreshEngineTreeMode(owner *engineOwner, path string, allowExitedRootGroup bool) error {
	if !owner.Local {
		return nil
	}
	if owner.StartTicks <= 0 {
		return os.ErrInvalid
	}
	rows, err := engineProcessTableFunc()
	if err != nil {
		return err
	}
	rootTicks, rootErr := s.processTicks(owner.PID)
	if rootErr != nil && !errors.Is(rootErr, os.ErrNotExist) {
		return rootErr
	}
	known := map[int64]int64{}
	for _, p := range ownerProcesses(*owner) {
		known[p.PID] = p.StartTicks
	}
	anchored := (rootErr == nil && rootTicks == owner.StartTicks) ||
		(allowExitedRootGroup && owner.ProcessGroup > 0 && errors.Is(rootErr, os.ErrNotExist))
	if !anchored {
		for _, row := range rows {
			expected, knownMember := known[row.pid]
			if !knownMember {
				continue
			}
			ticks, err := s.processTicks(row.pid)
			if err == nil && ticks == expected {
				anchored = true
				break
			}
		}
	}
	next := *owner
	var liveWorkers []engineProcessIdentity
	liveKnown := map[int64]int64{owner.PID: owner.StartTicks}
	liveParents := map[int64]int64{}
	if rootErr == nil && rootTicks == owner.StartTicks {
		liveParents[owner.PID] = owner.StartTicks
	}
	for _, w := range owner.Workers {
		same, err := s.sameEngineProcess(w)
		if err != nil {
			return err
		}
		if same {
			liveWorkers = append(liveWorkers, w)
			liveKnown[w.PID] = w.StartTicks
			liveParents[w.PID] = w.StartTicks
		}
	}
	next.Workers = liveWorkers
	for progress := true; progress; {
		progress = false
		for _, row := range rows {
			if row.pid == owner.PID {
				continue
			}
			sameGroup := row.group == owner.ProcessGroup
			parentTicks, childOfLive := liveParents[row.parent]
			if !sameGroup && !childOfLive {
				continue
			}
			ticks, err := s.processTicks(row.pid)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil || ticks <= 0 {
				return os.ErrPermission
			}
			if expected, exists := liveKnown[row.pid]; exists {
				if expected != ticks {
					return os.ErrInvalid
				}
				continue
			}
			minTicks := owner.StartTicks
			if !sameGroup && parentTicks > minTicks {
				minTicks = parentTicks
			}
			if !anchored || (sameGroup && rootErr == nil && rootTicks != owner.StartTicks) || ticks < minTicks {
				if !sameGroup {
					continue
				}
				return os.ErrInvalid
			}
			if len(next.Workers) >= 128 {
				return os.ErrInvalid
			}
			identity := engineProcessIdentity{row.pid, ticks}
			var confirmErr error
			if sameGroup {
				confirmErr = s.confirmEngineGroupMember(identity, owner.ProcessGroup)
			} else {
				confirmErr = s.confirmEngineParentMember(identity, engineProcessIdentity{row.parent, parentTicks})
			}
			if confirmErr != nil {
				same, checkErr := s.sameEngineProcess(identity)
				if checkErr == nil && !same {
					continue
				}
				if !sameGroup {
					parentSame, pErr := s.sameEngineProcess(engineProcessIdentity{row.parent, parentTicks})
					if pErr == nil && !parentSame {
						continue
					}
				}
				return confirmErr
			}
			next.Workers = append(next.Workers, identity)
			liveKnown[identity.PID] = identity.StartTicks
			liveParents[identity.PID] = identity.StartTicks
			progress = true
		}
	}
	if reflect.DeepEqual(next, *owner) {
		return nil
	}
	if path != "" {
		if err := replaceEngineOwner(path, *owner, next); err != nil {
			return err
		}
	}
	*owner = next
	return nil
}

func replaceEngineOwner(path string, expected, next engineOwner) error {
	unlock, err := lockEngineOwner(path)
	if err != nil {
		return err
	}
	defer unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var current engineOwner
	if json.Unmarshal(raw, &current) != nil || !reflect.DeepEqual(current, expected) {
		return os.ErrInvalid
	}
	raw, err = json.Marshal(next)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "engine-owner-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s *Service) ownedTreeAlive(owner *engineOwner, path string) (bool, error) {
	return s.ownedTreeAliveMode(owner, path, false)
}

func (s *Service) ownedTreeAliveMode(owner *engineOwner, path string, allowExitedRootGroup bool) (bool, error) {
	if err := s.refreshEngineTreeMode(owner, path, allowExitedRootGroup); err != nil {
		return false, err
	}
	alive := false
	for _, p := range ownerProcesses(*owner) {
		same, err := s.sameEngineProcess(p)
		if err != nil {
			return false, err
		}
		alive = alive || same
	}
	return alive, nil
}

func (s *Service) signalEngineTree(owner *engineOwner, path string, sig os.Signal) error {
	return s.signalEngineTreeMode(owner, path, sig, false)
}

func (s *Service) signalEngineTreeMode(owner *engineOwner, path string, sig os.Signal, allowExitedRootGroup bool) error {
	if err := s.refreshEngineTreeMode(owner, path, allowExitedRootGroup); err != nil {
		return err
	}
	for _, p := range ownerProcesses(*owner) {
		if _, err := s.sameEngineProcess(p); err != nil {
			return err
		}
	}
	for _, p := range ownerProcesses(*owner) {
		same, err := s.sameEngineProcess(p)
		if err != nil {
			return err
		}
		if !same {
			continue
		}
		if err = s.signalOwnedPID(p.PID, sig); err != nil {
			same, checkErr := s.sameEngineProcess(p)
			if checkErr != nil || same {
				return err
			}
		}
	}
	return nil
}

func (s *Service) terminateOwnedTree(owner *engineOwner, path string) *ApiError {
	return s.terminateOwnedTreeMode(owner, path, false)
}

func (s *Service) terminateOwnedTreeMode(owner *engineOwner, path string, liveSession bool) *ApiError {
	timeout := 10 * time.Second
	if s.orphanStopTimeout > 0 {
		timeout = s.orphanStopTimeout
	}
	groupVerified := liveSession
	for _, sig := range []os.Signal{syscall.SIGTERM, os.Kill} {
		if err := s.signalEngineTreeMode(owner, path, sig, groupVerified); err != nil {
			return orphanIdentityError()
		}
		groupVerified = true
		deadline := time.Now().Add(timeout)
		for {
			alive, err := s.ownedTreeAliveMode(owner, path, groupVerified)
			if err != nil {
				return orphanIdentityError()
			}
			if !alive {
				return nil
			}
			if time.Now().After(deadline) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	return &ApiError{Code: "engine_stop_failed", Message: l10n.TR("core.engine.err.tree_stop_failed")}
}

func buildOwnerPIDSnapshot(statePID int64, owner engineOwner) []int {
	raw := make([]int, 0, 2+len(owner.Workers))
	for _, pid := range []int64{statePID, owner.PID} {
		if pid > 0 {
			raw = append(raw, int(pid))
		}
	}
	for _, w := range owner.Workers {
		if w.PID > 0 {
			raw = append(raw, int(w.PID))
		}
	}
	return uniquePositivePIDs(raw)
}

func (s *Service) syncEntryPIDSnapshot(e *engineEntry) {
	if e == nil {
		return
	}
	snap := buildOwnerPIDSnapshot(e.owner.PID, e.owner)
	s.mu.Lock()
	if e.state.Pid > 0 {
		snap = buildOwnerPIDSnapshot(e.state.Pid, e.owner)
	}
	e.pidSnapshot = snap
	s.mu.Unlock()
}

func (s *Service) refreshEntryTree(e *engineEntry) error {
	if e == nil {
		return nil
	}
	err := s.refreshEngineTree(&e.owner, e.ownerPath)
	s.syncEntryPIDSnapshot(e)
	return err
}

func (s *Service) finishEngineTree(e *engineEntry) *ApiError {
	if !e.state.Local {
		return nil
	}
	return s.terminateOwnedTreeMode(&e.owner, e.ownerPath, true)
}
