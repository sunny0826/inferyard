package localnode

import "inferyard/internal/hostlock"

// HostLockCheckResult reports whether a benchmark may be admitted against HostLock state.
type HostLockCheckResult struct {
	Allowed    bool   `json:"allowed"`
	Reason     string `json:"reason"`
	Dirty      bool   `json:"dirty"`
	DirtyToken string `json:"dirty_token,omitempty"`
	RunID      string `json:"run_id,omitempty"`
}

// CheckHostLockAdmission evaluates whether a benchmark run may proceed by delegating to
// inferyard/internal/hostlock.CheckAdmission:
//  1. Whether an external process currently holds an exclusive lock on lockPath.
//  2. Whether statePath (inferyard-host.state.json) passes full-schema validation and has dirty == false.
func CheckHostLockAdmission(lockPath, statePath string) HostLockCheckResult {
	adm := hostlock.CheckAdmission(lockPath, statePath)
	return HostLockCheckResult{
		Allowed:    adm.Allowed,
		Reason:     adm.Reason,
		Dirty:      adm.Dirty,
		DirtyToken: adm.DirtyToken,
		RunID:      adm.RunID,
	}
}
