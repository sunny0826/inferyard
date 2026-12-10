package platforms

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

func TestLiveSamplersEnvParsers(t *testing.T) {
	// 1. Linux /proc/<pid>/environ parser.
	rawProc := []byte("PATH=/usr/bin\x00LLAMA_SERVER_SLOTS_DEBUG=1\x00EMPTY=\x00NOEQUALS\x00")
	if v, ok := parseProcEnviron(rawProc, "LLAMA_SERVER_SLOTS_DEBUG"); !ok || v != "1" {
		t.Fatalf("parseProcEnviron debug = (%q, %v), want (\"1\", true)", v, ok)
	}
	if v, ok := parseProcEnviron(rawProc, "EMPTY"); !ok || v != "" {
		t.Fatalf("parseProcEnviron empty = (%q, %v), want (\"\", true)", v, ok)
	}
	if _, ok := parseProcEnviron(rawProc, "MISSING"); ok {
		t.Fatal("parseProcEnviron expected missing key to be false")
	}

	// 2. macOS KERN_PROCARGS2 parser.
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(2))
	buf.WriteString("/usr/bin/llama-server")
	buf.Write([]byte{0, 0, 0})
	buf.WriteString("llama-server\x00--port=8080\x00")
	buf.WriteString("FOO=bar=baz\x00LLAMA_SERVER_SLOTS_DEBUG=1\x00\x00trailing=ignored\x00")
	v, ok, err := parseKernProcArgs2Env(buf.Bytes(), "LLAMA_SERVER_SLOTS_DEBUG")
	if err != nil || !ok || v != "1" {
		t.Fatalf("parseKernProcArgs2Env debug = (%q, %v, %v), want (\"1\", true, nil)", v, ok, err)
	}
	v, ok, err = parseKernProcArgs2Env(buf.Bytes(), "FOO")
	if err != nil || !ok || v != "bar=baz" {
		t.Fatalf("parseKernProcArgs2Env FOO = (%q, %v, %v), want (\"bar=baz\", true, nil)", v, ok, err)
	}
	if _, ok, err := parseKernProcArgs2Env(buf.Bytes(), "trailing"); err != nil || ok {
		t.Fatalf("parseKernProcArgs2Env should stop at NUL terminator, got ok=%v err=%v", ok, err)
	}

	// 3. Windows UTF-16LE PEB environment block parser (case-insensitive, skips =C:=...).
	block := "=C:=C:\\work\x00Path=C:\\Windows\x00llama_server_slots_debug=1\x00\x00AFTER=nope\x00"
	u16 := utf16.Encode([]rune(block))
	if v, ok := parseUTF16EnvBlock(u16, "LLAMA_SERVER_SLOTS_DEBUG"); !ok || v != "1" {
		t.Fatalf("parseUTF16EnvBlock debug = (%q, %v), want (\"1\", true)", v, ok)
	}
	if _, ok := parseUTF16EnvBlock(u16, "AFTER"); ok {
		t.Fatal("parseUTF16EnvBlock should stop at double-NUL")
	}
}

func TestLiveSamplersReadProcessEnvVarHelper(t *testing.T) {
	if os.Getenv("INFERYARD_TEST_ENV_CHILD") != "1" {
		return
	}
	time.Sleep(10 * time.Second)
}

func TestLiveSamplersReadProcessEnvVar(t *testing.T) {
	if _, _, err := ReadProcessEnvVar(0, "PATH"); err == nil {
		t.Fatal("expected error for pid=0")
	}
	if _, _, err := ReadProcessEnvVar(os.Getpid(), "BAD=KEY"); err == nil {
		t.Fatal("expected error for invalid key")
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestLiveSamplersReadProcessEnvVarHelper$")
	cmd.Env = append(os.Environ(),
		"INFERYARD_TEST_ENV_CHILD=1",
		"LLAMA_SERVER_SLOTS_DEBUG=1",
		"INFERYARD_CUSTOM_TOKEN=alpha=beta",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	var val string
	var found bool
	var readErr error
	for i := 0; i < 40; i++ {
		val, found, readErr = ReadProcessEnvVar(cmd.Process.Pid, "LLAMA_SERVER_SLOTS_DEBUG")
		if readErr == nil && found {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if readErr != nil || !found || val != "1" {
		t.Fatalf("ReadProcessEnvVar(LLAMA_SERVER_SLOTS_DEBUG) = (%q, %v, %v), want (\"1\", true, nil)", val, found, readErr)
	}
	val, found, readErr = ReadProcessEnvVar(cmd.Process.Pid, "INFERYARD_CUSTOM_TOKEN")
	if readErr != nil || !found || val != "alpha=beta" {
		t.Fatalf("ReadProcessEnvVar(INFERYARD_CUSTOM_TOKEN) = (%q, %v, %v)", val, found, readErr)
	}
	if _, found, readErr = ReadProcessEnvVar(cmd.Process.Pid, "INFERYARD_NONEXISTENT_XYZ_999"); readErr != nil || found {
		t.Fatalf("expected nonexistent key false/nil, got found=%v err=%v", found, readErr)
	}
}

func makeFakeProcRoot(t *testing.T, pid int, startTicks int64, rssKB int64, utime, stime int64, hostCPU []int64, swapIn, swapOut int64, bootID string) string {
	t.Helper()
	root := t.TempDir()
	writeFakeProcState(t, root, pid, startTicks, rssKB, utime, stime, hostCPU, swapIn, swapOut, bootID)
	return root
}

func writeFakeProcState(t *testing.T, root string, pid int, startTicks int64, rssKB int64, utime, stime int64, hostCPU []int64, swapIn, swapOut int64, bootID string) {
	t.Helper()
	mustWrite := func(rel, content string) {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	mustWrite("sys/kernel/random/boot_id", bootID+"\n")
	mustWrite("meminfo", "MemTotal:       16777216 kB\nMemAvailable:    8388608 kB\n")
	mustWrite("vmstat", fmt.Sprintf("nr_free_pages 100\npswpin %d\npswpout %d\n", swapIn, swapOut))

	cpuParts := make([]string, len(hostCPU))
	for i, v := range hostCPU {
		cpuParts[i] = strconv.FormatInt(v, 10)
	}
	mustWrite("stat", "cpu  "+strings.Join(cpuParts, " ")+" 0 0\n")

	statFields := make([]string, 22)
	for i := range statFields {
		statFields[i] = "0"
	}
	statFields[0] = "S"
	statFields[11] = strconv.FormatInt(utime, 10)
	statFields[12] = strconv.FormatInt(stime, 10)
	statFields[19] = strconv.FormatInt(startTicks, 10)
	pidDir := strconv.Itoa(pid)
	mustWrite(filepath.Join(pidDir, "stat"), fmt.Sprintf("%d (llama-server) %s\n", pid, strings.Join(statFields, " ")))
	mustWrite(filepath.Join(pidDir, "status"), fmt.Sprintf("Name:\tllama-server\nVmRSS:\t%d kB\n", rssKB))
}

func TestLiveSamplersExternalCPUAndFakeProc(t *testing.T) {
	root := makeFakeProcRoot(t, 4242, 9001, 4096, 10, 5, []int64{100, 0, 50, 800, 50, 0, 0, 0}, 3, 4, "boot-uuid-1")
	var clkVal atomic.Int64
	clkVal.Store(1_000_000)
	clk := func() int64 { return clkVal.Add(500) }

	ext := NewExternalCPUSampler(ExternalCPUSamplerOptions{
		ServerPID: 4242, ProcessStartTicks: 9001, ProcRoot: root, ClockNS: clk, TicksPerSecond: 100,
	})
	if b, ok := ext.BootID(); !ok || b != "boot-uuid-1" {
		t.Fatalf("BootID = (%q, %v)", b, ok)
	}
	if _, hasVal, err := ext.SamplePercent(); err != nil || hasVal {
		t.Fatalf("first SamplePercent should be baseline only: hasVal=%v err=%v", hasVal, err)
	}
	writeFakeProcState(t, root, 4242, 9001, 4096, 20, 10, []int64{130, 0, 60, 860, 50, 0, 0, 0}, 3, 4, "boot-uuid-1")
	pct, hasVal, err := ext.SamplePercent()
	if err != nil || !hasVal || pct < 24.99 || pct > 25.01 {
		t.Fatalf("second SamplePercent = (%v, %v, %v), want ~25.0", pct, hasVal, err)
	}

	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		selfPID := os.Getpid()
		selfTicks, err := ProcessStartTicks(selfPID)
		if err != nil {
			t.Fatalf("ProcessStartTicks(self): %v", err)
		}
		nativeExt := NewExternalCPUSampler(ExternalCPUSamplerOptions{
			ServerPID: selfPID, ProcessStartTicks: selfTicks,
		})
		row := nativeExt.Capture("formal", "req-live")
		if row["missing_reason"] != nil {
			t.Fatalf("native external CPU capture failed: %#v", row)
		}
		hostTicks, ok := row["host_ticks"].([]int64)
		wantLen := 8
		if runtime.GOOS == "darwin" {
			wantLen = 4
		}
		if !ok || len(hostTicks) != wantLen {
			t.Fatalf("native host_ticks = %#v (want len %d)", row["host_ticks"], wantLen)
		}
	}
}

func TestLiveSamplersBoundWorkersAndMemory(t *testing.T) {
	dir := t.TempDir()
	bindingPath := filepath.Join(dir, "binding.json")
	payload, _ := json.Marshal(map[string]any{
		"service": map[string]any{
			"workers": []map[string]any{
				{"pid": 100, "start_ticks": 50},
				{"pid": 200, "start_ticks": 60},
				{"pid": 200, "start_ticks": 60},
			},
		},
	})
	if err := os.WriteFile(bindingPath, payload, 0o600); err != nil {
		t.Fatalf("write binding: %v", err)
	}
	sum := sha256.Sum256(payload)
	cfg := map[string]any{
		"endpoint": map[string]any{
			"server_pid":     100,
			"binding_path":   bindingPath,
			"binding_sha256": hex.EncodeToString(sum[:]),
		},
	}
	workers, err := BoundWorkers(cfg)
	if err != nil || len(workers) != 1 || workers[0] != (BoundWorker{PID: 200, StartTicks: 60}) {
		t.Fatalf("BoundWorkers = (%#v, %v)", workers, err)
	}
	cfg["endpoint"].(map[string]any)["binding_sha256"] = strings.Repeat("0", 64)
	if _, err := BoundWorkers(cfg); err == nil {
		t.Fatal("expected error for mismatched binding sha256")
	}

	procRoot := makeFakeProcRoot(t, 100, 50, 1000, 1, 1, []int64{10, 0, 10, 80, 0, 0, 0, 0}, 0, 0, "b1")
	writeFakeProcState(t, procRoot, 200, 60, 2500, 1, 1, []int64{10, 0, 10, 80, 0, 0, 0, 0}, 0, 0, "b1")
	rss, reason := ReadRSS(100, 50, procRoot, []BoundWorker{{PID: 200, StartTicks: 60}})
	if reason != "" || rss == nil || *rss != 3500*1024 {
		t.Fatalf("ReadRSS multi-worker = (%v, %q), want (%d, \"\")", rss, reason, 3500*1024)
	}
	selfPID := os.Getpid()
	selfTicks, err := ProcessStartTicks(selfPID)
	if err != nil {
		t.Fatalf("ProcessStartTicks(self): %v", err)
	}
	selfRSS, selfReason := ReadRSS(selfPID, selfTicks, "", nil)
	if selfReason != "" || selfRSS == nil || *selfRSS <= 0 {
		t.Fatalf("live ReadRSS(self) = (%v, %q)", selfRSS, selfReason)
	}
	if _, r := ReadRSS(selfPID, selfTicks+1, "", nil); r != "source_changed" {
		t.Fatalf("mismatched start_ticks reason = %q, want source_changed", r)
	}
}
