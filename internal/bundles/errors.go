package bundles

import "fmt"

// Frozen context-speed.v1 profile identity constants matching contracts/context_speed_profile.py.
const (
	ContextSpeedProfile       = "context-speed.v1"
	ContextSpeedBundleID      = "zh-context-speed"
	ContextSpeedBundleVersion = "2026.10.1"
	ContextSpeedContentSHA256 = "30a0d908dcad346823a72f647435033d6f9dc31c31a7e6f0a73bfa7cb854d1d0"
)

var contextSpeedCaseIDs = map[string]struct{}{
	"context-speed-64k":  {},
	"context-speed-128k": {},
	"context-speed-256k": {},
}

// ContextSpeedCases returns a fresh map of context length -> frozen case_id.
func ContextSpeedCases() map[int]string {
	return map[int]string{
		65536:  "context-speed-64k",
		131072: "context-speed-128k",
		262144: "context-speed-256k",
	}
}

// ContractError describes a bundle or catalogue contract validation failure
// with only a safe field path and fixed reason (never raw rejected values).
type ContractError struct {
	Field  string
	Reason string
}

func (e *ContractError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Reason)
}

func (e *ContractError) ContractField() string  { return e.Field }
func (e *ContractError) ContractReason() string { return e.Reason }
