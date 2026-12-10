package catalog

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProbeNVIDIAGPUFallbackWithoutComputeCap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell shim test is unix-only")
	}
	binDir := t.TempDir()
	shim := filepath.Join(binDir, "nvidia-smi")
	script := `#!/bin/sh
case "$*" in
  *compute_cap*)
    echo "Field \"compute_cap\" is not a valid field to query." >&2
    exit 2
    ;;
  *name,memory.total*)
    echo "NVIDIA GeForce RTX 3060, 12288"
    exit 0
    ;;
esac
exit 1
`
	if err := os.WriteFile(shim, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	vram, label, ok := probeNVIDIAGPU()
	if !ok {
		t.Fatal("expected legacy nvidia-smi fallback to detect GPU")
	}
	wantVRAM := int64(12288) * 1024 * 1024
	if vram != wantVRAM || label != "NVIDIA GeForce RTX 3060" {
		t.Fatalf("got vram=%d label=%q, want vram=%d label=%q", vram, label, wantVRAM, "NVIDIA GeForce RTX 3060")
	}
}
