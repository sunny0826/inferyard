package engines

import (
	"context"
	"path/filepath"
	"testing"
)

func TestCollectExtraPathsMatchWindowsLlamaServerExe(t *testing.T) {
	tmp := t.TempDir()
	exe := writeTestFile(t, filepath.Join(tmp, "llama", "bin", "llama-server.exe"), []byte("MZ"), 0o755)
	want, ok := safeResolve(exe)
	if !ok {
		t.Fatalf("resolve %s", exe)
	}

	var llama, omlx []string
	var venvs []venvTarget
	collectExtraFile(exe, &llama, &omlx, &venvs)
	if len(llama) != 1 || llama[0] != want {
		t.Fatalf("collectExtraFile(llama-server.exe) = %v, want [%s]", llama, want)
	}

	llama = nil
	collectExtraDir(context.Background(), filepath.Join(tmp, "llama"), &llama, &omlx, &venvs)
	if len(llama) != 1 || filepath.Base(llama[0]) != "llama-server.exe" {
		t.Fatalf("collectExtraDir found %v, want bin/llama-server.exe", llama)
	}
}
