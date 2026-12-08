package localnode

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

const maxHostStateBytes = 1 << 20

// HostLockCheckResult reports whether a benchmark may be admitted against HostLock state.
type HostLockCheckResult struct {
	Allowed    bool   `json:"allowed"`
	Reason     string `json:"reason"`
	Dirty      bool   `json:"dirty"`
	DirtyToken string `json:"dirty_token,omitempty"`
	RunID      string `json:"run_id,omitempty"`
}

type hostStatePayload struct {
	SchemaVersion *int   `json:"schema_version"`
	Dirty         *bool  `json:"dirty"`
	DirtyToken    string `json:"dirty_token"`
	RunID         string `json:"run_id"`
}

// CheckHostLockAdmission evaluates whether a benchmark run may proceed by checking:
//  1. Whether an external process currently holds an exclusive lock on lockPath.
//  2. Whether statePath (inferyard-host.state.json) has boolean dirty == true.
//
// Matches cli/src/inferyard/runtime/lock.py HostLock.clean(): a clean state file retains
// the prior run's dirty_token while setting "dirty": false. Admission checks the strict
// boolean dirty flag rather than dirty_token presence and fails closed on corrupt state.
func CheckHostLockAdmission(lockPath, statePath string) HostLockCheckResult {
	if blocked, res := checkHostLockFile(lockPath); blocked {
		return res
	}
	return checkHostStateFile(statePath)
}

func checkHostLockFile(lockPath string) (bool, HostLockCheckResult) {
	if lockPath == "" {
		return false, HostLockCheckResult{}
	}
	locked, err := ProbeFileLock(lockPath)
	if err != nil {
		return true, HostLockCheckResult{
			Allowed: false,
			Reason:  fmt.Sprintf("host_lock_probe_error: %v", err),
		}
	}
	if locked {
		return true, HostLockCheckResult{
			Allowed: false,
			Reason:  "host_lock_held",
		}
	}
	return false, HostLockCheckResult{}
}

func checkHostStateFile(statePath string) HostLockCheckResult {
	if statePath == "" {
		return HostLockCheckResult{Allowed: true, Reason: "clean_no_state"}
	}
	info, err := os.Lstat(statePath)
	if err != nil {
		if os.IsNotExist(err) {
			return HostLockCheckResult{Allowed: true, Reason: "clean_no_state"}
		}
		return HostLockCheckResult{Allowed: false, Reason: fmt.Sprintf("host_state_unreadable: %v", err)}
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return HostLockCheckResult{Allowed: false, Reason: "unsafe_host_state"}
	}
	raw, err := readBoundedFile(statePath, maxHostStateBytes)
	if err != nil {
		return HostLockCheckResult{Allowed: false, Reason: fmt.Sprintf("host_state_unreadable: %v", err)}
	}
	return evaluateHostStatePayload(raw)
}

func evaluateHostStatePayload(raw []byte) HostLockCheckResult {
	var payload hostStatePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return HostLockCheckResult{Allowed: false, Reason: "invalid_host_state_json"}
	}
	if payload.SchemaVersion == nil || *payload.SchemaVersion != 1 || payload.Dirty == nil {
		return HostLockCheckResult{Allowed: false, Reason: "invalid_host_state_schema"}
	}
	if *payload.Dirty {
		return HostLockCheckResult{
			Allowed:    false,
			Reason:     "host_state_dirty",
			Dirty:      true,
			DirtyToken: payload.DirtyToken,
			RunID:      payload.RunID,
		}
	}
	return HostLockCheckResult{
		Allowed:    true,
		Reason:     "clean",
		Dirty:      false,
		DirtyToken: payload.DirtyToken,
		RunID:      payload.RunID,
	}
}

func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := openNoFollowReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}

	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, nil
}
