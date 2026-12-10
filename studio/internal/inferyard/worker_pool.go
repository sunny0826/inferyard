package inferyard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type WorkerPool struct {
	MaxIdle          int
	GracePeriod      time.Duration
	HandshakeTimeout time.Duration

	mu          sync.Mutex
	closed      bool
	gen         uint64
	idle        []*warmWorker
	active      map[*warmWorker]struct{}
	unsupported map[workerBinKey]bool
	prewarming  map[workerBinKey]bool
	lifecycle  context.Context
	cancelLife context.CancelFunc
	prewarmWG  sync.WaitGroup
	evictWG    sync.WaitGroup
	nextID     atomic.Uint64
}

func NewWorkerPool() *WorkerPool {
	ctx, cancel := context.WithCancel(context.Background())
	return &WorkerPool{
		MaxIdle:          defaultWorkerPoolMaxIdle,
		HandshakeTimeout: defaultHandshakeTimeout,
		active:           map[*warmWorker]struct{}{},
		unsupported:      map[workerBinKey]bool{},
		prewarming:       map[workerBinKey]bool{},
		lifecycle:        ctx,
		cancelLife:       cancel,
	}
}

func (p *WorkerPool) maxIdle() int {
	if p.MaxIdle > 0 {
		return p.MaxIdle
	}
	return defaultWorkerPoolMaxIdle
}

func (p *WorkerPool) handshakeTimeout() time.Duration {
	if p.HandshakeTimeout > 0 {
		return p.HandshakeTimeout
	}
	return defaultHandshakeTimeout
}

func (p *WorkerPool) Exec(ctx context.Context, path string, args ...string) (Execution, error) {
	return p.run(ctx, path, "", nil, args...)
}

func (p *WorkerPool) ExecStream(ctx context.Context, onStderrLine func(string), path string, args ...string) (Execution, error) {
	return p.run(ctx, path, "", onStderrLine, args...)
}

func (p *WorkerPool) Prewarm(path string) {
	if p == nil {
		return
	}
	key, ok := resolveWorkerBinKey(path)
	if !ok {
		return
	}
	p.mu.Lock()
	if p.closed || p.unsupported[key] || p.prewarming[key] {
		p.mu.Unlock()
		return
	}
	for _, w := range p.idle {
		if w.key == key {
			p.mu.Unlock()
			return
		}
	}
	p.prewarming[key] = true
	gen := p.gen
	lifeCtx := p.lifecycle
	p.prewarmWG.Add(1)
	p.mu.Unlock()

	go func() {
		defer p.prewarmWG.Done()
		defer func() {
			p.mu.Lock()
			if p.gen == gen {
				delete(p.prewarming, key)
			}
			p.mu.Unlock()
		}()
		w, supported, err := p.spawnWorker(lifeCtx, key, gen)
		if err != nil {
			if !supported && lifeCtx.Err() == nil {
				p.markUnsupported(key, gen)
			}
			return
		}
		p.returnIdle(w)
	}()
}

func (p *WorkerPool) Reset() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.gen++
	oldCancel := p.cancelLife
	p.lifecycle, p.cancelLife = context.WithCancel(context.Background())
	evicted := p.idle
	p.idle = nil
	clear(p.unsupported)
	clear(p.prewarming)
	p.evictWG.Add(len(evicted))
	p.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	for _, w := range evicted {
		go func(worker *warmWorker) {
			defer p.evictWG.Done()
			worker.closeGracefully()
		}(w)
	}
}

func (p *WorkerPool) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		p.prewarmWG.Wait()
		p.evictWG.Wait()
		return
	}
	p.closed = true
	p.gen++
	cancelLife := p.cancelLife
	evicted := p.idle
	p.idle = nil
	active := make([]*warmWorker, 0, len(p.active))
	for w := range p.active {
		active = append(active, w)
	}
	p.active = map[*warmWorker]struct{}{}
	p.mu.Unlock()

	if cancelLife != nil {
		cancelLife()
	}
	var wg sync.WaitGroup
	for _, w := range evicted {
		wg.Add(1)
		go func(worker *warmWorker) {
			defer wg.Done()
			worker.closeGracefully()
		}(w)
	}
	for _, w := range active {
		wg.Add(1)
		go func(worker *warmWorker) {
			defer wg.Done()
			worker.killAndWait()
		}(w)
	}
	wg.Wait()
	p.prewarmWG.Wait()
	p.evictWG.Wait()
}

func (p *WorkerPool) fallback(ctx context.Context, path, dir string, onStderrLine func(string), args ...string) (Execution, error) {
	return (Client{Path: path, Dir: dir, GracePeriod: p.GracePeriod}).run(ctx, onStderrLine, args...)
}

func (p *WorkerPool) markUnsupported(key workerBinKey, gen uint64) {
	p.mu.Lock()
	if !p.closed && p.gen == gen {
		p.unsupported[key] = true
	}
	p.mu.Unlock()
}

func (p *WorkerPool) checkoutIdle(key workerBinKey) (*warmWorker, uint64, bool, bool) {
	p.mu.Lock()
	var stale []*warmWorker
	if p.closed {
		p.mu.Unlock()
		return nil, 0, false, true
	}
	gen := p.gen
	if p.unsupported[key] {
		p.mu.Unlock()
		return nil, gen, true, false
	}
	kept := p.idle[:0]
	for _, w := range p.idle {
		if w.key != key {
			stale = append(stale, w)
			continue
		}
		select {
		case <-w.doneCh:
			stale = append(stale, w)
			continue
		default:
		}
		kept = append(kept, w)
	}
	var chosen *warmWorker
	if n := len(kept); n > 0 {
		chosen = kept[n-1]
		kept[n-1] = nil
		kept = kept[:n-1]
	}
	p.idle = kept
	if chosen != nil {
		p.active[chosen] = struct{}{}
	}
	p.evictWG.Add(len(stale))
	p.mu.Unlock()

	for _, w := range stale {
		go func(worker *warmWorker) {
			defer p.evictWG.Done()
			worker.closeGracefully()
		}(w)
	}
	return chosen, gen, false, false
}

func (p *WorkerPool) registerActive(w *warmWorker) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.active[w] = struct{}{}
	return true
}

func (p *WorkerPool) unregisterActive(w *warmWorker) {
	p.mu.Lock()
	delete(p.active, w)
	p.mu.Unlock()
}

func (p *WorkerPool) returnIdle(w *warmWorker) {
	p.mu.Lock()
	delete(p.active, w)
	if p.closed {
		p.mu.Unlock()
		w.closeGracefully()
		return
	}
	if w.gen != p.gen || p.unsupported[w.key] || len(p.idle) >= p.maxIdle() {
		p.evictWG.Add(1)
		p.mu.Unlock()
		go func() {
			defer p.evictWG.Done()
			w.closeGracefully()
		}()
		return
	}
	select {
	case <-w.doneCh:
		p.mu.Unlock()
		w.closeGracefully()
		return
	default:
	}
	p.idle = append(p.idle, w)
	p.mu.Unlock()
}

func (p *WorkerPool) run(ctx context.Context, path, dir string, onStderrLine func(string), args ...string) (Execution, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Execution{ExitCode: -1, Status: Cancelled}, err
	}
	if p == nil {
		return (Client{Path: path, Dir: dir}).run(ctx, onStderrLine, args...)
	}
	key, ok := resolveWorkerBinKey(path)
	if !ok {
		return p.fallback(ctx, path, dir, onStderrLine, args...)
	}

	for attempt := range 2 {
		w, gen, unsupported, closed := p.checkoutIdle(key)
		if closed || unsupported {
			return p.fallback(ctx, key.path, dir, onStderrLine, args...)
		}
		fromIdle := w != nil
		if w == nil {
			var supported bool
			var spawnErr error
			w, supported, spawnErr = p.spawnWorker(ctx, key, gen)
			if spawnErr != nil {
				if ctx.Err() != nil {
					return Execution{ExitCode: -1, Status: Cancelled}, ctx.Err()
				}
				if !supported {
					p.markUnsupported(key, gen)
				}
				return p.fallback(ctx, key.path, dir, onStderrLine, args...)
			}
			if !p.registerActive(w) {
				w.killAndWait()
				return p.fallback(ctx, key.path, dir, onStderrLine, args...)
			}
		}

		out, retryIdle, err := p.execOnWorker(ctx, w, fromIdle, dir, onStderrLine, args)
		if retryIdle && attempt == 0 && ctx.Err() == nil {
			continue
		}
		return out, err
	}
	return p.fallback(ctx, key.path, dir, onStderrLine, args...)
}

func workerRequestEnv(ctx context.Context) map[string]string {
	envSlice := os.Environ()
	if extra := PrependedPaths(ctx); len(extra) > 0 {
		envSlice = MergePrependedPath(envSlice, extra)
	}
	if ctxEnv := EnvOverrides(ctx); len(ctxEnv) > 0 {
		envSlice = MergeEnvOverrides(envSlice, ctxEnv)
	}
	return environToMap(envSlice)
}

func (p *WorkerPool) finishClosedWorker(w *warmWorker, fromIdle, sawFrame bool, cancelErr, ctxErr error) (Execution, bool, error) {
	out := Execution{ExitCode: -1, Status: Unknown}
	p.unregisterActive(w)
	w.killAndWait()
	if cancelErr != nil {
		out.Status = Cancelled
		return out, false, cancelErr
	}
	if fromIdle && !sawFrame && ctxErr == nil {
		return out, true, errors.New("idle worker closed unexpectedly")
	}
	return out, false, errors.New("worker closed before completion frame")
}

func handleWorkerStderrFrame(line string, streamedStderr *bytes.Buffer, onStderrLine func(string), onEvent func(LiveEvent)) {
	if isControl, ev, valid := parseStderrControlLine([]byte(line)); isControl {
		if valid && onEvent != nil {
			onEvent(ev)
		}
		return
	}
	clean := strings.TrimRight(line, "\r\n")
	streamedStderr.WriteString(clean)
	streamedStderr.WriteByte('\n')
	if onStderrLine != nil {
		onStderrLine(clean)
	}
}

func handleWorkerFrame(frame workerFrame, streamedStderr *bytes.Buffer, onStderrLine func(string), onEvent func(LiveEvent)) (Execution, bool) {
	switch frame.Type {
	case "stderr":
		handleWorkerStderrFrame(frame.Line, streamedStderr, onStderrLine, onEvent)
		return Execution{}, false
	case "event":
		if onEvent != nil && len(frame.Event) > 0 {
			var ev LiveEvent
			if json.Unmarshal(frame.Event, &ev) == nil && ev.Kind != "" {
				onEvent(ev)
			}
		}
		return Execution{}, false
	case "done":
		out := Execution{Stdout: []byte(frame.Stdout), ExitCode: frame.ExitCode, Status: MapExitCode(frame.ExitCode)}
		if frame.Stderr != "" || streamedStderr.Len() == 0 {
			out.Stderr = stripStderrControlBytes([]byte(frame.Stderr))
		} else {
			out.Stderr = stripStderrControlBytes(streamedStderr.Bytes())
		}
		return out, true
	default:
		return Execution{}, false
	}
}

func (p *WorkerPool) execOnWorker(ctx context.Context, w *warmWorker, fromIdle bool, dir string, onStderrLine func(string), args []string) (Execution, bool, error) {
	out := Execution{ExitCode: -1, Status: Unknown}
	onEvent := EventHandlerFrom(ctx)
	reqID := p.nextID.Add(1)
	req := workerExecReq{
		ID: reqID, Op: "exec", Argv: append([]string(nil), args...),
		Cwd: dir, Env: workerRequestEnv(ctx), StreamEvents: onEvent != nil,
	}
	if err := w.writeLine(req); err != nil {
		p.unregisterActive(w)
		w.killAndWait()
		return out, fromIdle && ctx.Err() == nil, err
	}

	var streamedStderr bytes.Buffer
	var cancelErr error
	var graceCh <-chan time.Time
	var graceTimer *time.Timer
	defer func() {
		if graceTimer != nil {
			graceTimer.Stop()
		}
	}()
	sawFrame, ctxDone := false, ctx.Done()

	for {
		select {
		case line, ok := <-w.lines:
			if !ok {
				return p.finishClosedWorker(w, fromIdle, sawFrame, cancelErr, ctx.Err())
			}
			var frame workerFrame
			if json.Unmarshal(bytes.TrimSpace(line), &frame) != nil || frame.ID != reqID {
				continue
			}
			sawFrame = true
			if doneOut, done := handleWorkerFrame(frame, &streamedStderr, onStderrLine, onEvent); done {
				p.returnIdle(w)
				if cancelErr != nil {
					doneOut.Status = Cancelled
					return doneOut, false, cancelErr
				}
				return doneOut, false, nil
			}
		case <-ctxDone:
			ctxDone, cancelErr = nil, ctx.Err()
			_ = w.writeLine(workerCancelReq{ID: reqID, Op: "cancel"})
			graceTimer = time.NewTimer(effectiveDrainGrace(ctx, p.GracePeriod))
			graceCh = graceTimer.C
		case <-graceCh:
			p.unregisterActive(w)
			w.killAndWait()
			out.Status = Cancelled
			return out, false, cancelErr
		}
	}
}
