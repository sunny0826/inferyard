package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func makePayload(size int) ([]byte, string) {
	buf := make([]byte, size)
	for i := range buf {
		buf[i] = byte((i*31 + 17) & 0xff)
	}
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:])
}

func parseRequestRange(h string, total int64) (start, end int64, ok bool) {
	if !strings.HasPrefix(h, "bytes=") {
		return 0, 0, false
	}
	parts := strings.SplitN(strings.TrimPrefix(h, "bytes="), "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	s, err1 := strconv.ParseInt(parts[0], 10, 64)
	if err1 != nil || s < 0 {
		return 0, 0, false
	}
	if parts[1] == "" {
		return s, total - 1, true
	}
	e, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err2 != nil || e < s {
		return 0, 0, false
	}
	if e >= total {
		e = total - 1
	}
	return s, e, true
}

func serveRangePayload(w http.ResponseWriter, r *http.Request, data []byte, etag string) {
	total := int64(len(data))
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	rangeHdr := r.Header.Get("Range")
	if rangeHdr == "" {
		w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	start, end, ok := parseRequestRange(rangeHdr, total)
	if !ok || start >= total {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	slice := data[start : end+1]
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(slice)), 10))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(slice)
}

func TestDownload206ParallelChunksAndSHA256Pass(t *testing.T) {
	payload, wantSHA := makePayload(256 * 1024)
	var rangeCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			rangeCalls.Add(1)
		}
		serveRangePayload(w, r, payload, `"etag-v1"`)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "model.bin")
	var progressMu sync.Mutex
	var lastProgress Progress
	var progressCount int
	res, err := Download(context.Background(), DownloadRequest{
		URL:            srv.URL + "/file",
		DestPath:       dest,
		ExpectedSHA256: strings.ToUpper(wantSHA),
		ExpectedSize:   int64(len(payload)),
		ChunkBytes:     32 * 1024,
		Concurrency:    4,
		Client:         srv.Client(),
		OnProgress: func(p Progress) {
			progressMu.Lock()
			if p.Downloaded < lastProgress.Downloaded {
				t.Errorf("non-monotonic progress: %d < %d", p.Downloaded, lastProgress.Downloaded)
			}
			lastProgress = p
			progressCount++
			progressMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if !res.UsedRange || res.Resumed || res.TotalBytes != int64(len(payload)) || res.SHA256 != wantSHA {
		t.Fatalf("unexpected DownloadResult: %+v", res)
	}
	if got := rangeCalls.Load(); got != 8 {
		t.Fatalf("expected 8 range chunk requests, got %d", got)
	}
	raw, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("dest content mismatch (err=%v, len=%d)", err, len(raw))
	}
	if _, err := os.Stat(dest + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .part removed, stat err=%v", err)
	}
	progressMu.Lock()
	defer progressMu.Unlock()
	if progressCount == 0 || lastProgress.Downloaded != int64(len(payload)) || lastProgress.Total != int64(len(payload)) {
		t.Fatalf("unexpected final progress: count=%d last=%+v", progressCount, lastProgress)
	}
}

func TestDownloadResumePreservesPrefixAndNeverRefetches(t *testing.T) {
	payload, wantSHA := makePayload(160 * 1024)
	resumeOffset := int64(64 * 1024)

	var mu sync.Mutex
	var requestedStarts []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, _, ok := parseRequestRange(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			t.Errorf("expected Range header, got %q", r.Header.Get("Range"))
		}
		mu.Lock()
		requestedStarts = append(requestedStarts, start)
		mu.Unlock()
		serveRangePayload(w, r, payload, `"etag-resume"`)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "weights.gguf")
	part := dest + ".part"
	if err := os.WriteFile(part, payload[:resumeOffset], 0o600); err != nil {
		t.Fatalf("write part: %v", err)
	}

	res, err := Download(context.Background(), DownloadRequest{
		URL:            srv.URL + "/weights.gguf",
		DestPath:       dest,
		PartPath:       part,
		ExpectedSHA256: wantSHA,
		ChunkBytes:     32 * 1024,
		Concurrency:    3,
		Resume:         true,
		Client:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("resume Download failed: %v", err)
	}
	if !res.Resumed || !res.UsedRange || res.SHA256 != wantSHA {
		t.Fatalf("unexpected resume result: %+v", res)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requestedStarts) == 0 {
		t.Fatal("expected at least one range request")
	}
	for _, start := range requestedStarts {
		if start < resumeOffset {
			t.Fatalf("re-fetched already downloaded byte offset %d < %d", start, resumeOffset)
		}
	}
	raw, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("resumed file content mismatch: err=%v len=%d", err, len(raw))
	}
}

func TestDownloadMidTransferCutTruncatesHolesAndResumesCleanly(t *testing.T) {
	payload, wantSHA := makePayload(128 * 1024)
	var failChunk2 atomic.Bool
	failChunk2.Store(true)
	var minResumeStart atomic.Int64
	minResumeStart.Store(1 << 30)
	var secondPhase atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, _, ok := parseRequestRange(r.Header.Get("Range"), int64(len(payload)))
		if ok && secondPhase.Load() {
			for {
				cur := minResumeStart.Load()
				if start >= cur || minResumeStart.CompareAndSwap(cur, start) {
					break
				}
			}
		}
		if failChunk2.Load() && start == 64*1024 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		serveRangePayload(w, r, payload, `"etag-cut"`)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "cut.bin")
	part := dest + ".part"

	_, err := Download(context.Background(), DownloadRequest{
		URL:         srv.URL + "/cut.bin",
		DestPath:    dest,
		PartPath:    part,
		ChunkBytes:  32 * 1024,
		Concurrency: 4,
		Resume:      true,
		Client:      srv.Client(),
	})
	if err == nil {
		t.Fatal("expected first download to fail on forbidden chunk 2")
	}
	st, statErr := os.Stat(part)
	if statErr != nil || st.Size() > 64*1024 {
		t.Fatalf("expected hole-free .part <= 64KiB, got size=%d err=%v", st.Size(), statErr)
	}
	if st.Size() == 0 {
		t.Fatal("expected partial progress preserved in .part")
	}
	savedSize := st.Size()

	failChunk2.Store(false)
	secondPhase.Store(true)
	res, err := Download(context.Background(), DownloadRequest{
		URL:            srv.URL + "/cut.bin",
		DestPath:       dest,
		PartPath:       part,
		ExpectedSHA256: wantSHA,
		ChunkBytes:     32 * 1024,
		Concurrency:    4,
		Resume:         true,
		Client:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("second resume Download failed: %v", err)
	}
	if !res.Resumed || res.SHA256 != wantSHA {
		t.Fatalf("unexpected resumed result: %+v", res)
	}
	if got := minResumeStart.Load(); got < savedSize {
		t.Fatalf("resume re-fetched below saved offset: start=%d < saved=%d", got, savedSize)
	}
}

func TestDownload416AlreadyCompleteAndOversizedRecovery(t *testing.T) {
	payload, wantSHA := makePayload(64 * 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRangePayload(w, r, payload, `"etag-416"`)
	}))
	defer srv.Close()

	dir1 := t.TempDir()
	dest1, part1 := filepath.Join(dir1, "done.bin"), filepath.Join(dir1, "done.bin.part")
	if err := os.WriteFile(part1, payload, 0o600); err != nil {
		t.Fatalf("write complete part: %v", err)
	}
	res, err := Download(context.Background(), DownloadRequest{
		URL: srv.URL + "/done", DestPath: dest1, PartPath: part1,
		ExpectedSHA256: wantSHA, Resume: true, ChunkBytes: 16 * 1024, Client: srv.Client(),
	})
	if err != nil || !res.Resumed || !res.UsedRange || res.SHA256 != wantSHA {
		t.Fatalf("416 complete promote failed: res=%+v err=%v", res, err)
	}
	if raw, err := os.ReadFile(dest1); err != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("promoted 416 file mismatch: err=%v", err)
	}

	dir2 := t.TempDir()
	dest2, part2 := filepath.Join(dir2, "oversized.bin"), filepath.Join(dir2, "oversized.bin.part")
	oversized := append(append([]byte(nil), payload...), []byte("extra-corrupt-tail-bytes")...)
	if err := os.WriteFile(part2, oversized, 0o600); err != nil {
		t.Fatalf("write oversized part: %v", err)
	}
	res2, err := Download(context.Background(), DownloadRequest{
		URL: srv.URL + "/oversized", DestPath: dest2, PartPath: part2,
		ExpectedSHA256: wantSHA, Resume: true, ChunkBytes: 16 * 1024, Client: srv.Client(),
	})
	if err != nil || res2.TotalBytes != int64(len(payload)) || res2.SHA256 != wantSHA {
		t.Fatalf("416 oversized recovery failed: res=%+v err=%v", res2, err)
	}
	if raw, err := os.ReadFile(dest2); err != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("recovered file mismatch: err=%v", err)
	}
}
