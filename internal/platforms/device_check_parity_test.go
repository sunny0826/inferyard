package platforms

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"runtime"
	"testing"

	"inferyard/internal/contracts/canonicaljson"
)

func TestStartTicksAndCrossOSPrimitives(t *testing.T) {
	pid := os.Getpid()
	t1, err := StartTicks(pid)
	if err != nil {
		t.Fatalf("StartTicks(self) failed: %v", err)
	}
	t2, err := StartTicks(pid)
	if err != nil {
		t.Fatalf("second StartTicks(self) failed: %v", err)
	}
	if t1 <= 0 || t1 != t2 {
		t.Fatalf("expected stable positive start ticks, got %d vs %d", t1, t2)
	}
	if _, err := StartTicks(0); !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist for pid 0, got %v", err)
	}
	if _, err := StartTicks(-1); !os.IsNotExist(err) {
		t.Fatalf("expected os.ErrNotExist for pid -1, got %v", err)
	}

	free, err := DiskFreeBytes(t.TempDir())
	if err != nil || free <= 0 {
		t.Fatalf("DiskFreeBytes failed: free=%d err=%v", free, err)
	}

	env, err := EnvironmentSnapshot(context.Background(), nil)
	if err != nil {
		t.Fatalf("EnvironmentSnapshot failed: %v", err)
	}
	if asString(env["platform"]) != PlatformName() {
		t.Fatalf("env platform mismatch: got %v want %s", env["platform"], PlatformName())
	}
	if asString(env["architecture"]) != ArchitectureName() {
		t.Fatalf("env arch mismatch: got %v want %s", env["architecture"], ArchitectureName())
	}
}

func normalizeViaJSON(t *testing.T, v any) any {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(v)
	if err != nil {
		t.Fatalf("canonicaljson marshal: %v", err)
	}
	var out any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	return out
}

func TestDeviceCheckRealHostContract(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("real macOS host device-check runs on darwin")
	}
	diskDir := t.TempDir()
	goExec, err := InspectDevice(context.Background(), InspectDeviceOptions{
		NoModelsRoots: true,
		DiskPath:      diskDir,
	})
	if err != nil {
		t.Fatalf("InspectDevice failed: %v", err)
	}
	if goExec.ExitCode != 0 || goExec.Status != "inspected" {
		t.Fatalf("unexpected InspectDevice envelope: %+v", goExec)
	}

	goDetails := normalizeViaJSON(t, goExec.Details).(map[string]any)
	for _, key := range []string{"kind", "model_requests_sent", "ready_to_run", "platform_capabilities", "hardware", "starter_recommendation"} {
		if _, exists := goDetails[key]; !exists {
			t.Errorf("details missing key %q", key)
		}
	}

	goHW := goDetails["hardware"].(map[string]any)
	if asString(goHW["platform"]) != "Darwin" {
		t.Errorf("hardware.platform = %v, want Darwin", goHW["platform"])
	}
	memTotal, okTotal := validBytes(goHW["memory_total_bytes"])
	memAvail, okAvail := validBytes(goHW["memory_available_bytes"])
	if !okTotal || !okAvail || memAvail <= 0 || memAvail > memTotal {
		t.Errorf("invalid memory_available_bytes=%v (total=%v)", goHW["memory_available_bytes"], goHW["memory_total_bytes"])
	}
	diskFree, okDisk := validBytes(goHW["disk_free_bytes"])
	if !okDisk || diskFree <= 0 {
		t.Errorf("invalid disk_free_bytes=%v", goHW["disk_free_bytes"])
	}

	goStarter := goDetails["starter_recommendation"].(map[string]any)
	for _, key := range []string{"definition", "status", "engine", "backend", "model_id", "recommended_context"} {
		if _, exists := goStarter[key]; !exists {
			t.Errorf("starter_recommendation missing key %q", key)
		}
	}
}
