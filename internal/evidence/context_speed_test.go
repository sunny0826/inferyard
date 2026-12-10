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
	writeBatch := func(name, experiment string) {
		dir := filepath.Join(realDir, name)
		if err := os.MkdirAll(filepath.Join(dir, "frozen-plan"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "batch.json"), []byte(`{"schema_version":3}`), 0o600); err != nil {
			t.Fatal(err)
		}
		plan := `{"schema_version":3,"plan_sha256":"` + hash64 + `","experiment":{` + experiment + `},"trials":[{}]}`
		if err := os.WriteFile(filepath.Join(dir, "frozen-plan", "plan.json"), []byte(plan), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeBatch("batch-ordinary", `"workloads":[{}]`)
	writeBatch("batch-speed", `"profile":"context-speed.v1","workloads":[{}]`)

	symlinkRoot := filepath.Join(t.TempDir(), "results-link")
	if err := os.Symlink(realDir, symlinkRoot); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	speedPaths, err := ContextSpeedBatchPaths(symlinkRoot)
	if err != nil || len(speedPaths) != 1 || filepath.Base(speedPaths[0]) != "batch-speed" {
		t.Fatalf("ContextSpeedBatchPaths(symlinkRoot) = %v, err=%v; want only batch-speed", speedPaths, err)
	}
}
