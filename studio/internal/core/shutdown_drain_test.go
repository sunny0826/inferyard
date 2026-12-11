package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestShutdownWaitsForInFlightTrackedCommandBeforeReturning(t *testing.T) {
	dir := t.TempDir()
	transcriptDir := filepath.Join(dir, "transcript")
	must(t, os.MkdirAll(transcriptDir, 0o700))

	entered := make(chan struct{}, 1)
	var finished atomic.Bool
	var lateCalls atomic.Int32
	s, err := New(context.Background(), Options{SettingsPath: filepath.Join(dir, "settings.json")})
	must(t, err)

	cmdFn := func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		if finished.Load() {
			lateCalls.Add(1)
			return nil, nil
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		time.Sleep(40 * time.Millisecond)
		mustWriteFile(t, filepath.Join(transcriptDir, "0001.stdout"), []byte("ok"), 0o600)
		finished.Store(true)
		return nil, ctx.Err()
	}

	go func() { _, _ = s.runTrackedCommandOutput(s.ctx, cmdFn, "uv", "--version") }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight tracked command did not start")
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, s.Shutdown(shutCtx))

	if !finished.Load() {
		t.Fatal("Shutdown returned while in-flight command was still writing transcript files")
	}
	must(t, os.RemoveAll(transcriptDir))
	if _, execErr := s.runTrackedCommandOutput(context.Background(), cmdFn, "uv", "--version"); !errors.Is(execErr, context.Canceled) {
		t.Fatalf("expected context.Canceled after shutdown, got %v", execErr)
	}
	if lateCalls.Load() != 0 {
		t.Fatalf("tracked command must not be invoked after shutdown, got %d calls", lateCalls.Load())
	}
}

func TestShutdownAllowsBoundedPostCancelQueueDrainCommand(t *testing.T) {
	dir := t.TempDir()
	startedRun := make(chan struct{}, 1)
	readSucceeded := make(chan bool, 1)
	s, err := New(context.Background(), Options{SettingsPath: filepath.Join(dir, "settings.json")})
	must(t, err)

	cmdFn := func(ctx context.Context, _ string, args ...string) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(args) > 0 && args[0] == "drain-check" {
			return []byte(`{"ok":true}`), nil
		}
		return nil, ctx.Err()
	}

	s.speedPreparing.Add(1)
	go func() {
		defer s.speedPreparing.Done()
		startedRun <- struct{}{}
		<-s.ctx.Done()
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
		defer cancel()
		out, execErr := s.runTrackedCommandOutput(readCtx, cmdFn, "uv", "drain-check")
		readSucceeded <- (execErr == nil && len(out) > 0)
	}()
	<-startedRun

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	must(t, s.Shutdown(shutCtx))

	if !<-readSucceeded {
		t.Fatal("bounded post-cancel drain command must succeed before queueDone/execClosed")
	}
}
