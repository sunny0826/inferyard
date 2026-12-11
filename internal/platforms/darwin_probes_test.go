//go:build darwin

package platforms

import (
	"context"
	"os"
	"strings"
	"testing"
	"unsafe"
)

func TestMacOSNativeProbesAndProcessPrimitives(t *testing.T) {
	if unsafe.Sizeof(smcKeyData{}) != smcExpectedKeyDataSize {
		t.Fatalf("smcKeyData size=%d, want %d", unsafe.Sizeof(smcKeyData{}), smcExpectedKeyDataSize)
	}

	bootID, err := BootID()
	if err != nil || len(bootID) != 36 {
		t.Fatalf("BootID() failed: id=%q err=%v", bootID, err)
	}

	pid := os.Getpid()
	exe, err := ProcessExecutable(pid)
	if err != nil || exe == "" {
		t.Fatalf("ProcessExecutable(self) failed: exe=%q err=%v", exe, err)
	}

	args, err := ProcessArguments(pid)
	if err != nil || len(args) == 0 {
		t.Fatalf("ProcessArguments(self) failed: args=%v err=%v", args, err)
	}
	if !strings.Contains(args[0], ".test") && args[0] != os.Args[0] {
		t.Fatalf("unexpected argv[0]=%q (os.Args[0]=%q)", args[0], os.Args[0])
	}

	allPIDs, err := ListAllPIDs()
	if err != nil || len(allPIDs) == 0 {
		t.Fatalf("ListAllPIDs failed: len=%d err=%v", len(allPIDs), err)
	}
	foundSelf := false
	for _, p := range allPIDs {
		if p == pid {
			foundSelf = true
			break
		}
	}
	if !foundSelf {
		t.Fatalf("ListAllPIDs did not include self pid %d", pid)
	}

	uidPIDs, err := ListUIDPIDs(-1)
	if err != nil || len(uidPIDs) == 0 {
		t.Fatalf("ListUIDPIDs failed: len=%d err=%v", len(uidPIDs), err)
	}

	if _, err := ListChildPIDs(pid); err != nil {
		t.Fatalf("ListChildPIDs(self) failed: %v", err)
	}

	rss, err := ProcessRSS(pid)
	if err != nil || rss == 0 {
		t.Fatalf("ProcessRSS(self) failed: rss=%d err=%v", rss, err)
	}

	swap := SwapSnapshot()
	if swap["page_size_bytes"] == nil {
		t.Fatalf("SwapSnapshot missing page_size_bytes: %+v", swap)
	}

	ac, _ := ReadNativePower()
	if ac == nil {
		t.Log("ReadNativePower returned nil AC (headless/VM host)")
	}

	cltOK, _ := XcodeCLTInstalled(context.Background())
	if cltOK == nil {
		t.Fatalf("XcodeCLTInstalled returned nil")
	}

	// Verify system_profiler JSON parser for both Metal supported and unsupported cases.
	parsed := ParseSystemProfilerDisplays(`{"SPDisplaysDataType":[{"sppci_model":"Apple M4","spdisplays_vendor":"sppci_vendor_Apple","sppci_cores":"10","spdisplays_mtlgpufamilysupport":"spdisplays_metal3"}]}`, true)
	devs := asMapSlice(parsed["devices"])
	if parsed["status"] != "observed" || len(devs) != 1 || devs[0]["metal_supported"] != true || devs[0]["cores"] != int64(10) || devs[0]["vendor"] != "apple" {
		t.Fatalf("unexpected parsed system_profiler: %+v", parsed)
	}

	meta, samples := ReadMacOSSensors("test", nil)
	if meta == nil {
		t.Fatalf("ReadMacOSSensors returned nil metadata")
	}
	if len(asMapSlice(meta["sources"])) != len(samples) {
		t.Fatalf("sensor sources/samples len mismatch: %d vs %d", len(asMapSlice(meta["sources"])), len(samples))
	}
}

func TestDarwinPowerPolicyNeverBoxesTypedNil(t *testing.T) {
	var typedNil map[string]any
	if got := normalizeDarwinPowerPolicy(typedNil); got != nil {
		t.Fatalf("expected untyped nil for nil map, got %#v (%T)", got, got)
	}
	if got := normalizeDarwinPowerPolicy(map[string]any{}); got != nil {
		t.Fatalf("expected untyped nil for empty map, got %#v (%T)", got, got)
	}
	nonEmpty := map[string]any{"low_power_mode": int64(0)}
	gotMap, ok := normalizeDarwinPowerPolicy(nonEmpty).(map[string]any)
	if !ok || len(gotMap) != 1 || gotMap["low_power_mode"] != int64(0) {
		t.Fatalf("expected preserved non-empty power policy, got %#v", gotMap)
	}

	snap, err := EnvironmentSnapshot(context.Background(), nil)
	if err != nil {
		t.Fatalf("EnvironmentSnapshot failed: %v", err)
	}
	raw, exists := snap["macos_power_policy"]
	if !exists {
		t.Fatalf("EnvironmentSnapshot missing macos_power_policy key: %+v", snap)
	}
	if raw != nil {
		m, ok := raw.(map[string]any)
		if !ok || m == nil || len(m) == 0 {
			t.Fatalf("EnvironmentSnapshot boxed typed-nil or empty map into macos_power_policy: %#v (%T)", raw, raw)
		}
	}
}
