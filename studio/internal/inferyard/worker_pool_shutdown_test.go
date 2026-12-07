package inferyard

import (
	"bufio"
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

func TestWorkerKillAndWaitUnblocksWhenPipeStaysOpen(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdin os.Pipe: %v", err)
	}
	defer func() { _ = inR.Close(); _ = inW.Close() }()

	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout os.Pipe: %v", err)
	}
	defer func() { _ = outW.Close() }()

	w := &warmWorker{
		stdin:    inW,
		stdout:   outR,
		stopRead: make(chan struct{}),
		doneCh:   make(chan struct{}),
	}

	// Simulate a reader goroutine blocked on stdout while a leaked grandchild keeps outW open.
	go func() {
		defer close(w.doneCh)
		_, _ = bufio.NewReader(outR).ReadBytes('\n')
	}()

	start := time.Now()
	w.killAndWait()
	if elapsed := time.Since(start); elapsed > workerCloseGrace+2*time.Second {
		t.Fatalf("killAndWait stalled with leaked stdout pipe: %v", elapsed)
	}
}

func TestWorkerPoolCloseWaitsForEvictedWorkers(t *testing.T) {
	pool, cli, _ := newHelperPool(t, "normal")

	// Spawn more concurrent executions than defaultWorkerPoolMaxIdle so returnIdle evicts extras,
	// plus trigger Reset() eviction, then verify Close() drains evictWG cleanly under -race.
	var wg sync.WaitGroup
	for range defaultWorkerPoolMaxIdle + 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := pool.Exec(context.Background(), cli, "status"); err != nil {
				t.Errorf("Exec failed: %v", err)
			}
		}()
	}
	wg.Wait()
	pool.Reset()

	if _, err := pool.Exec(context.Background(), cli, "status"); err != nil {
		t.Fatalf("post-reset Exec failed: %v", err)
	}

	done := make(chan struct{})
	go func() {
		pool.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("pool.Close timed out waiting for evicted workers")
	}
}
