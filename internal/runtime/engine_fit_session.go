package runtime

import (
	"bytes"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/hostlock"
	"inferyard/internal/platforms"
	"inferyard/internal/redaction"
)

type efSession struct {
	opts        EngineFitRunOptions
	plan        map[string]any
	system      string
	binding     map[string]any
	origin      string
	address     string
	pid         int64
	startTicks  int64
	recovering  bool
	redactor    *redaction.Redactor
	lock        *hostlock.Lock
	toolVersion string
	manifestFn  func(map[string]any) (map[string]any, error)
	checkFn     func(map[string]any) error
}

func efValidateEnginePlatform(system, engine string) error {
	if system != "Linux" && system != "Darwin" && system != "Windows" {
		return &evidence.PreflightError{Code: "engine_fit_live_requires_supported_native_platform"}
	}
	if system == "Windows" && engine != "llama-cpp" {
		return &evidence.PreflightError{Code: "engine_fit_windows_engine_unavailable"}
	}
	if engine == "ollama" {
		return &evidence.PreflightError{Code: "ollama_service_idle_observation_unavailable"}
	}
	if engine == "mlx-lm" && system != "Darwin" {
		return &evidence.PreflightError{Code: "engine_fit_engine_requires_native_macos"}
	}
	return nil
}

func efValidatePlanTargets(opts EngineFitRunOptions, plan map[string]any, system string) error {
	model := asMap(plan["model"])
	if system == "Windows" && (asString(plan["definition"]) == "engine_fit_plan.v1" || asString(model["kind"]) != "gguf") {
		return &evidence.PreflightError{Code: "engine_fit_windows_single_gguf_required"}
	}
	if !slices.Contains(toStringSlice(plan["engines"]), opts.Engine) {
		return &evidence.PreflightError{Code: "engine_not_in_frozen_plan"}
	}
	if opts.OutDir == "" || strings.ContainsRune(opts.OutDir, 0) {
		return &evidence.PreflightError{Code: "output_directory_exists"}
	}
	trimmedOut := efTrimTrailingSep(opts.OutDir)
	if _, err := os.Lstat(trimmedOut); err == nil || !errors.Is(err, os.ErrNotExist) {
		return &evidence.PreflightError{Code: "output_directory_exists"}
	}
	resolvedOut, err := evidence.ResolvePath(opts.OutDir)
	if err != nil {
		return &evidence.PreflightError{Code: "output_directory_exists"}
	}
	resolvedModel, err := evidence.ResolvePath(asString(model["path"]))
	if err != nil {
		return &evidence.PreflightError{Code: "engine_fit_model_unreadable"}
	}
	if efPathIsRelativeTo(resolvedOut, resolvedModel) {
		return &evidence.PreflightError{Code: "output_inside_model_directory"}
	}
	if opts.ServedModel == "" || utf8.RuneCountInString(opts.ServedModel) > 512 {
		return &evidence.PreflightError{Code: "invalid_served_model"}
	}
	return nil
}

func efCanonicalEqual(a, b any) bool {
	ab, errA := canonicaljson.MarshalCompact(a)
	bb, errB := canonicaljson.MarshalCompact(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

func efPrepareSession(
	opts EngineFitRunOptions,
	plan map[string]any,
	system string,
	key *string,
	lock *hostlock.Lock,
) (*efSession, error) {
	hostFn := opts.HostIdentityFn
	if hostFn == nil {
		hostFn = platforms.EngineFitHostIdentity
	}
	curHost, err := hostFn()
	if err != nil {
		return nil, err
	}
	if curHost["sha256"] != asMap(plan["host"])["sha256"] {
		return nil, &evidence.PreflightError{Code: "engine_fit_host_changed"}
	}
	manifestFn := opts.RuntimeManifestFn
	if manifestFn == nil {
		manifestFn = platforms.EngineFitRuntimeManifest
	}
	curModel, err := manifestFn(plan)
	if err != nil {
		return nil, err
	}
	if !efCanonicalEqual(curModel, plan["model"]) {
		return nil, &evidence.PreflightError{Code: "engine_fit_model_changed"}
	}
	bindFn := opts.BindServiceFn
	if bindFn == nil {
		bindFn = platforms.EngineFitBindService
	}
	binding, err := bindFn(opts.Engine, asString(asMap(plan["model"])["path"]), opts.ServerPID, opts.EndpointURL)
	if err != nil {
		return nil, err
	}
	pidVal, _ := strictInt64(binding["pid"])
	ticksVal, _ := strictInt64(binding["start_ticks"])
	originStr := asString(binding["origin"])
	addrStr := asString(binding["address"])

	recovering := lock.State().Dirty
	if recovering {
		ticksFn := opts.ProcessStartTicksFn
		if ticksFn == nil {
			ticksFn = platforms.ProcessStartTicks
		}
		isAlive := func(pid, ticks int64) (bool, error) {
			cur, tErr := ticksFn(int(pid))
			if tErr != nil {
				if errors.Is(tErr, os.ErrNotExist) {
					return false, nil
				}
				var pe *evidence.PreflightError
				if errors.As(tErr, &pe) && pe.Code == "service_process_unavailable" {
					return false, nil
				}
				return false, tErr
			}
			return cur == ticks, nil
		}
		if err := lock.VerifyManualRecovery(opts.RecoveryConfirm, opts.RecoveryNote, pidVal, ticksVal, isAlive); err != nil {
			return nil, err
		}
	} else if opts.RecoveryConfirm != "" {
		return nil, &evidence.PreflightError{Code: "unexpected_recovery_confirmation"}
	}

	var secrets []string
	if key != nil && *key != "" {
		secrets = []string{*key}
	}
	red := redaction.NewRedactor(secrets...)
	if red.ContainsSecret(plan) || red.ContainsSecret(opts.ServedModel) {
		return nil, &evidence.PreflightError{Code: "credential_in_frozen_input"}
	}
	toolVer := opts.ToolVersion
	if toolVer == "" {
		toolVer = runtimeToolVersion
	}
	checkFn := opts.CheckServiceFn
	if checkFn == nil {
		checkFn = platforms.EngineFitCheckService
	}
	return &efSession{
		opts: opts, plan: plan, system: system, binding: binding,
		origin: originStr, address: addrStr, pid: pidVal, startTicks: ticksVal,
		recovering: recovering, redactor: red, lock: lock,
		toolVersion: toolVer, manifestFn: manifestFn, checkFn: checkFn,
	}, nil
}

func efTrimTrailingSep(p string) string {
	for len(p) > 1 {
		last := p[len(p)-1]
		if last == '/' || (runtime.GOOS == "windows" && last == '\\') {
			if runtime.GOOS == "windows" && len(p) == 3 && p[1] == ':' {
				break
			}
			p = p[:len(p)-1]
			continue
		}
		break
	}
	return p
}

func efHasLoneSurrogate(raw []byte) bool {
	inStr := false
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if !inStr {
			if b == '"' {
				inStr = true
			}
			continue
		}
		if b == '"' {
			inStr = false
			continue
		}
		if b != '\\' {
			continue
		}
		if i+1 >= len(raw) {
			return false
		}
		if raw[i+1] != 'u' {
			i++
			continue
		}
		code, ok := efParseHex4(raw, i+2)
		if !ok {
			i++
			continue
		}
		i += 5
		if code >= 0xDC00 && code <= 0xDFFF {
			return true
		}
		if code >= 0xD800 && code <= 0xDBFF {
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return true
			}
			low, okLow := efParseHex4(raw, i+3)
			if !okLow || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 6
		}
	}
	return false
}

func efParseHex4(raw []byte, start int) (uint16, bool) {
	if start+4 > len(raw) {
		return 0, false
	}
	var out uint16
	for j := 0; j < 4; j++ {
		c := raw[start+j]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		out = (out << 4) | d
	}
	return out, true
}
