package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestVerifyMirrorEquivalenceHeadAndRangeFallback(t *testing.T) {
	payload, wantSHA := makePayload(64 * 1024)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Checksum-Sha256", wantSHA)
		w.Header().Set("ETag", `"`+wantSHA+`"`)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			return
		}
		serveRangePayload(w, r, payload, `"`+wantSHA+`"`)
	}))
	defer primary.Close()

	// Mirror rejects HEAD with 405 and serves 1-byte Range bytes=0-0 cleanly.
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Checksum-Sha256", wantSHA)
		serveRangePayload(w, r, payload, `"mirror-etag-ignored-when-sha-matches"`)
	}))
	defer mirror.Close()

	res, err := VerifyMirrorEquivalence(context.Background(), primary.Client(), primary.URL+"/model.gguf", mirror.URL+"/model.gguf", nil)
	if err != nil {
		t.Fatalf("VerifyMirrorEquivalence failed: %v", err)
	}
	if !res.Equivalent || res.Reason != "matched" || res.TotalBytes != int64(len(payload)) || res.ResolvedURL != mirror.URL+"/model.gguf" {
		t.Fatalf("unexpected ProbeResult: %+v", res)
	}
}

func TestVerifyMirrorEquivalenceFailClosedOnSizeMismatchAndDigestConflict(t *testing.T) {
	primaryPayload, primarySHA := makePayload(64 * 1024)
	smallerPayload, _ := makePayload(32 * 1024)
	sameLenOther, _ := makePayload(64 * 1024)
	sameLenOther[0] ^= 0xff
	otherSum := sha256.Sum256(sameLenOther)
	otherSHA := hex.EncodeToString(otherSum[:])

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Checksum-Sha256", primarySHA)
		w.Header().Set("Content-Length", strconv.Itoa(len(primaryPayload)))
		w.WriteHeader(http.StatusOK)
	}))
	defer primary.Close()

	sizeMismatchMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(smallerPayload)))
		w.WriteHeader(http.StatusOK)
	}))
	defer sizeMismatchMirror.Close()

	res, err := VerifyMirrorEquivalence(context.Background(), primary.Client(), primary.URL+"/a", sizeMismatchMirror.URL+"/b", nil)
	if err != nil {
		t.Fatalf("unexpected transport error on size mismatch: %v", err)
	}
	if res.Equivalent || res.Reason != "size_mismatch" {
		t.Fatalf("expected fail-closed size_mismatch, got %+v", res)
	}

	digestConflictMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Checksum-Sha256", otherSHA)
		w.Header().Set("Content-Length", strconv.Itoa(len(sameLenOther)))
		w.WriteHeader(http.StatusOK)
	}))
	defer digestConflictMirror.Close()

	res2, err := VerifyMirrorEquivalence(context.Background(), primary.Client(), primary.URL+"/a", digestConflictMirror.URL+"/c", nil)
	if err != nil {
		t.Fatalf("unexpected transport error on checksum mismatch: %v", err)
	}
	if res2.Equivalent || res2.Reason != "checksum_mismatch" {
		t.Fatalf("expected fail-closed checksum_mismatch, got %+v", res2)
	}

	// VerifyMirrorCandidate with ExpectedSHA256 mismatch also fails closed.
	res3, err := VerifyMirrorCandidate(
		context.Background(),
		primary.Client(),
		MirrorCandidate{URL: primary.URL + "/a"},
		MirrorCandidate{URL: digestConflictMirror.URL + "/c", ExpectedSHA256: primarySHA},
		nil,
	)
	if err != nil || res3.Equivalent || res3.Reason != "checksum_mismatch" {
		t.Fatalf("expected VerifyMirrorCandidate checksum_mismatch, got res=%+v err=%v", res3, err)
	}
}

func TestVerifyMirrorEquivalenceFailClosedOnUntrustedRedirectAndMirrorError(t *testing.T) {
	payload, _ := makePayload(16 * 1024)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
	}))
	defer primary.Close()

	untrusted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
	}))
	defer untrusted.Close()

	redirectMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, untrusted.URL+"/evil", http.StatusFound)
	}))
	defer redirectMirror.Close()

	errorMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer errorMirror.Close()

	primaryParsed, _ := url.Parse(primary.URL)
	mirrorParsed, _ := url.Parse(redirectMirror.URL)
	validate := func(raw string) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		if u.Host == primaryParsed.Host || u.Host == mirrorParsed.Host {
			return nil
		}
		return fmt.Errorf("untrusted host %s", u.Host)
	}

	res, err := VerifyMirrorEquivalence(context.Background(), primary.Client(), primary.URL+"/a", redirectMirror.URL+"/m", validate)
	if !errors.Is(err, ErrInvalidURL) || res.Equivalent || res.Reason != "untrusted_url" {
		t.Fatalf("expected fail-closed untrusted_url, got res=%+v err=%v", res, err)
	}

	res2, err2 := VerifyMirrorEquivalence(context.Background(), primary.Client(), primary.URL+"/a", errorMirror.URL+"/missing", nil)
	var httpErr *HTTPStatusError
	if !errors.As(err2, &httpErr) || httpErr.StatusCode != http.StatusNotFound || res2.Equivalent || res2.Reason != "mirror_probe_failed" {
		t.Fatalf("expected fail-closed mirror_probe_failed on 404, got res=%+v err=%v", res2, err2)
	}
}

func TestVerifyMirrorStrongETagCaseSensitiveAndDualExpectedSHA256(t *testing.T) {
	body := []byte("hello")
	sumA := sha256.Sum256([]byte("alpha"))
	sumB := sha256.Sum256([]byte("bravo"))
	shaA, shaB := hex.EncodeToString(sumA[:]), hex.EncodeToString(sumB[:])

	// 1. Strong ETag comparison must be case-sensitive per RFC 9110 ("build-A" != "build-a").
	pETag := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"build-A"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
	}))
	defer pETag.Close()
	mETag := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"build-a"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
	}))
	defer mETag.Close()

	resETag, err := VerifyMirrorEquivalence(context.Background(), pETag.Client(), pETag.URL+"/f", mETag.URL+"/f", nil)
	if err != nil || resETag.Equivalent || resETag.Reason != "etag_mismatch" {
		t.Fatalf("expected case-sensitive strong ETag mismatch, got res=%+v err=%v", resETag, err)
	}

	// 2. Conflicting ExpectedSHA256 across primary and mirror must fail closed even if mirror matches its own.
	pPlain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
	}))
	defer pPlain.Close()
	mWithB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Checksum-Sha256", shaB)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
	}))
	defer mWithB.Close()

	resConflict, err := VerifyMirrorCandidate(
		context.Background(), pPlain.Client(),
		MirrorCandidate{URL: pPlain.URL + "/f", ExpectedSHA256: shaA},
		MirrorCandidate{URL: mWithB.URL + "/f", ExpectedSHA256: shaB},
		nil,
	)
	if err != nil || resConflict.Equivalent || resConflict.Reason != "checksum_mismatch" {
		t.Fatalf("expected conflicting ExpectedSHA256 to fail closed, got res=%+v err=%v", resConflict, err)
	}

	// 3. Explicit ExpectedSHA256 when neither endpoint publishes a digest must fail closed as checksum_unverified.
	resUnverified, err := VerifyMirrorCandidate(
		context.Background(), pPlain.Client(),
		MirrorCandidate{URL: pPlain.URL + "/f", ExpectedSHA256: shaA},
		MirrorCandidate{URL: pPlain.URL + "/m"},
		nil,
	)
	if err != nil || resUnverified.Equivalent || resUnverified.Reason != "checksum_unverified" {
		t.Fatalf("expected checksum_unverified when neither endpoint publishes SHA-256, got res=%+v err=%v", resUnverified, err)
	}
}
