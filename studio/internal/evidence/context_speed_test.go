package evidence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestContextSpeedBatchPathsHandlesSymlinkedRoot(t *testing.T) {
	realDir := t.TempDir()
	hash64 := strings.Repeat("a", 64)

	ordinaryDir := filepath.Join(realDir, "batch-ordinary")
	if err := os.MkdirAll(filepath.Join(ordinaryDir, "frozen-plan"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ordinaryDir, "batch.json"), []byte(`{"schema_version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ordinaryPlan := `{"schema_version":3,"plan_sha256":"` + hash64 + `","experiment":{"workloads":[{}]},"trials":[{}]}`
	if err := os.WriteFile(filepath.Join(ordinaryDir, "frozen-plan", "plan.json"), []byte(ordinaryPlan), 0o600); err != nil {
		t.Fatal(err)
	}

	speedDir := filepath.Join(realDir, "batch-speed")
	if err := os.MkdirAll(filepath.Join(speedDir, "frozen-plan"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(speedDir, "batch.json"), []byte(`{"schema_version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	speedPlanJSON := `{"schema_version":3,"plan_sha256":"` + hash64 + `","experiment":{"profile":"context-speed.v1","workloads":[{}]},"trials":[{}]}`
	if err := os.WriteFile(filepath.Join(speedDir, "frozen-plan", "plan.json"), []byte(speedPlanJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	linkParent := t.TempDir()
	symlinkRoot := filepath.Join(linkParent, "results-link")
	if err := os.Symlink(realDir, symlinkRoot); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	speedPaths, err := ContextSpeedBatchPaths(symlinkRoot)
	if err != nil {
		t.Fatalf("ContextSpeedBatchPaths(symlinkRoot): %v", err)
	}
	if len(speedPaths) != 1 || filepath.Base(speedPaths[0]) != "batch-speed" {
		t.Fatalf("ContextSpeedBatchPaths(symlinkRoot) = %v, want only batch-speed", speedPaths)
	}
}
