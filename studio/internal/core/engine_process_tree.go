package core

import (
	"cmp"
	"encoding/json"
	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/l10n"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

type (
	engineProcessIdentity = proctree.Identity
	engineProcessRow      = proctree.Row
	boundedProcessOutput  = proctree.BoundedOutput
)

var (
	engineProcessTableFunc    = proctree.Table
	engineProcessParentReader = proctree.ReadParent
	engineProcessGroupReader  = proctree.ReadGroup
)

func (s *Service) procOps() proctree.Ops {
	return proctree.Ops{
		Table:      engineProcessTableFunc,
		ReadParent: engineProcessParentReader,
		ReadGroup:  engineProcessGroupReader,
		ReadTicks:  s.processTicks,
	}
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
		if key, value, ok := strings.Cut(pair, "="); ok && key != "" && !proctree.IsBlockedEnv(key, value) {
			environment[key] = value
		}
	}
	if runtime.GOOS != "windows" && len(environment["TMPDIR"]) > 60 {
		if info, err := os.Stat("/tmp"); err == nil && info.IsDir() {
			environment["TMPDIR"] = "/tmp"
		}
	}
	for key, value := range startup.Environment {
		if !proctree.IsBlockedEnv(key, value) {
			environment[key] = value
		}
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
	return proctree.IsolateProcess(cmd)
}

func (s *Service) sameEngineProcess(p engineProcessIdentity) (bool, error) {
	return s.procOps().SameProcess(p)
}

func ownerProcesses(owner engineOwner) []engineProcessIdentity {
	return append([]engineProcessIdentity{{PID: owner.PID, StartTicks: owner.StartTicks}}, owner.Workers...)
}

func (s *Service) refreshEngineTree(owner *engineOwner, path string) error {
	return s.refreshEngineTreeMode(owner, path, false)
}

func (s *Service) refreshEngineTreeMode(owner *engineOwner, path string, allowExitedRootGroup bool) error {
	if !owner.Local {
		return nil
	}
	workers, err := s.procOps().DiscoverWorkers(
		proctree.Identity{PID: owner.PID, StartTicks: owner.StartTicks},
		owner.ProcessGroup, owner.Workers, allowExitedRootGroup,
	)
	if err != nil {
		return err
	}
	next := *owner
	next.Workers = workers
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
	return writeFileAtomic(filepath.Dir(path), path, raw, 0)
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
			if same, checkErr := s.sameEngineProcess(p); checkErr != nil || same {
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
	timeout := cmp.Or(s.orphanStopTimeout, 10*time.Second)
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
	return proctree.UniquePositivePIDs(raw)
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
