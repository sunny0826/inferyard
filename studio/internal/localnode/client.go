package localnode

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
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

// Call executes one framed RPC request/response round-trip.
func (c *Client) Call(method string, params any, out any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	req := RPCRequest{
		ID:     fmt.Sprintf("req-%d", c.seq.Add(1)),
		Method: method,
		Params: rawParams,
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if err := WriteFrame(c.conn, req); err != nil {
		return err
	}
	var resp RPCResponse
	if err := ReadFrame(c.conn, &resp); err != nil {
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

// Ping checks daemon liveness and SQLite integrity.
func (c *Client) Ping() (PingResult, error) {
	var out PingResult
	return out, c.Call("Ping", nil, &out)
}

// Status retrieves full daemon ownership, integrity, service/job counts, and host-lock admission.
func (c *Client) Status() (StatusResult, error) {
	var out StatusResult
	return out, c.Call("Status", nil, &out)
}

// RegisterClient associates this connection with a client ID and kind ("studio" or "cli").
func (c *Client) RegisterClient(clientID, clientKind string) (RegisterClientResult, error) {
	var out RegisterClientResult
	return out, c.Call("RegisterClient", RegisterClientParams{
		ClientID:   clientID,
		ClientKind: clientKind,
	}, &out)
}

// StartService requests daemon-owned startup of a local service.
func (c *Client) StartService(params StartServiceParams) (ServiceRecord, error) {
	var out ServiceRecord
	return out, c.Call("StartService", params, &out)
}

// AcquireLease attaches the registered client's lease onto a running service.
func (c *Client) AcquireLease(serviceID string) (LeaseResult, error) {
	var out LeaseResult
	return out, c.Call("AcquireLease", LeaseParams{ServiceID: serviceID}, &out)
}

// ReleaseLease releases the registered client's lease on a running service.
func (c *Client) ReleaseLease(serviceID string) (LeaseResult, error) {
	var out LeaseResult
	return out, c.Call("ReleaseLease", LeaseParams{ServiceID: serviceID}, &out)
}

// ListServices lists persisted and active services.
func (c *Client) ListServices() ([]ServiceRecord, error) {
	var out ListServicesResult
	err := c.Call("ListServices", nil, &out)
	return out.Services, err
}

// StopService stops a managed service after verifying its OS process identity.
func (c *Client) StopService(serviceID string) (ServiceRecord, error) {
	var out ServiceRecord
	return out, c.Call("StopService", StopServiceParams{ServiceID: serviceID}, &out)
}

// EnqueueJob inserts a queued job owned by the registered client (or ownerClientID).
func (c *Client) EnqueueJob(jobID, ownerClientID string) (JobRecord, error) {
	var out JobRecord
	return out, c.Call("EnqueueJob", EnqueueJobParams{
		JobID:         jobID,
		OwnerClientID: ownerClientID,
	}, &out)
}

// CancelJob cancels a persisted job by ID.
func (c *Client) CancelJob(jobID string) (JobRecord, error) {
	var out JobRecord
	return out, c.Call("CancelJob", CancelJobParams{JobID: jobID}, &out)
}

// ListJobs returns all persisted jobs.
func (c *Client) ListJobs() ([]JobRecord, error) {
	var out ListJobsResult
	err := c.Call("ListJobs", nil, &out)
	return out.Jobs, err
}

// ClientDisconnect notifies the daemon of a graceful client disconnect.
func (c *Client) ClientDisconnect(clientID string, stopOwnedServices bool) (ClientDisconnectResult, error) {
	var out ClientDisconnectResult
	return out, c.Call("ClientDisconnect", ClientDisconnectParams{
		ClientID:          clientID,
		StopOwnedServices: stopOwnedServices,
	}, &out)
}

// CheckHostLock checks whether the host measurement lock admits a new benchmark run.
func (c *Client) CheckHostLock() (HostLockCheckResult, error) {
	var out HostLockCheckResult
	return out, c.Call("CheckHostLock", nil, &out)
}
