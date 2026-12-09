package remotenode

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"inferyard/studio/internal/core/proctree"
	"inferyard/studio/internal/remote"
)

const (
	// DefaultProbeTimeout bounds how long a migration candidate waits for Hub commit.
	DefaultProbeTimeout = 30 * time.Second

	defaultInitialBackoff = time.Second
	defaultMaxBackoff     = 30 * time.Second
	defaultReadTimeout    = 90 * time.Second
	defaultWriteTimeout   = 15 * time.Second
	defaultCLIVersion     = "dev"
)

// AgentOptions configures a Go Control v2 remote node agent.
type AgentOptions struct {
	StateDir          string
	MigrationID       string
	ProbeTimeout      time.Duration
	CLIVersion        string
	HubAddrs          []string
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	TunnelDialTimeout time.Duration
	Ops               proctree.Ops
	PythonExecutable  string
	CustomRPCHandler  RPCHandlerFunc
	OnConnected       func(hubAddr string)
	OnCommitted       func(migrationID string)
	UpgradeFetcher          func(ctx context.Context, rawURL, proxy string) ([]byte, error)
	UpgradeSkipUV           bool
	AutostartHandoffRunner  func(ctx context.Context, argv []string) error
	AutostartRefreshManager *AutostartManager
}

// Agent connects to an InferYard Hub over TLS 1.3 Control v2, adopts live
// standalone service receipts without restarting them, serves RPCs, and dials
// on-demand Tunnel v1 streams.
type Agent struct {
	opts               AgentOptions
	creds              *Credentials
	hubAddrs           []string
	receipts           *ReceiptStore
	services           *ServiceManager
	jobs               *JobManager
	tunnels            *tunnelTracker
	downloads          *DownloadManager
	rootsMu            sync.Mutex
	workspaceMu        sync.Mutex
	eventCh            chan remote.ControlV2Frame
	superseded         atomic.Bool
	jobsReconciled     atomic.Bool
	upgradeMu          sync.Mutex
	upgrading          bool
	jobsPreparing      int
	downloadsPreparing int
	pendingHandoff     *pendingAutostartHandoff
	upgradedPID        atomic.Int64
	upgradedStartTicks atomic.Int64
	migrationID        string
}

// NewAgent loads credentials from opts.StateDir (or INFERYARD_NODE_STATE_DIR / ~/.inferyard/node)
// and initializes the standalone service receipt store without touching running services.
func NewAgent(opts AgentOptions) (*Agent, error) {
	creds, err := LoadCredentials(opts.StateDir)
	if err != nil {
		return nil, err
	}
	hubAddrs := creds.Config.HubAddrs
	if len(opts.HubAddrs) > 0 {
		normalized, err := normalizeHubAddrs(opts.HubAddrs)
		if err != nil {
			return nil, err
		}
		hubAddrs = normalized
	}
	migID := strings.TrimSpace(opts.MigrationID)
	if migID != "" && !validServiceID(migID) {
		return nil, fmt.Errorf("invalid migration_id %q", migID)
	}
	receipts := NewReceiptStore(ReceiptStoreOptions{
		StateDir:     creds.StateDir,
		AllowedPorts: creds.Config.AllowedTunnelPorts,
		Ops:          opts.Ops,
	})
	agent := &Agent{
		opts:        opts,
		creds:       creds,
		hubAddrs:    hubAddrs,
		receipts:    receipts,
		tunnels:     newTunnelTracker(receipts, creds.TLSConfig, opts.TunnelDialTimeout),
		eventCh:     make(chan remote.ControlV2Frame, 256),
		migrationID: migID,
	}
	agent.services = newServiceManager(creds.StateDir, receipts, agent.enqueueEvent, agent.pythonOpts)
	agent.jobs = newJobManager(creds.StateDir, agent.enqueueEvent, agent.pythonOpts)
	agent.downloads = newDownloadManager(creds.StateDir, receipts, agent.hasActiveJobs, agent.enqueueEvent, agent.pythonOpts, &agent.workspaceMu)
	return agent, nil
}

// NodeID returns the node identifier loaded from agent_config.json.
func (a *Agent) NodeID() string { return a.creds.Config.NodeID }

// StateDir returns the resolved state directory used by the agent.
func (a *Agent) StateDir() string { return a.creds.StateDir }

// AdoptedServices returns currently verified-alive standalone services.
func (a *Agent) AdoptedServices() []remote.AdoptedServiceInfo { return a.receipts.AdoptedServices() }

// ListServices returns discovered standalone service records with live status.
func (a *Agent) ListServices() []ServiceRecord { return a.services.List() }

// StopService stops a verified-alive standalone service (fail-closed on identity mismatch).
func (a *Agent) StopService(ctx context.Context, serviceID string, timeout time.Duration) (ServiceRecord, error) {
	return a.services.Stop(ctx, serviceID, timeout)
}

// AllowsTunnelPort reports whether a reverse tunnel to port is permitted.
func (a *Agent) AllowsTunnelPort(port int, serviceID string) bool {
	return a.receipts.AllowsTunnelPort(port, serviceID)
}

// Run executes the agent lifecycle until ctx is cancelled or a candidate
// migration fails/aborts/times out. Standalone services are never killed on exit.
func (a *Agent) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	a.superseded.Store(false)
	defer func() {
		if a.downloads != nil {
			a.downloads.Close()
		}
		if a.jobs != nil {
			a.jobs.Close()
		}
		if a.services != nil {
			a.services.Close()
		}
	}()
	defer func() {
		if a.superseded.Load() {
			a.tunnels.drain(ctx)
			a.finalizeUpgradeAutostartHandoff()
			return
		}
		a.tunnels.closeAll()
	}()

	if a.migrationID != "" {
		conn, reader, hubAddr, err := a.runCandidateMigration(ctx)
		if err != nil {
			return err
		}
		a.serveActiveConn(ctx, conn, reader, hubAddr)
		if ctx.Err() != nil || a.superseded.Load() {
			return nil
		}
	}
	return a.runDirectLoop(ctx)
}

func (a *Agent) runCandidateMigration(ctx context.Context) (*tls.Conn, *bufio.Reader, string, error) {
	timeout := a.probeTimeout()
	deadline := time.Now().Add(timeout)
	probeCtx, cancelProbe := context.WithDeadline(ctx, deadline)
	defer cancelProbe()

	conn, hubAddr, err := a.dialAnyHub(probeCtx)
	if err != nil {
		return nil, nil, "", fmt.Errorf("candidate dial hub: %w", err)
	}
	writer := newConnWriter(conn, a.writeTimeout())
	reader := bufio.NewReaderSize(conn, 64*1024)
	if err := a.sendHello(writer, a.migrationID, timeout.Milliseconds()); err != nil {
		_ = conn.Close()
		return nil, nil, "", fmt.Errorf("candidate send hello: %w", err)
	}
	if err := a.awaitMigrationCommit(ctx, conn, reader, writer, deadline); err != nil {
		_ = conn.Close()
		return nil, nil, "", err
	}
	migID := a.migrationID
	if err := MarkMigrationCommitted(a.creds.StateDir, migID); err != nil {
		_ = conn.Close()
		return nil, nil, "", fmt.Errorf("persist committed migration state: %w", err)
	}
	a.migrationID = ""
	a.reconcileJobsOnTakeover()
	if a.opts.OnCommitted != nil {
		a.opts.OnCommitted(migID)
	}
	return conn, reader, hubAddr, nil
}

func (a *Agent) awaitMigrationCommit(
	ctx context.Context, conn *tls.Conn, reader *bufio.Reader, writer *connWriter, deadline time.Time,
) error {
	stopWatch := watchContextCloseConn(ctx, conn)
	defer stopWatch()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := conn.SetReadDeadline(deadline); err != nil {
			return err
		}
		frame, err := remote.ReadControlV2Frame(reader)
		if err != nil {
			return fmt.Errorf("candidate probe ended before commit: %w", err)
		}
		done, err := a.handleCandidateFrame(frame, writer)
		if err != nil {
			return err
		}
		if done {
			_ = conn.SetReadDeadline(time.Time{})
			return nil
		}
	}
}

func (a *Agent) handleCandidateFrame(frame remote.ControlV2Frame, writer *connWriter) (bool, error) {
	switch frame.Type {
	case remote.ControlV2FramePing:
		err := writer.writeFrame(remote.ControlV2Frame{
			Type:      remote.ControlV2FramePong,
			RequestID: frame.RequestID,
			Data:      frame.Data,
		})
		return false, err
	case remote.ControlV2FrameMigrationAck:
		return a.evaluateMigrationAck(frame.MigrationAck())
	default:
		return false, nil
	}
}

func (a *Agent) evaluateMigrationAck(ack remote.ControlV2MigrationAck) (bool, error) {
	if ack.MigrationID != "" && ack.MigrationID != a.migrationID {
		return false, fmt.Errorf("migration_id mismatch: got %q want %q", ack.MigrationID, a.migrationID)
	}
	if ack.State == remote.MigrationStatePending && ack.OK {
		return false, nil
	}
	if ack.State == remote.MigrationStateCommitted && ack.OK {
		return true, nil
	}
	return false, fmt.Errorf("migration %s rejected: state=%s ok=%v reason=%s", a.migrationID, ack.State, ack.OK, ack.Reason)
}

func (a *Agent) runDirectLoop(ctx context.Context) error {
	backoff := a.initialBackoff()
	maxBackoff := a.maxBackoff()
	for ctx.Err() == nil && !a.superseded.Load() {
		if a.connectAndServeDirect(ctx) {
			backoff = a.initialBackoff()
		}
		if ctx.Err() != nil || a.superseded.Load() {
			return nil
		}
		if !sleepWithContext(ctx, backoff) {
			return nil
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
	return nil
}

func (a *Agent) connectAndServeDirect(ctx context.Context) bool {
	conn, hubAddr, err := a.dialAnyHub(ctx)
	if err != nil {
		return false
	}
	writer := newConnWriter(conn, a.writeTimeout())
	reader := bufio.NewReaderSize(conn, 64*1024)
	if err := a.sendHello(writer, "", 0); err != nil {
		_ = conn.Close()
		return false
	}
	a.serveActiveConn(ctx, conn, reader, hubAddr)
	return true
}

func (a *Agent) serveActiveConn(ctx context.Context, conn *tls.Conn, reader *bufio.Reader, hubAddr string) {
	sessionCtx, cancelSession := context.WithCancel(ctx)
	stopWatch := watchContextCloseConn(sessionCtx, conn)
	writer := newConnWriter(conn, a.writeTimeout())
	dispatcher := newRPCDispatcher(sessionCtx, a, writer)
	eventDone := a.startEventWriter(sessionCtx, writer)
	defer func() {
		cancelSession()
		stopWatch()
		_ = conn.Close()
		<-eventDone
		dispatcher.closeAll()
	}()

	a.reconcileJobsOnTakeover()
	if a.opts.OnConnected != nil {
		a.opts.OnConnected(hubAddr)
	}
	for sessionCtx.Err() == nil && !a.superseded.Load() {
		_ = conn.SetReadDeadline(time.Now().Add(a.readTimeout()))
		frame, err := remote.ReadControlV2Frame(reader)
		if err != nil {
			return
		}
		a.handleActiveFrame(ctx, hubAddr, frame, writer, dispatcher)
	}
}

func (a *Agent) handleActiveFrame(
	ctx context.Context, hubAddr string, frame remote.ControlV2Frame, writer *connWriter, dispatcher *rpcDispatcher,
) {
	switch frame.Type {
	case remote.ControlV2FramePing:
		_ = writer.writeFrame(remote.ControlV2Frame{
			Type:      remote.ControlV2FramePong,
			RequestID: frame.RequestID,
			Data:      frame.Data,
		})
	case remote.ControlV2FrameRPCReq:
		dispatcher.dispatch(frame)
	case remote.ControlV2FrameRPCCancel:
		dispatcher.cancel(frame.RequestID)
	case remote.ControlV2FrameOpenTunnel:
		a.tunnels.handleOpen(ctx, hubAddr, frame)
	case remote.ControlV2FrameEvent:
		if frame.Event == remote.EventPeerSuperseded {
			a.superseded.Store(true)
		}
	}
}

func (a *Agent) dialAnyHub(ctx context.Context) (*tls.Conn, string, error) {
	var lastErr error
	for _, addr := range a.hubAddrs {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		conn, err := remote.DialControlV2(ctx, addr, a.creds.TLSConfig)
		if err == nil {
			return conn, addr, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("no hub addresses configured")
	}
	return nil, "", lastErr
}

func (a *Agent) sendHello(writer *connWriter, migrationID string, candidateTimeoutMs int64) error {
	hostname, _ := os.Hostname()
	hello := remote.ControlV2Hello{
		NodePeerInfo: remote.NodePeerInfo{
			NodeID:             a.creds.Config.NodeID,
			Hostname:           hostname,
			OS:                 runtime.GOOS,
			Arch:               runtime.GOARCH,
			Platform:           runtime.GOOS + "/" + runtime.GOARCH,
			CLIVersion:         a.cliVersion(),
			Transport:          "mtls",
			AutostartInstalled: a.autostartInstalled(),
		},
		ProtocolVersion:    remote.ProtocolVersionV2,
		MigrationID:        migrationID,
		AdoptedServices:    a.receipts.AdoptedServices(),
		CandidateTimeoutMs: candidateTimeoutMs,
	}
	data, err := json.Marshal(hello)
	if err != nil {
		return err
	}
	return writer.writeFrame(remote.ControlV2Frame{
		Type:        remote.ControlV2FrameHello,
		MigrationID: migrationID,
		Data:        data,
	})
}

func (a *Agent) cliVersion() string {
	if trimmed := strings.TrimSpace(a.opts.CLIVersion); trimmed != "" {
		return trimmed
	}
	return defaultCLIVersion
}

func (a *Agent) autostartInstalled() bool {
	info, err := os.Lstat(filepath.Join(a.creds.StateDir, "autostart.json"))
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().IsRegular()
}

func durationOr(v, fallback time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return fallback
}

func (a *Agent) probeTimeout() time.Duration   { return durationOr(a.opts.ProbeTimeout, DefaultProbeTimeout) }
func (a *Agent) initialBackoff() time.Duration { return durationOr(a.opts.InitialBackoff, defaultInitialBackoff) }
func (a *Agent) maxBackoff() time.Duration     { return durationOr(a.opts.MaxBackoff, defaultMaxBackoff) }
func (a *Agent) readTimeout() time.Duration    { return durationOr(a.opts.ReadTimeout, defaultReadTimeout) }
func (a *Agent) writeTimeout() time.Duration   { return durationOr(a.opts.WriteTimeout, defaultWriteTimeout) }

type connWriter struct {
	mu           sync.Mutex
	conn         *tls.Conn
	writeTimeout time.Duration
}

func newConnWriter(conn *tls.Conn, writeTimeout time.Duration) *connWriter {
	return &connWriter{conn: conn, writeTimeout: writeTimeout}
}

func (w *connWriter) writeFrame(frame remote.ControlV2Frame) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(w.writeTimeout))
	err := remote.WriteControlV2Frame(w.conn, frame)
	_ = w.conn.SetWriteDeadline(time.Time{})
	return err
}

func watchContextCloseConn(ctx context.Context, conn *tls.Conn) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stop:
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stop)
			<-done
		})
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
