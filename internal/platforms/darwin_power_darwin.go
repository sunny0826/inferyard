//go:build darwin

package platforms

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"inferyard/internal/evidence"
)

var (
	xcodeCLTMu     sync.Mutex
	xcodeCLTCached bool
	xcodeCLTOK     *bool
	xcodeCLTReason string

	cltCandidates = []string{
		"/var/db/xcode_select_link",
		"/Library/Developer/CommandLineTools",
		"/Applications/Xcode.app/Contents/Developer",
	}
)

func cfDictSection(fn darwinCFIKitFuncs, dict uintptr, name string) (uintptr, bool) {
	if dict == 0 || fn.cfGetTypeID(dict) != fn.cfDictGetTypeID() {
		return 0, false
	}
	key := fn.cfStringCreateWithCString(0, name, cfEncodingUTF8)
	if key == 0 {
		return 0, false
	}
	defer fn.cfRelease(key)
	return fn.cfDictGetValue(dict, key), true
}

func cfIntValue(fn darwinCFIKitFuncs, ref uintptr) (*int64, bool) {
	if ref == 0 {
		return nil, true
	}
	if fn.cfGetTypeID(ref) != fn.cfNumberGetTypeID() || fn.cfNumberIsFloatType(ref) != 0 {
		return nil, false
	}
	var val int64
	if fn.cfNumberGetValue(ref, cfNumberLongLong, unsafe.Pointer(&val)) == 0 {
		return nil, false
	}
	return &val, true
}

// ReadNativePower reads AC/battery status and macOS power policy via IOKit.
func ReadNativePower() (*bool, map[string]any) {
	fn, err := loadDarwinCFIOKit()
	if err != nil {
		return nil, nil
	}
	blob := fn.iopsCopyPowerSourcesInfo()
	prefs := fn.iopmCopyPMPreferences()
	defer func() {
		if blob != 0 {
			fn.cfRelease(blob)
		}
		if prefs != 0 {
			fn.cfRelease(prefs)
		}
	}()
	if blob == 0 || prefs == 0 {
		return nil, nil
	}
	kind, ok := cfReadCString(fn, fn.iopsGetProvidingPowerSourceTyp(blob), false)
	if !ok {
		return nil, nil
	}
	var ac bool
	switch kind {
	case "AC Power":
		ac = true
	case "Battery Power":
		ac = false
	default:
		return nil, nil
	}
	sectionName := "Battery Power"
	if ac {
		sectionName = "AC Power"
	}
	section, ok := cfDictSection(fn, prefs, sectionName)
	if !ok || section == 0 {
		return &ac, nil
	}
	lowRef, ok := cfDictSection(fn, section, "LowPowerMode")
	if !ok {
		return &ac, nil
	}
	low, ok := cfIntValue(fn, lowRef)
	if !ok || low == nil || (*low != 0 && *low != 1) {
		return &ac, nil
	}
	modeRef, ok := cfDictSection(fn, section, "powermode")
	if !ok {
		return &ac, nil
	}
	mode, ok := cfIntValue(fn, modeRef)
	if !ok {
		return &ac, nil
	}
	if mode == nil {
		altRef, ok := cfDictSection(fn, section, "PowerMode")
		if !ok {
			return &ac, nil
		}
		mode, ok = cfIntValue(fn, altRef)
		if !ok {
			return &ac, nil
		}
	}
	if mode != nil && *mode != 0 && *mode != 1 && *mode != 2 {
		return &ac, nil
	}
	var powerModeVal any = "unsupported"
	if mode != nil {
		powerModeVal = *mode
	}
	policy := map[string]any{
		"source":               PowerPolicySource,
		"ac_online":            ac,
		"low_power_mode":       *low,
		"power_mode":           powerModeVal,
		"power_mode_supported": mode != nil,
	}
	return &ac, policy
}

// XcodeCLTInstalled checks whether Apple Xcode Command Line Tools are installed.
func XcodeCLTInstalled(ctx context.Context) (*bool, string) {
	xcodeCLTMu.Lock()
	if xcodeCLTCached {
		ok, reason := xcodeCLTOK, xcodeCLTReason
		xcodeCLTMu.Unlock()
		return ok, reason
	}
	xcodeCLTMu.Unlock()

	for _, cand := range cltCandidates {
		info, err := os.Stat(cand)
		if err != nil || !info.IsDir() {
			continue
		}
		binDir := evidence.JoinRaw(evidence.JoinRaw(cand, "usr"), "bin")
		if bInfo, bErr := os.Stat(binDir); bErr == nil && bInfo.IsDir() {
			t := true
			cacheXcodeCLT(&t, "")
			return &t, ""
		}
	}

	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(qCtx, "/usr/bin/xcode-select", "-p").Output()
	if err == nil {
		text := strings.TrimSpace(string(out))
		if text != "" {
			if info, sErr := os.Stat(text); sErr == nil && info.IsDir() {
				t := true
				cacheXcodeCLT(&t, "")
				return &t, ""
			}
		}
		f := false
		cacheXcodeCLT(&f, "xcode_clt_missing")
		return &f, "xcode_clt_missing"
	}
	if errors.Is(qCtx.Err(), context.DeadlineExceeded) {
		return nil, "probe_timeout"
	}
	if errors.Is(err, exec.ErrNotFound) || os.IsNotExist(err) {
		return nil, "command_not_found"
	}
	if os.IsPermission(err) {
		return nil, "permission_denied"
	}
	f := false
	cacheXcodeCLT(&f, "xcode_clt_missing")
	return &f, "xcode_clt_missing"
}

func cacheXcodeCLT(ok *bool, reason string) {
	xcodeCLTMu.Lock()
	xcodeCLTCached = true
	xcodeCLTOK = ok
	xcodeCLTReason = reason
	xcodeCLTMu.Unlock()
}
