package localnode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Client is a framed JSON-over-UDS RPC client for localnode Daemon.
type Client struct {
	conn net.Conn
	mu   sync.Mutex
	seq  atomic.Uint64
}

// Dial connects to an inferyardd socket address.
func Dial(ctx context.Context, sockPath string) (*Client, error) {
	conn, err := DialTransport(ctx, sockPath)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn}, nil
}

// Close closes the underlying transport connection immediately (triggering unexpected EOF
// disconnect semantics on the daemon if ClientDisconnect was not sent beforehand).
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// Call executes one framed RPC request/response round-trip, honoring ctx deadline/cancellation.
// On timeout or cancellation mid-flight, the underlying socket is closed so framing never desyncs.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	req, err := c.encodeRequest(method, params)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	resp, err := c.roundTrip(ctx, req)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("rpc %s: %s", method, resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}

func (c *Client) encodeRequest(method string, params any) (RPCRequest, error) {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return RPCRequest{}, err
		}
		rawParams = b
	}
	return RPCRequest{
		ID:     fmt.Sprintf("req-%d", c.seq.Add(1)),
		Method: method,
		Params: rawParams,
	}, nil
}

func (c *Client) roundTrip(ctx context.Context, req RPCRequest) (RPCResponse, error) {
	if deadline, ok := ctx.Deadline(); ok {
		if err := c.conn.SetDeadline(deadline); err != nil {
			return RPCResponse{}, err
		}
		defer func() { _ = c.conn.SetDeadline(time.Time{}) }()
	}
	stopWatch, aborted := c.watchCancel(ctx)
	ioErr := WriteFrame(c.conn, req)
	var resp RPCResponse
	if ioErr == nil {
		ioErr = ReadFrame(c.conn, &resp)
	}
	stopWatch()
	if ioErr != nil {
		return RPCResponse{}, c.handleIOFailure(ctx, aborted.Load(), ioErr)
	}
	return resp, nil
}

func (c *Client) watchCancel(ctx context.Context) (func(), *atomic.Bool) {
	aborted := &atomic.Bool{}
	if ctx.Done() == nil {
		return func() {}, aborted
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		select {
		case <-ctx.Done():
			aborted.Store(true)
			_ = c.conn.Close()
		case <-done:
		}
	}()
	return func() {
		close(done)
		wg.Wait()
	}, aborted
}

func (c *Client) handleIOFailure(ctx context.Context, aborted bool, ioErr error) error {
	var netErr net.Error
	timedOut := errors.Is(ioErr, os.ErrDeadlineExceeded) || (errors.As(ioErr, &netErr) && netErr.Timeout())
	if aborted || ctx.Err() != nil || timedOut {
		_ = c.conn.Close()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if timedOut {
			return context.DeadlineExceeded
		}
	}
	return ioErr
}

// Ping checks daemon liveness, revision, and SQLite integrity.
func (c *Client) Ping(ctx context.Context) (PingResult, error) {
	var out PingResult
	return out, c.Call(ctx, "Ping", nil, &out)
}

// Status retrieves full daemon ownership, integrity, service/job counts, and host-lock admission.
func (c *Client) Status(ctx context.Context) (StatusResult, error) {
	var out StatusResult
	return out, c.Call(ctx, "Status", nil, &out)
}

// RegisterClient associates this connection with a client ID and kind ("studio" or "cli").
func (c *Client) RegisterClient(ctx context.Context, clientID, clientKind string) (RegisterClientResult, error) {
	var out RegisterClientResult
	return out, c.Call(ctx, "RegisterClient", RegisterClientParams{
		ClientID:   clientID,
		ClientKind: clientKind,
	}, &out)
}

// StartService requests daemon-owned startup of a local service.
func (c *Client) StartService(ctx context.Context, params StartServiceParams) (ServiceRecord, error) {
	var out ServiceRecord
	return out, c.Call(ctx, "StartService", params, &out)
}

// AcquireLease attaches the registered client's lease onto a running service.
func (c *Client) AcquireLease(ctx context.Context, serviceID string) (LeaseResult, error) {
	var out LeaseResult
	return out, c.Call(ctx, "AcquireLease", LeaseParams{ServiceID: serviceID}, &out)
}

// ReleaseLease releases the registered client's lease on a running service.
func (c *Client) ReleaseLease(ctx context.Context, serviceID string) (LeaseResult, error) {
	var out LeaseResult
	return out, c.Call(ctx, "ReleaseLease", LeaseParams{ServiceID: serviceID}, &out)
}

// ListServices lists persisted and active services.
func (c *Client) ListServices(ctx context.Context) ([]ServiceRecord, error) {
	var out ListServicesResult
	err := c.Call(ctx, "ListServices", nil, &out)
	return out.Services, err
}

// StopService stops a managed service after verifying its OS process identity.
func (c *Client) StopService(ctx context.Context, serviceID string) (ServiceRecord, error) {
	var out ServiceRecord
	return out, c.Call(ctx, "StopService", StopServiceParams{ServiceID: serviceID}, &out)
}

// EnqueueJob inserts a queued job owned by the registered client (or ownerClientID).
func (c *Client) EnqueueJob(ctx context.Context, jobID, ownerClientID string) (JobRecord, error) {
	var out JobRecord
	return out, c.Call(ctx, "EnqueueJob", EnqueueJobParams{
		JobID:         jobID,
		OwnerClientID: ownerClientID,
	}, &out)
}

// CancelJob cancels a persisted job by ID.
func (c *Client) CancelJob(ctx context.Context, jobID string) (JobRecord, error) {
	var out JobRecord
	return out, c.Call(ctx, "CancelJob", CancelJobParams{JobID: jobID}, &out)
}

// ListJobs returns all persisted jobs.
func (c *Client) ListJobs(ctx context.Context) ([]JobRecord, error) {
	var out ListJobsResult
	err := c.Call(ctx, "ListJobs", nil, &out)
	return out.Jobs, err
}

// ClientDisconnect notifies the daemon of a graceful client disconnect.
func (c *Client) ClientDisconnect(ctx context.Context, clientID string, stopOwnedServices bool) (ClientDisconnectResult, error) {
	var out ClientDisconnectResult
	return out, c.Call(ctx, "ClientDisconnect", ClientDisconnectParams{
		ClientID:          clientID,
		StopOwnedServices: stopOwnedServices,
	}, &out)
}

// CheckHostLock checks whether the host measurement lock admits a new benchmark run.
func (c *Client) CheckHostLock(ctx context.Context) (HostLockCheckResult, error) {
	var out HostLockCheckResult
	return out, c.Call(ctx, "CheckHostLock", nil, &out)
}
