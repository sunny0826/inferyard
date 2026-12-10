package runtime

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

// SafetyMonitor runs periodic safety checks in a single goroutine and invokes onTrip at most once.
type SafetyMonitor struct {
	interval time.Duration
	check    func(context.Context) error
	onTrip   func(error)

	mu      sync.Mutex
	started bool
	stopped bool
	stopCh  chan struct{}
	doneCh  chan struct{}
	cancel  context.CancelFunc
}

// NewSafetyMonitor builds an async periodic monitor matching runtime/safety.py:monitor.
func NewSafetyMonitor(interval time.Duration, check func(context.Context) error, onTrip func(error)) *SafetyMonitor {
	if interval <= 0 {
		interval = time.Duration(defaultSafetyIntervalS * float64(time.Second))
	}
	return &SafetyMonitor{interval: interval, check: check, onTrip: onTrip}
}

// Start launches the background periodic monitoring goroutine. Calling Start twice is a no-op.
func (m *SafetyMonitor) Start(ctx context.Context) {
	if m == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.started = true
	m.stopped = false
	m.stopCh = make(chan struct{})
	m.doneCh = make(chan struct{})
	m.cancel = cancel
	stopCh, doneCh := m.stopCh, m.doneCh
	m.mu.Unlock()

	go m.loop(runCtx, stopCh, doneCh)
}

func (m *SafetyMonitor) loop(ctx context.Context, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	timer := time.NewTimer(m.interval)
	defer timer.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if err := m.check(ctx); err != nil {
			if m.isStopping(ctx) && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
				return
			}
			m.trip(err)
			return
		}
		timer.Reset(m.interval)
	}
}

func (m *SafetyMonitor) isStopping(ctx context.Context) bool {
	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	return stopped || ctx.Err() != nil
}

func (m *SafetyMonitor) trip(err error) {
	if m.onTrip == nil {
		return
	}
	var pe *evidence.PreflightError
	if errors.As(err, &pe) {
		m.onTrip(err)
		return
	}
	m.onTrip(&evidence.PreflightError{Code: "runtime_safety_check_failed", Message: err.Error()})
}

// Stop stops the periodic monitor goroutine and waits for it to exit. Safe to call multiple times.
func (m *SafetyMonitor) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.started {
		m.stopped = true
		m.mu.Unlock()
		return
	}
	if !m.stopped {
		m.stopped = true
		close(m.stopCh)
	}
	cancel := m.cancel
	doneCh := m.doneCh
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if doneCh != nil {
		<-doneCh
	}
}

func (g *SafetyGuard) beginTrace(periodic bool) (int64, string, *int64) {
	started := g.clockNS()
	utc := g.nowUTC().UTC().Format("2006-01-02T15:04:05.000000Z")
	var gap *int64
	if periodic {
		g.stateMu.Lock()
		if g.prevPeriodicNS != nil {
			d := started - *g.prevPeriodicNS
			gap = &d
		}
		v := started
		g.prevPeriodicNS = &v
		g.stateMu.Unlock()
	}
	return started, utc, gap
}

func (g *SafetyGuard) recordTrace(started int64, utc string, gap *int64, periodic bool, err error, obs map[string]any) error {
	if g.journal == nil {
		return nil
	}
	g.stateMu.Lock()
	g.sequence++
	seq := g.sequence
	g.stateMu.Unlock()

	trigger := "boundary"
	if periodic {
		trigger = "periodic"
	}
	var gapVal any
	if gap != nil {
		gapVal = *gap
	}
	outcome := "passed"
	var errMap any
	if err != nil {
		outcome = "error"
		var pe *evidence.PreflightError
		if errors.As(err, &pe) {
			errMap = map[string]any{"type": "PreflightError", "reason": pe.Code}
		} else {
			errMap = map[string]any{"type": "RuntimeError", "reason": nil}
		}
	}
	var obsVal any
	if obs != nil {
		obsVal = obs
	}
	return g.journal.AppendSafetyCheck(map[string]any{
		"definition":             safetyTraceDefinition,
		"run_id":                 g.journal.RunID(),
		"clock_id":               g.journal.ClockID(),
		"sequence":               seq,
		"utc":                    utc,
		"check_started_ns":       started,
		"check_finished_ns":      g.clockNS(),
		"trigger":                trigger,
		"configured_interval_ns": g.intervalNS,
		"periodic_start_gap_ns":  gapVal,
		"outcome":                outcome,
		"error":                  errMap,
		"observation":            obsVal,
	})
}

func (g *SafetyGuard) policyMap() map[string]any {
	if g.policy.RawPolicy != nil {
		cp, _ := deepCopyAny(g.policy.RawPolicy).(map[string]any)
		return cp
	}
	var maxExt any
	if g.policy.MaxExternalCPUPercent != nil {
		maxExt = *g.policy.MaxExternalCPUPercent
	}
	out := map[string]any{
		"interval_seconds":         g.policy.IntervalSeconds,
		"check_environment":        g.policy.CheckEnvironment,
		"max_external_cpu_percent": maxExt,
	}
	if g.policy.IntelPstateNoTurbo != nil {
		out["intel_pstate_no_turbo"] = int64(*g.policy.IntelPstateNoTurbo)
	}
	return out
}

// EnvironmentAdmission mirrors contracts/environment_admission.py:admission.
func EnvironmentAdmission(conditions, environment map[string]any, diagnostic bool, policy map[string]any) map[string]any {
	legacy := environmentMismatches(conditions, environment)
	source := "plan"
	if policy == nil {
		source = "config"
		if raw := asMap(conditions["environment_admission"]); raw != nil {
			policy = raw
		}
	}
	diffs := []string{}
	for _, f := range []string{"ac_online", "profile", "governor", "epp", "macos_power_policy"} {
		if condVal, exists := conditions[f]; exists {
			envVal := environment[f]
			if envVal == nil || !evidence.ValuesEqual(envVal, condVal) {
				diffs = append(diffs, f)
			}
		}
	}
	var required, blockers []string
	if policy == nil {
		required = append([]string{}, legacy...)
		blockers = append([]string{}, legacy...)
	} else {
		required = toStringSlice(policy["required_fields"])
		blockers = []string{}
		for _, f := range required {
			envVal := environment[f]
			if envVal == nil || !evidence.ValuesEqual(envVal, conditions[f]) {
				blockers = append(blockers, f)
			}
		}
	}
	policySource := "legacy"
	if policy != nil {
		policySource = source
	}
	if diagnostic {
		blockers = []string{}
	}
	var policyVal any
	if policy != nil {
		policyVal = policy
	}
	return map[string]any{
		"definition":      "environment-admission.v2",
		"diagnostic":      diagnostic,
		"policy_source":   policySource,
		"policy":          policyVal,
		"differences":     diffs,
		"required_fields": required,
		"blockers":        blockers,
	}
}

func environmentMismatches(conditions, environment map[string]any) []string {
	allowedUnknown := map[string]bool{}
	if asBool(conditions["allow_unknown_environment"]) {
		switch asString(environment["platform"]) {
		case "Windows":
			allowedUnknown = map[string]bool{"ac_online": true, "profile": true, "governor": true, "epp": true}
		case "Darwin":
			allowedUnknown = map[string]bool{"profile": true, "governor": true, "epp": true}
		}
	}
	res := []string{}
	for _, f := range []string{"ac_online", "profile", "governor", "epp"} {
		if !analysis.RequiresEnvMatch(conditions, f) {
			continue
		}
		envVal := environment[f]
		if allowedUnknown[f] && envVal == nil {
			continue
		}
		if envVal == nil || !evidence.ValuesEqual(envVal, conditions[f]) {
			res = append(res, f)
		}
	}
	if condPP, exists := conditions["macos_power_policy"]; exists {
		obs := environment["macos_power_policy"]
		if asString(environment["platform"]) != "Darwin" || !analysis.ValidPowerPolicy(obs) || !evidence.ValuesEqual(obs, condPP) {
			res = append(res, "macos_power_policy")
		}
	}
	return res
}

func resolveSafetyConfig(cfg map[string]any, opts SafetyOptions) SafetyConfig {
	if opts.Config != nil {
		sc := *opts.Config
		if sc.EnvironmentAdmission == nil && opts.EnvironmentAdmission != nil {
			sc.EnvironmentAdmission = opts.EnvironmentAdmission
		}
		return sc
	}
	raw := opts.Policy
	if raw == nil && cfg != nil {
		raw = asMap(cfg["safety"])
	}
	sc := SafetyConfig{IntervalSeconds: defaultSafetyIntervalS, EnvironmentAdmission: opts.EnvironmentAdmission}
	if raw != nil {
		cp, _ := deepCopyAny(raw).(map[string]any)
		sc.RawPolicy = cp
		if f, ok := asFloat64(raw["interval_seconds"]); ok && f > 0 {
			sc.IntervalSeconds = f
		}
		sc.CheckEnvironment = asBool(raw["check_environment"])
		if f, ok := asFloat64(raw["max_external_cpu_percent"]); ok {
			v := f
			sc.MaxExternalCPUPercent = &v
		}
		if v, ok := strictInt64(raw["intel_pstate_no_turbo"]); ok {
			iv := int(v)
			sc.IntelPstateNoTurbo = &iv
		}
	}
	budget := opts.Budget
	if budget == nil && cfg != nil {
		budget = asMap(cfg["output"])
	}
	if budget != nil {
		if v, ok := strictInt64(budget["min_disk_bytes"]); ok && v > 0 {
			sc.MinDiskBytes = v
		}
		if v, ok := strictInt64(budget["min_available_memory_bytes"]); ok && v > 0 {
			sc.MinAvailableMemoryBytes = v
		}
	}
	return sc
}

func readIntelPstateNoTurbo(sysRoot string) *int {
	f, err := os.Open(evidence.JoinRaw(sysRoot, pstateNoTurboRelPath))
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 16)
	n, _ := io.ReadFull(f, buf)
	raw := strings.TrimSpace(string(buf[:n]))
	if raw != "0" && raw != "1" {
		return nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return nil
	}
	return &v
}
