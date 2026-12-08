package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

type stdioDispatchFunc func(ctx context.Context, payload []byte) []byte

type stdioLoopOptions struct {
	dispatch        stdioDispatchFunc
	eofDrainTimeout time.Duration
	stderr          io.Writer
	logPrefix       string
}

type stdioLoop struct {
	opts       stdioLoopOptions
	out        io.Writer
	reqCtx     context.Context
	reqCancel  context.CancelFunc
	writeMu    sync.Mutex
	sem        chan struct{}
	writeErrCh chan error
	wg         sync.WaitGroup
}

// RunStdioDirect serves newline-delimited JSON-RPC 2.0 directly against handler
// over stdin/stdout with no HTTP hop and no mcp-endpoint.json dependency.
func RunStdioDirect(ctx context.Context, handler *Handler, in io.Reader, out io.Writer) error {
	return runStdioDirectWithTimeout(ctx, handler, in, out, defaultEOFDrainTimeout)
}

func runStdioDirectWithTimeout(
	ctx context.Context,
	handler *Handler,
	in io.Reader,
	out io.Writer,
	eofDrain time.Duration,
) error {
	if handler == nil {
		return errors.New("mcp handler is required")
	}
	return serveStdio(ctx, stdioLoopOptions{
		dispatch: func(reqCtx context.Context, payload []byte) []byte {
			reply, _, _ := handler.HandlePayload(reqCtx, payload)
			return reply
		},
		eofDrainTimeout: eofDrain,
	}, in, out)
}

func serveStdio(ctx context.Context, opts stdioLoopOptions, in io.Reader, out io.Writer) error {
	if in == nil || out == nil {
		return errors.New("stdin and stdout are required")
	}
	if opts.dispatch == nil {
		return errors.New("stdio dispatch handler is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.eofDrainTimeout <= 0 {
		opts.eofDrainTimeout = defaultEOFDrainTimeout
	}

	reqCtx, reqCancel := context.WithCancel(ctx)
	defer reqCancel()

	loop := &stdioLoop{
		opts:       opts,
		out:        out,
		reqCtx:     reqCtx,
		reqCancel:  reqCancel,
		sem:        make(chan struct{}, maxConcurrentRequests),
		writeErrCh: make(chan error, 1),
	}
	lines := startStdioReader(reqCtx, in)
	return loop.run(ctx, lines)
}

func startStdioReader(ctx context.Context, in io.Reader) <-chan readChunk {
	lines := make(chan readChunk, 1)
	go func() {
		defer close(lines)
		reader := bufio.NewReaderSize(in, 64*1024)
		for {
			line, err := readBoundedLine(reader, maxRPCBodyBytes)
			payload := trimLinePayload(line)
			if len(payload) > 0 || err != nil {
				select {
				case lines <- readChunk{payload: payload, err: err}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return lines
}

func trimLinePayload(line []byte) []byte {
	if len(line) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}
	return append([]byte(nil), trimmed...)
}

func (l *stdioLoop) run(ctx context.Context, lines <-chan readChunk) error {
	for {
		select {
		case <-ctx.Done():
			l.reqCancel()
			l.waitDone(cancelWaitTimeout)
			return nil
		case wErr := <-l.writeErrCh:
			l.reqCancel()
			l.waitDone(cancelWaitTimeout)
			return wErr
		case chunk, ok := <-lines:
			if !ok {
				l.drainAndCancel()
				return l.drainWriteErr()
			}
			if len(chunk.payload) > 0 {
				l.dispatch(chunk.payload)
			}
			if chunk.err != nil {
				return l.handleReadErr(chunk.err)
			}
		}
	}
}

func (l *stdioLoop) dispatch(payload []byte) {
	select {
	case l.sem <- struct{}{}:
	case <-l.reqCtx.Done():
		return
	}
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		defer func() { <-l.sem }()
		reply := l.opts.dispatch(l.reqCtx, payload)
		if len(reply) == 0 {
			return
		}
		l.writeLine(reply)
	}()
}

func (l *stdioLoop) writeLine(reply []byte) {
	line := make([]byte, len(reply)+1)
	copy(line, reply)
	line[len(reply)] = '\n'

	l.writeMu.Lock()
	var err error
	if l.reqCtx.Err() == nil {
		_, err = l.out.Write(line)
	}
	l.writeMu.Unlock()
	if err != nil {
		l.reportWriteErr(err)
	}
}

func (l *stdioLoop) handleReadErr(err error) error {
	if errors.Is(err, io.EOF) {
		l.drainAndCancel()
		return l.drainWriteErr()
	}
	if errors.Is(err, errStdinLineTooLarge) {
		errLine, _ := json.Marshal(rpcErrorResponse(nil, -32600, err.Error()))
		l.writeMu.Lock()
		_, _ = l.out.Write(append(errLine, '\n'))
		l.writeMu.Unlock()
	}
	l.reqCancel()
	l.waitDone(cancelWaitTimeout)
	if l.opts.stderr != nil {
		prefix := l.opts.logPrefix
		if prefix == "" {
			prefix = "mcp"
		}
		_, _ = fmt.Fprintf(l.opts.stderr, "%s: read stdin: %v\n", prefix, err)
	}
	return err
}

func (l *stdioLoop) reportWriteErr(err error) {
	select {
	case l.writeErrCh <- err:
	default:
	}
	l.reqCancel()
}

func (l *stdioLoop) drainWriteErr() error {
	select {
	case err := <-l.writeErrCh:
		return err
	default:
		return nil
	}
}

func (l *stdioLoop) waitDone(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		l.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (l *stdioLoop) drainAndCancel() {
	done := make(chan struct{})
	go func() {
		l.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-time.After(l.opts.eofDrainTimeout):
		l.reqCancel()
		select {
		case <-done:
		case <-time.After(cancelWaitTimeout):
		}
	}
}
