//go:build darwin

package platforms

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

const (
	cfEncodingUTF8      uint32 = 0x08000100
	cfNumberLongLong    int32  = 11
	ioKitSearchRecurPar uint32 = 3
)

type darwinCFIKitFuncs struct {
	cfStringCreateWithCString func(alloc uintptr, cstr string, enc uint32) uintptr
	cfStringGetCString        func(ref uintptr, buf *byte, bufSize int64, enc uint32) uint8
	cfDataGetLength           func(ref uintptr) int64
	cfDataGetBytePtr          func(ref uintptr) *byte
	cfGetTypeID               func(ref uintptr) uintptr
	cfStringGetTypeID         func() uintptr
	cfDataGetTypeID           func() uintptr
	cfNumberGetTypeID         func() uintptr
	cfDictGetTypeID           func() uintptr
	cfNumberIsFloatType       func(ref uintptr) uint8
	cfNumberGetValue          func(ref uintptr, numType int32, valPtr unsafe.Pointer) uint8
	cfDictGetValue            func(dict uintptr, key uintptr) uintptr
	cfRelease                 func(ref uintptr)

	ioServiceMatching               func(name string) uintptr
	ioServiceGetMatchingServices    func(mainPort uint32, matching uintptr, existing *uint32) int32
	ioIteratorNext                  func(iter uint32) uint32
	ioObjectRelease                 func(obj uint32) int32
	ioRegistryEntrySearchCFProperty func(entry uint32, plane string, key uintptr, alloc uintptr, opts uint32) uintptr

	iopsCopyPowerSourcesInfo       func() uintptr
	iopsGetProvidingPowerSourceTyp func(blob uintptr) uintptr
	iopmCopyPMPreferences          func() uintptr
}

var loadDarwinCFIOKit = sync.OnceValues(func() (darwinCFIKitFuncs, error) {
	cfH, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinCFIKitFuncs{}, err
	}
	ioH, err := purego.Dlopen("/System/Library/Frameworks/IOKit.framework/IOKit", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return darwinCFIKitFuncs{}, err
	}
	var fn darwinCFIKitFuncs
	purego.RegisterLibFunc(&fn.cfStringCreateWithCString, cfH, "CFStringCreateWithCString")
	purego.RegisterLibFunc(&fn.cfStringGetCString, cfH, "CFStringGetCString")
	purego.RegisterLibFunc(&fn.cfDataGetLength, cfH, "CFDataGetLength")
	purego.RegisterLibFunc(&fn.cfDataGetBytePtr, cfH, "CFDataGetBytePtr")
	purego.RegisterLibFunc(&fn.cfGetTypeID, cfH, "CFGetTypeID")
	purego.RegisterLibFunc(&fn.cfStringGetTypeID, cfH, "CFStringGetTypeID")
	purego.RegisterLibFunc(&fn.cfDataGetTypeID, cfH, "CFDataGetTypeID")
	purego.RegisterLibFunc(&fn.cfNumberGetTypeID, cfH, "CFNumberGetTypeID")
	purego.RegisterLibFunc(&fn.cfDictGetTypeID, cfH, "CFDictionaryGetTypeID")
	purego.RegisterLibFunc(&fn.cfNumberIsFloatType, cfH, "CFNumberIsFloatType")
	purego.RegisterLibFunc(&fn.cfNumberGetValue, cfH, "CFNumberGetValue")
	purego.RegisterLibFunc(&fn.cfDictGetValue, cfH, "CFDictionaryGetValue")
	purego.RegisterLibFunc(&fn.cfRelease, cfH, "CFRelease")

	purego.RegisterLibFunc(&fn.ioServiceMatching, ioH, "IOServiceMatching")
	purego.RegisterLibFunc(&fn.ioServiceGetMatchingServices, ioH, "IOServiceGetMatchingServices")
	purego.RegisterLibFunc(&fn.ioIteratorNext, ioH, "IOIteratorNext")
	purego.RegisterLibFunc(&fn.ioObjectRelease, ioH, "IOObjectRelease")
	purego.RegisterLibFunc(&fn.ioRegistryEntrySearchCFProperty, ioH, "IORegistryEntrySearchCFProperty")
	purego.RegisterLibFunc(&fn.iopsCopyPowerSourcesInfo, ioH, "IOPSCopyPowerSourcesInfo")
	purego.RegisterLibFunc(&fn.iopsGetProvidingPowerSourceTyp, ioH, "IOPSGetProvidingPowerSourceType")
	purego.RegisterLibFunc(&fn.iopmCopyPMPreferences, ioH, "IOPMCopyPMPreferences")
	return fn, nil
})

var (
	iokitGPUCacheMu sync.RWMutex
	iokitGPUCache   = map[bool]map[string]any{}
	spMetalRE       = regexp.MustCompile(`^spdisplays_metal(?:[1-9]\d*|_supported)$`)
)

func cfReadCString(fn darwinCFIKitFuncs, ref uintptr, strip bool) (string, bool) {
	if ref == 0 {
		return "", false
	}
	var buf [256]byte
	if fn.cfStringGetCString(ref, &buf[0], int64(len(buf)), cfEncodingUTF8) == 0 {
		return "", false
	}
	end := bytes.IndexByte(buf[:], 0)
	if end < 0 {
		end = len(buf)
	}
	s := string(buf[:end])
	if strip {
		s = strings.TrimSpace(s)
		if s == "" {
			return "", false
		}
	}
	return s, true
}

func ioSearchProperty(fn darwinCFIKitFuncs, entry uint32, name string) any {
	key := fn.cfStringCreateWithCString(0, name, cfEncodingUTF8)
	if key == 0 {
		return nil
	}
	defer fn.cfRelease(key)

	ref := fn.ioRegistryEntrySearchCFProperty(entry, "IOService", key, 0, 0)
	if ref == 0 {
		ref = fn.ioRegistryEntrySearchCFProperty(entry, "IOService", key, 0, ioKitSearchRecurPar)
	}
	if ref == 0 {
		return nil
	}
	defer fn.cfRelease(ref)

	tid := fn.cfGetTypeID(ref)
	switch tid {
	case fn.cfStringGetTypeID():
		if s, ok := cfReadCString(fn, ref, true); ok {
			return s
		}
	case fn.cfDataGetTypeID():
		length := fn.cfDataGetLength(ref)
		if length <= 0 || length > 4096 {
			return nil
		}
		ptr := fn.cfDataGetBytePtr(ref)
		if ptr == nil {
			return nil
		}
		raw := append([]byte(nil), unsafe.Slice(ptr, int(length))...)
		if name == "gpu-core-count" && (len(raw) == 4 || len(raw) == 8) {
			var v uint64
			if len(raw) == 4 {
				v = uint64(binary.LittleEndian.Uint32(raw))
			} else {
				v = binary.LittleEndian.Uint64(raw)
			}
			if v > 0 && v <= math.MaxInt64 {
				return int64(v)
			}
			return nil
		}
		trimmed := strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
		if trimmed != "" {
			return trimmed
		}
	case fn.cfNumberGetTypeID():
		var val int64
		if fn.cfNumberGetValue(ref, cfNumberLongLong, unsafe.Pointer(&val)) != 0 {
			return val
		}
	}
	return nil
}

// IOKitDisplays queries IOKit IOAccelerator devices; returns nil if IOKit cannot be queried.
func IOKitDisplays(unifiedMemory bool) map[string]any {
	iokitGPUCacheMu.RLock()
	if cached, ok := iokitGPUCache[unifiedMemory]; ok {
		iokitGPUCacheMu.RUnlock()
		return cloneMap(cached)
	}
	iokitGPUCacheMu.RUnlock()

	fn, err := loadDarwinCFIOKit()
	if err != nil {
		return nil
	}
	matching := fn.ioServiceMatching("IOAccelerator")
	if matching == 0 {
		return nil
	}
	var iter uint32
	if fn.ioServiceGetMatchingServices(0, matching, &iter) != 0 {
		return nil
	}
	defer func() {
		if iter != 0 {
			fn.ioObjectRelease(iter)
		}
	}()

	devices := []map[string]any{}
	for {
		entry := fn.ioIteratorNext(iter)
		if entry == 0 {
			break
		}
		model := ioSearchProperty(fn, entry, "model")
		ioClass := asString(ioSearchProperty(fn, entry, "IOClass"))
		metalPlugin := ioSearchProperty(fn, entry, "MetalPluginName")
		coresRaw := ioSearchProperty(fn, entry, "gpu-core-count")
		fn.ioObjectRelease(entry)

		name := strings.TrimSpace(asString(model))
		if name == "" {
			continue
		}
		var coresPtr *int64
		if c, ok := strictInt(coresRaw); ok && c > 0 {
			coresPtr = &c
		}
		pluginStr := strings.TrimSpace(asString(metalPlugin))
		paravirt := strings.Contains(strings.ToLower(name), "paravirt") ||
			strings.Contains(strings.ToLower(ioClass), "paravirt") ||
			strings.Contains(strings.ToLower(pluginStr), "paravirt")
		var supportedPtr *bool
		if !paravirt {
			sup := pluginStr != ""
			supportedPtr = &sup
		}
		devices = append(devices, appleDisplayDevice(inferGPUVendor(name, ioClass), name, coresPtr, supportedPtr, unifiedMemory))
	}

	var result map[string]any
	if len(devices) > 0 {
		result = map[string]any{
			"status":  "observed",
			"source":  "iokit:IOAccelerator",
			"devices": devices,
		}
	} else {
		result = unavailGPU("no_accelerator_devices")
	}
	iokitGPUCacheMu.Lock()
	iokitGPUCache[unifiedMemory] = cloneMap(result)
	iokitGPUCacheMu.Unlock()
	return result
}

// ParseSystemProfilerDisplays parses system_profiler SPDisplaysDataType JSON output.
func ParseSystemProfilerDisplays(text string, unifiedMemory bool) map[string]any {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return unavailGPU("invalid_output")
	}
	rows, ok := doc["SPDisplaysDataType"].([]any)
	if !ok {
		return unavailGPU("invalid_output")
	}
	devices := []map[string]any{}
	for _, rawRow := range rows {
		row, ok := rawRow.(map[string]any)
		if !ok {
			continue
		}
		model, ok := row["sppci_model"].(string)
		if !ok {
			continue
		}
		metalVal, exists := row["spdisplays_mtlgpufamilysupport"]
		if !exists {
			metalVal = row["spdisplays_metal"]
		}
		var supportedPtr *bool
		if ms, ok := metalVal.(string); ok && ms != "" {
			low := strings.ToLower(ms)
			if strings.Contains(low, "unsupported") || strings.Contains(low, "not supported") {
				f := false
				supportedPtr = &f
			} else if spMetalRE.MatchString(low) || strings.HasPrefix(low, "supported") {
				t := true
				supportedPtr = &t
			}
		}
		var coresPtr *int64
		if rawCores, ok := row["sppci_cores"]; ok && rawCores != nil {
			switch v := rawCores.(type) {
			case string:
				if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
					coresPtr = &n
				}
			default:
				if n, ok := strictInt(v); ok && n > 0 {
					coresPtr = &n
				}
			}
		}
		vendor := inferGPUVendor(asString(row["spdisplays_vendor"]), model)
		devices = append(devices, appleDisplayDevice(vendor, model, coresPtr, supportedPtr, unifiedMemory))
	}
	if len(devices) == 0 {
		return unavailGPU("invalid_output")
	}
	return map[string]any{
		"status":  "observed",
		"source":  "system_profiler",
		"devices": devices,
	}
}

// AppleGPUSnapshot probes macOS GPU via IOKit with system_profiler fallback.
func AppleGPUSnapshot(ctx context.Context, unifiedMemory bool) map[string]any {
	if native := IOKitDisplays(unifiedMemory); native != nil {
		return native
	}
	if ctx.Err() != nil {
		return unavailGPU("probe_timeout")
	}
	qCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	out, err := exec.CommandContext(
		qCtx, "/usr/sbin/system_profiler", "-json", "-detailLevel", "mini", "-timeout", "5", "SPDisplaysDataType",
	).Output()
	if err != nil {
		if errors.Is(qCtx.Err(), context.DeadlineExceeded) {
			return unavailGPU("probe_timeout")
		}
		if errors.Is(err, exec.ErrNotFound) || os.IsNotExist(err) {
			return unavailGPU("command_not_found")
		}
		if os.IsPermission(err) {
			return unavailGPU("permission_denied")
		}
		return unavailGPU("query_failed")
	}
	return ParseSystemProfilerDisplays(strings.TrimSpace(string(out)), unifiedMemory)
}
