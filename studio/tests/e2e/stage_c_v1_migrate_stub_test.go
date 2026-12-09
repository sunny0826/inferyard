package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
	"inferyard/studio/internal/remotenode"
)

func (s *stageCV1Stub) handleRPC(req v1WireFrame, writeLine func(any) error) {
	var (
		res    any
		rpcErr *remote.RPCError
	)
	switch req.Method {
	case remote.MethodNodePing:
		res = map[string]any{
			"ok": true, "node_id": s.creds.Config.NodeID,
			"cli_version": s.opts.cliVersion, "protocol_version": remote.ProtocolVersion,
			"autostart_installed": true,
		}
	case remote.MethodNodeDeviceCheck:
		res = map[string]any{"snapshot": map[string]any{"cpu_model": "stage-c-v1-stub", "status": "ok"}}
	case remote.MethodNodeMigrateRuntime:
		res, rpcErr = s.handleMigrateRuntime(req.Params)
	default:
		rpcErr = &remote.RPCError{Code: "method_not_found", Message: "unsupported method: " + req.Method}
	}
	okVal := rpcErr == nil
	resp := v1WireFrame{ID: req.ID, OK: &okVal}
	if rpcErr != nil {
		resp.Error = rpcErr
	} else {
		resp.Result = res
	}
	_ = writeLine(resp)
}

func (s *stageCV1Stub) handleMigrateRuntime(raw json.RawMessage) (any, *remote.RPCError) {
	var params map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&params); err != nil {
		return nil, &remote.RPCError{Code: "invalid_params", Message: err.Error()}
	}
	action, _ := params["action"].(string)
	switch action {
	case "", "stage_and_probe":
		return s.handleStageAndProbe(params)
	case "switch_autostart":
		return s.handleSwitchAutostart(params)
	case "rollback":
		return s.handleRollback(params)
	default:
		return nil, &remote.RPCError{Code: "invalid_request", Message: "unsupported action: " + action}
	}
}

func (s *stageCV1Stub) handleStageAndProbe(params map[string]any) (any, *remote.RPCError) {
	migID, _ := params["migration_id"].(string)
	targetVersion, _ := params["target_version"].(string)
	if targetVersion == "" {
		targetVersion = s.opts.targetVersion
	}
	stagedBin, err := s.stageBinary(targetVersion)
	if err != nil {
		return nil, &remote.RPCError{Code: "runtime_download_failed", Message: err.Error()}
	}
	cand, err := s.spawnCandidate(stagedBin, migID, parseProbeTimeoutParam(params["probe_timeout"]))
	if err != nil {
		return nil, &remote.RPCError{Code: "candidate_start_failed", Message: err.Error()}
	}
	s.mu.Lock()
	s.stagedBin = stagedBin
	s.candidate = cand
	s.mu.Unlock()

	doc := map[string]any{
		"migration_id":          migID,
		"state":                 "candidate_started",
		"target_version":        targetVersion,
		"staged_binary":         stagedBin,
		"state_dir":             s.opts.stateDir,
		"python_executable":     s.opts.pythonExe,
		"candidate_pid":         cand.pid,
		"candidate_start_ticks": cand.startTicks,
		"updated_at":            time.Now().UTC().Format(time.RFC3339),
	}
	if err := writeMigrationDoc(s.opts.stateDir, doc); err != nil {
		s.terminateCandidate()
		return nil, &remote.RPCError{Code: "operation_failed", Message: err.Error()}
	}
	runningIDs := adoptedRunningServiceIDs(s.opts.stateDir)
	return map[string]any{
		"migration_id": migID, "state": "candidate_started", "target_version": targetVersion,
		"staged_binary": stagedBin, "candidate_pid": cand.pid, "running_service_ids": runningIDs,
	}, nil
}

func (s *stageCV1Stub) handleSwitchAutostart(params map[string]any) (any, *remote.RPCError) {
	migID, _ := params["migration_id"].(string)
	s.mu.Lock()
	stagedBin := s.stagedBin
	s.mu.Unlock()
	if stagedBin == "" {
		return nil, &remote.RPCError{Code: "invalid_migration_state", Message: "staged binary missing"}
	}
	targetArgv := []string{stagedBin, "node", "connect", "--state-dir", s.opts.stateDir}
	switched, err := s.autostart.switchTo(targetArgv)
	if err != nil {
		_ = s.autostart.restore()
		s.terminateCandidate()
		_ = updateMigrationDoc(s.opts.stateDir, map[string]any{
			"state":      "rolled_back",
			"reason":     "autostart_switch_failed",
			"updated_at": time.Now().UTC().Format(time.RFC3339),
		})
		return nil, &remote.RPCError{Code: "autostart_switch_failed", Message: err.Error()}
	}
	if err := updateMigrationDoc(s.opts.stateDir, map[string]any{
		"state":              "autostart_switched",
		"autostart_switched": switched,
		"autostart_activate": true,
		"updated_at":         time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		return nil, &remote.RPCError{Code: "operation_failed", Message: err.Error()}
	}
	s.migrationSwitched.Store(true)
	return map[string]any{
		"migration_id": migID, "state": "autostart_switched", "autostart": switched,
	}, nil
}

func (s *stageCV1Stub) handleRollback(params map[string]any) (any, *remote.RPCError) {
	migID, _ := params["migration_id"].(string)
	reason, _ := params["reason"].(string)
	_ = s.autostart.restore()
	s.terminateCandidate()
	s.migrationSwitched.Store(false)
	updates := map[string]any{
		"state":      "rolled_back",
		"updated_at": time.Now().UTC().Format(time.RFC3339),
	}
	if reason != "" {
		updates["reason"] = reason
	}
	_ = updateMigrationDoc(s.opts.stateDir, updates)
	return map[string]any{"migration_id": migID, "state": "rolled_back"}, nil
}

func (s *stageCV1Stub) stageBinary(targetVersion string) (string, error) {
	raw, err := os.ReadFile(s.opts.builtBin)
	if err != nil {
		return "", err
	}
	dst := filepath.Join(s.opts.stateDir, "runtime", targetVersion, inferyarddBinName())
	if err := writeAtomicBytes(dst, raw, 0o700); err != nil {
		return "", err
	}
	return dst, nil
}

func (s *stageCV1Stub) spawnCandidate(stagedBin, migID string, probeTimeout time.Duration) (*stageCCandidateProc, error) {
	logPath := filepath.Join(s.opts.stateDir, "runtime", "candidate-"+migID+".log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return nil, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(
		stagedBin, "node", "connect",
		"--state-dir", s.opts.stateDir,
		"--migration-id", migID,
		"--probe-timeout", probeTimeout.String(),
	)
	env := os.Environ()
	if s.opts.pythonPath != "" {
		env = withEnvOverride(env, "PYTHONPATH", s.opts.pythonPath)
	}
	if s.opts.pythonExe != "" {
		env = withEnvOverride(env, "INFERYARD_PYTHON", s.opts.pythonExe)
	}
	cmd.Env = env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	startErr := cmd.Start()
	_ = logFile.Close()
	if startErr != nil {
		return nil, startErr
	}
	pid := int64(cmd.Process.Pid)
	ticks, err := proctree.StartTicks(pid)
	if err != nil || ticks <= 0 {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("candidate start ticks failed: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return &stageCCandidateProc{cmd: cmd, pid: pid, startTicks: ticks, exited: exited}, nil
}

func (s *stageCV1Stub) terminateCandidate() {
	s.mu.Lock()
	cand := s.candidate
	s.mu.Unlock()
	if cand == nil {
		return
	}
	_ = proctree.SignalPID(cand.pid, syscall.SIGTERM)
	select {
	case <-cand.exited:
		return
	case <-time.After(2 * time.Second):
	}
	_ = proctree.SignalPID(cand.pid, os.Kill)
	select {
	case <-cand.exited:
	case <-time.After(3 * time.Second):
	}
}

func parseProbeTimeoutParam(raw any) time.Duration {
	switch v := raw.(type) {
	case json.Number:
		if f, err := v.Float64(); err == nil && f > 0 {
			return time.Duration(f * float64(time.Second))
		}
	case float64:
		if v > 0 {
			return time.Duration(v * float64(time.Second))
		}
	}
	return remotenode.DefaultProbeTimeout
}

func adoptedRunningServiceIDs(stateDir string) []string {
	store := remotenode.NewReceiptStore(remotenode.ReceiptStoreOptions{StateDir: stateDir})
	adopted := store.AdoptedServices()
	ids := make([]string, 0, len(adopted))
	for _, svc := range adopted {
		ids = append(ids, svc.ServiceID)
	}
	return ids
}

func readMigrationDoc(stateDir string) (map[string]any, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, remotenode.MigrationFileName))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func writeMigrationDoc(stateDir string, doc map[string]any) error {
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicBytes(filepath.Join(stateDir, remotenode.MigrationFileName), append(raw, '\n'), 0o600)
}

func updateMigrationDoc(stateDir string, updates map[string]any) error {
	doc, err := readMigrationDoc(stateDir)
	if err != nil {
		doc = make(map[string]any)
	}
	for k, v := range updates {
		doc[k] = v
	}
	return writeMigrationDoc(stateDir, doc)
}
