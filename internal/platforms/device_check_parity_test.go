package platforms

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

func findRepoCLIDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for range 8 {
		cand := filepath.Join(dir, "cli")
		if info, err := os.Stat(filepath.Join(cand, "pyproject.toml")); err == nil && !info.IsDir() {
			return cand
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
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

func runPythonDeviceCheck(t *testing.T, cliDir, diskPath string) map[string]any {
	t.Helper()
	uvPath, err := exec.LookPath("uv")
	if err != nil {
		t.Skipf("uv not found on PATH; skipping Python parity test")
	}
	cmd := exec.Command(uvPath, "run", "--frozen", "inferyard", "device-check", "--json", "--no-models-roots", "--disk-path", diskPath)
	cmd.Dir = cliDir
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("python inferyard device-check unavailable (%v); skipping parity test", err)
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode python output: %v\nraw=%s", err, string(out))
	}
	return doc
}

func TestDeviceCheckParityWithPython(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("real macOS host parity check runs on darwin")
	}
	cliDir := findRepoCLIDir(t)
	if cliDir == "" {
		t.Skip("cli/ directory not found")
	}
	diskDir := t.TempDir()
	pyOut := runPythonDeviceCheck(t, cliDir, diskDir)

	goExec, err := InspectDevice(context.Background(), InspectDeviceOptions{
		NoModelsRoots: true,
		DiskPath:      diskDir,
	})
	if err != nil {
		t.Fatalf("Go InspectDevice failed: %v", err)
	}
	if goExec.ExitCode != 0 || goExec.Status != asString(pyOut["status"]) || goExec.Completeness != asString(pyOut["completeness"]) {
		t.Fatalf("envelope mismatch: go=(%d,%s,%s) py=(%v,%v)", goExec.ExitCode, goExec.Status, goExec.Completeness, pyOut["status"], pyOut["completeness"])
	}

	goDetails := normalizeViaJSON(t, goExec.Details).(map[string]any)
	pyDetails := pyOut["details"].(map[string]any)

	for _, key := range []string{"kind", "model_requests_sent", "ready_to_run", "platform_capabilities", "models", "recommendation", "next_steps"} {
		if !reflect.DeepEqual(goDetails[key], pyDetails[key]) {
			t.Errorf("details.%s mismatch:\n  go=%#v\n  py=%#v", key, goDetails[key], pyDetails[key])
		}
	}

	goHW := goDetails["hardware"].(map[string]any)
	pyHW := pyDetails["hardware"].(map[string]any)
	for _, key := range []string{
		"platform", "os_version", "architecture", "cpu_model", "cpu_features",
		"logical_cpus", "physical_cpus", "memory_total_bytes", "memory_available_is_estimate",
		"page_file_total_bytes", "ac_online", "disk_path", "apple_silicon",
		"xcode_clt_installed", "gpu", "sources", "missing",
	} {
		if !reflect.DeepEqual(goHW[key], pyHW[key]) {
			t.Errorf("hardware.%s mismatch:\n  go=%#v\n  py=%#v", key, goHW[key], pyHW[key])
		}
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
	pyStarter := pyDetails["starter_recommendation"].(map[string]any)
	for _, key := range []string{
		"definition", "status", "engine", "backend", "model_id", "model_title",
		"family", "size", "engine_core", "model_format", "recommended_context",
		"estimated_download_bytes", "estimated_ram_bytes", "reason", "tier",
		"gpu", "benchmark", "recommended_args",
	} {
		if !reflect.DeepEqual(goStarter[key], pyStarter[key]) {
			t.Errorf("starter_recommendation.%s mismatch:\n  go=%#v\n  py=%#v", key, goStarter[key], pyStarter[key])
		}
	}
	goAlts := asMapSlice(goStarter["alternatives"])
	pyAlts := asMapSlice(pyStarter["alternatives"])
	if len(goAlts) != len(pyAlts) {
		t.Fatalf("starter alternatives len mismatch: go=%d py=%d", len(goAlts), len(pyAlts))
	}
	for i := range goAlts {
		for _, k := range []string{"engine", "backend", "model_id", "tier", "model_format", "recommended_context"} {
			if !reflect.DeepEqual(goAlts[i][k], pyAlts[i][k]) {
				t.Errorf("starter alternatives[%d].%s mismatch: go=%v py=%v", i, k, goAlts[i][k], pyAlts[i][k])
			}
		}
	}
}
