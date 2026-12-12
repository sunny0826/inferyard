package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const overheadTestCollector = "linux-resource.v2"

func (e *prismTestEnv) fakeLinuxProcRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(rel, content string) {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("sys/kernel/random/boot_id", "boot-overhead-test\n")
	write("meminfo", "MemTotal:       16777216 kB\nMemAvailable:    8388608 kB\n")
	write("vmstat", "nr_free_pages 100\npswpin 0\npswpout 0\n")
	write("stat", "cpu  100 0 50 800 50 0 0 0 0 0\n")
	fields := make([]string, 22)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = "S"
	fields[11], fields[12] = "10", "5"
	fields[19] = strconv.FormatInt(e.ticks, 10)
	pid := strconv.Itoa(e.pid)
	write(filepath.Join(pid, "stat"), fmt.Sprintf("%s (llama-server) %s\n", pid, strings.Join(fields, " ")))
	write(filepath.Join(pid, "status"), "Name:\tllama-server\nVmRSS:\t1024 kB\n")
	return root
}
