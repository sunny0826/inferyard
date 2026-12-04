package evidence

import (
	"os"
	"path/filepath"
	"testing"
)

func TestContextSpeedBatchPathsHandlesSymlinkedRoot(t *testing.T) {
	realDir := t.TempDir()
	batchDir := filepath.Join(realDir, "batch-ordinary")
	planDir := filepath.Join(batchDir, "frozen-plan")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(batchDir, "batch.json"), []byte(`{"schema_version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ordinaryPlan := `{"schema_version":3,"plan_sha256":"abc","experiment":{"workloads":[{}]},"trials":[{}]}`
	if err := os.WriteFile(filepath.Join(planDir, "plan.json"), []byte(ordinaryPlan), 0o600); err != nil {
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
	if len(speedPaths) != 0 {
		t.Fatalf("ordinary batch under symlinked root misclassified as context-speed: %v", speedPaths)
	}
}
