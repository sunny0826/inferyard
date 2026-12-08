package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDownload200FallbackAndCompressedEncodingRejection(t *testing.T) {
	payload, wantSHA := makePayload(48 * 1024)
	var sendGzip atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sendGzip.Load() {
			w.Header().Set("Content-Encoding", "gzip")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "plain.bin")
	if err := os.WriteFile(dest+".part", []byte("stale-prefix"), 0o600); err != nil {
		t.Fatalf("seed part: %v", err)
	}
	res, err := Download(context.Background(), DownloadRequest{
		URL: srv.URL + "/plain", DestPath: dest, ExpectedSHA256: wantSHA,
		Resume: true, ChunkBytes: 16 * 1024, Client: srv.Client(),
	})
	if err != nil || res.UsedRange || res.Resumed || res.SHA256 != wantSHA {
		t.Fatalf("200 fallback failed: res=%+v err=%v", res, err)
	}
	if raw, err := os.ReadFile(dest); err != nil || !bytes.Equal(raw, payload) {
		t.Fatalf("200 fallback content mismatch: err=%v", err)
	}

	sendGzip.Store(true)
	_, err = Download(context.Background(), DownloadRequest{
		URL: srv.URL + "/plain", DestPath: filepath.Join(dir, "gzip.bin"), Client: srv.Client(),
	})
	if !errors.Is(err, ErrUnexpectedEncoding) {
		t.Fatalf("expected ErrUnexpectedEncoding, got %v", err)
	}
}

func TestDownload400And501RangeRejectionFallsBackToPlainGET(t *testing.T) {
	payload, wantSHA := makePayload(40 * 1024)
	for _, rejectStatus := range []int{http.StatusBadRequest, http.StatusNotImplemented} {
		t.Run(strconv.Itoa(rejectStatus), func(t *testing.T) {
			var plainHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Range") != "" {
					w.WriteHeader(rejectStatus)
					return
				}
				plainHits.Add(1)
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
			}))
			defer srv.Close()

			dest := filepath.Join(t.TempDir(), "fallback.bin")
			res, err := Download(context.Background(), DownloadRequest{
				URL: srv.URL + "/file", DestPath: dest, ExpectedSHA256: wantSHA,
				ChunkBytes: 16 * 1024, Client: srv.Client(),
			})
			if err != nil || res.UsedRange || res.SHA256 != wantSHA || plainHits.Load() != 1 {
				t.Fatalf("status %d fallback failed: res=%+v hits=%d err=%v", rejectStatus, res, plainHits.Load(), err)
			}
		})
	}
}

func TestDownloadTransient503And429ChunkRetrySucceeds(t *testing.T) {
	payload, wantSHA := makePayload(96 * 1024)
	var chunk1Fails, chunk2Fails atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start, _, ok := parseRequestRange(r.Header.Get("Range"), int64(len(payload)))
		if ok && start == 32*1024 && chunk1Fails.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if ok && start == 64*1024 && chunk2Fails.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		serveRangePayload(w, r, payload, `"etag-retry"`)
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "retry.bin")
	res, err := Download(context.Background(), DownloadRequest{
		URL: srv.URL + "/retry", DestPath: dest, ExpectedSHA256: wantSHA,
		ChunkBytes: 32 * 1024, Concurrency: 3, Client: srv.Client(),
	})
	if err != nil || !res.UsedRange || res.SHA256 != wantSHA {
		t.Fatalf("transient retry failed: res=%+v err=%v", res, err)
	}
	if chunk1Fails.Load() < 2 || chunk2Fails.Load() < 2 {
		t.Fatalf("expected retries on chunks 1 & 2, got counts %d and %d", chunk1Fails.Load(), chunk2Fails.Load())
	}
}

func TestDownloadChecksumMismatchRemovesPartFile(t *testing.T) {
	payload, _ := makePayload(32 * 1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serveRangePayload(w, r, payload, `"etag-badsha"`)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest, part := filepath.Join(dir, "bad.bin"), filepath.Join(dir, "bad.bin.part")
	_, err := Download(context.Background(), DownloadRequest{
		URL: srv.URL + "/bad", DestPath: dest, PartPath: part,
		ExpectedSHA256: strings.Repeat("0", 64), ChunkBytes: 16 * 1024, Client: srv.Client(),
	})
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
	if _, statErr := os.Stat(part); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected .part deleted on checksum mismatch, stat err=%v", statErr)
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected dest not created on checksum mismatch, stat err=%v", statErr)
	}
}

func TestDownloadRejectsUntrustedRedirectAndStripsCrossOriginAuth(t *testing.T) {
	payload, wantSHA := makePayload(32 * 1024)
	var seenAuthOnCDN atomic.Value
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuthOnCDN.Store(r.Header.Get("Authorization"))
		serveRangePayload(w, r, payload, `"etag-cdn"`)
	}))
	defer cdn.Close()

	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("evil"))
	}))
	defer evil.Close()

	var targetURL atomic.Value
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetURL.Load().(string), http.StatusFound)
	}))
	defer origin.Close()

	originParsed, _ := url.Parse(origin.URL)
	cdnParsed, _ := url.Parse(cdn.URL)
	validate := func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		if u.Host == originParsed.Host || u.Host == cdnParsed.Host {
			return nil
		}
		return fmt.Errorf("disallowed host %s", u.Host)
	}

	targetURL.Store(evil.URL + "/payload")
	_, err := Download(context.Background(), DownloadRequest{
		URL: origin.URL + "/start", DestPath: filepath.Join(t.TempDir(), "blocked.bin"),
		ValidateURL: validate, Client: origin.Client(),
	})
	if !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("expected ErrInvalidURL on untrusted redirect, got %v", err)
	}

	targetURL.Store(cdn.URL + "/payload")
	hdr := make(http.Header)
	hdr.Set("Authorization", "Bearer secret-token")
	res, err := Download(context.Background(), DownloadRequest{
		URL: origin.URL + "/start", DestPath: filepath.Join(t.TempDir(), "ok.bin"),
		ExpectedSHA256: wantSHA, ChunkBytes: 16 * 1024, Headers: hdr,
		ValidateURL: validate, Client: origin.Client(),
	})
	if err != nil || res.SHA256 != wantSHA {
		t.Fatalf("trusted redirect download failed: res=%+v err=%v", res, err)
	}
	if auth, _ := seenAuthOnCDN.Load().(string); auth != "" {
		t.Fatalf("expected Authorization stripped on cross-origin redirect, got %q", auth)
	}
}
