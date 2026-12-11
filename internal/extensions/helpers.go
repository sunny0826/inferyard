package extensions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/internal/redaction"
)

const hostLockDirEnv = "INFERYARD_HOST_LOCK_DIR"

var (
	identifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	hex64Re      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func isIdentifier(v any) bool {
	s, ok := v.(string)
	return ok && identifierRe.MatchString(s)
}

func isHex64(v any) bool {
	s, ok := v.(string)
	return ok && hex64Re.MatchString(s)
}

func isLabel(v any) bool {
	s, ok := v.(string)
	return ok && len(s) > 0
}

func strictInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint64:
		if x <= math.MaxInt64 {
			return int64(x), true
		}
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, true
		}
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) && x == math.Trunc(x) && x >= math.MinInt64 && x <= math.MaxInt64 {
			return int64(x), true
		}
	}
	return 0, false
}

func strictNonNegInt(v any) (int64, bool) {
	n, ok := strictInt64(v)
	return n, ok && n >= 0
}

func strictPosInt(v any) (int64, bool) {
	n, ok := strictInt64(v)
	return n, ok && n >= 1
}

func strictFiniteFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		if !math.IsNaN(x) && !math.IsInf(x, 0) {
			return x, true
		}
	case json.Number:
		if f, err := x.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	}
	return 0, false
}

func toStringSlice(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		if x == nil {
			return nil, false
		}
		return append([]string{}, x...), true
	case []any:
		if x == nil {
			return nil, false
		}
		out := make([]string, len(x))
		for i, item := range x {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}

func strictMapSlice(v any) ([]map[string]any, bool) {
	switch x := v.(type) {
	case []map[string]any:
		return x, x != nil
	case []any:
		if x == nil {
			return nil, false
		}
		out := make([]map[string]any, len(x))
		for i, item := range x {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return nil, false
			}
			out[i] = m
		}
		return out, true
	default:
		return nil, false
	}
}

func anySlice(v any) ([]any, bool) {
	switch x := v.(type) {
	case []any:
		return x, x != nil
	case []map[string]any:
		out := make([]any, len(x))
		for i, m := range x {
			out[i] = m
		}
		return out, true
	case []string:
		out := make([]any, len(x))
		for i, s := range x {
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}

func deepCopyAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if x == nil {
			return (map[string]any)(nil)
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = deepCopyAny(val)
		}
		return out
	case []any:
		if x == nil {
			return ([]any)(nil)
		}
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = deepCopyAny(val)
		}
		return out
	case []string:
		if x == nil {
			return ([]string)(nil)
		}
		return append([]string{}, x...)
	case []map[string]any:
		if x == nil {
			return ([]map[string]any)(nil)
		}
		out := make([]map[string]any, len(x))
		for i, val := range x {
			out[i] = deepCopyMap(val)
		}
		return out
	default:
		return v
	}
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	cp, _ := deepCopyAny(m).(map[string]any)
	return cp
}

func canonicalDigest(v any) (string, error) {
	return canonicaljson.Digest(v, true)
}

func nowISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")
}

func randomHex32() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func generateRunID(now time.Time) (string, error) {
	suffix, err := randomHex32()
	if err != nil {
		return "", err
	}
	return now.UTC().Format("20060102T150405Z-") + suffix, nil
}

func resolveHostLockPaths(lockPath, statePath string) (string, string, error) {
	if lockPath != "" && statePath != "" {
		return lockPath, statePath, nil
	}
	if lockPath != "" {
		return lockPath, filepath.Join(filepath.Dir(lockPath), hostlock.StateFileName), nil
	}
	if statePath != "" {
		return filepath.Join(filepath.Dir(statePath), hostlock.LockFileName), statePath, nil
	}
	if dir := os.Getenv(hostLockDirEnv); dir != "" {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
				return "", "", &evidence.PreflightError{Code: hostlock.ErrCodeLockUnavailable, Message: mkErr.Error()}
			}
		}
		return filepath.Join(dir, hostlock.LockFileName), filepath.Join(dir, hostlock.StateFileName), nil
	}
	lp, err := hostlock.ResolveDefaultLockPath()
	if err != nil {
		return "", "", err
	}
	sp, err := hostlock.ResolveDefaultStatePath()
	if err != nil {
		return "", "", err
	}
	return lp, sp, nil
}

func acquireHostLock(lockPath, statePath string) (*hostlock.Lock, error) {
	lp, sp, err := resolveHostLockPaths(lockPath, statePath)
	if err != nil {
		return nil, err
	}
	return hostlock.Acquire(lp, sp)
}

func prepareLiveRedactor(cfg map[string]any, values []any, requireSecret bool) (string, *redaction.Redactor, error) {
	ep := asMap(cfg["endpoint"])
	keyName := asString(ep["api_key_env"])
	var secret string
	if keyName != "" {
		secret = os.Getenv(keyName)
	}
	if (requireSecret || keyName != "") && secret == "" {
		return "", nil, evidence.NewEvidenceError("extension_credential_reference_unavailable")
	}
	var red *redaction.Redactor
	if secret != "" {
		red = redaction.NewRedactor(secret)
	} else {
		red = redaction.NewRedactor()
	}
	for _, v := range values {
		if red.ContainsSecret(v) {
			return "", nil, evidence.NewEvidenceError("extension_sensitive_frozen_input")
		}
	}
	return secret, red, nil
}

func resolveClockID(bootIDFn func() (string, error)) (string, error) {
	fn := bootIDFn
	if fn == nil {
		fn = func() (string, error) { return platforms.ReadBootID("") }
	}
	bootID, err := fn()
	if err != nil || bootID == "" {
		return "", &evidence.PreflightError{Code: "boot_identity_unavailable"}
	}
	return bootID + ":CLOCK_MONOTONIC", nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		if ctx != nil {
			return ctx.Err()
		}
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	if ctx == nil {
		<-t.C
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
