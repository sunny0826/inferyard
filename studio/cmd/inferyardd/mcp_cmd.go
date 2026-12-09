package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/localnode"
	"inferyard/studio/internal/mcp"
	"inferyard/studio/internal/remote"
)

const mcpShutdownTimeout = 10 * time.Second

var errHeadlessHubDisabled = errors.New("remote hub is disabled in standalone headless mcp mode")

type mcpFlags struct {
	stateDir   string
	socketPath string
	configDir  string
	clientID   string
}

func parseMCPFlags(args []string, stderr io.Writer) (mcpFlags, bool) {
	var cfg mcpFlags
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.stateDir, "state-dir", "", "daemon state directory (defaults to INFERYARD_NODE_STATE_DIR or ~/.inferyard/node)")
	fs.StringVar(&cfg.socketPath, "socket", "", "daemon socket path or filename inside --state-dir")
	fs.StringVar(&cfg.configDir, "config-dir", "", "InferYard Studio config directory containing settings.json")
	fs.StringVar(&cfg.clientID, "client-id", "", "optional localnode client identifier")
	if err := fs.Parse(args); err != nil {
		return cfg, false
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return cfg, false
	}
	return cfg, true
}

func resolveMCPConfigDir(explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return filepath.Clean(trimmed), nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve config dir: %w", err)
	}
	return filepath.Join(base, "InferYard Studio"), nil
}

func resolveMCPPaths(cfg mcpFlags) (stateDir, sockPath, configDir string, err error) {
	rawSocket := strings.TrimSpace(cfg.socketPath)
	if rawSocket == "" {
		rawSocket = strings.TrimSpace(os.Getenv("INFERYARD_NODE_SOCKET"))
	}
	if explicitState := strings.TrimSpace(cfg.stateDir); explicitState != "" {
		stateDir = filepath.Clean(explicitState)
	} else if rawSocket != "" && filepath.IsAbs(rawSocket) {
		stateDir = filepath.Dir(filepath.Clean(rawSocket))
	} else {
		stateDir, err = localnode.DefaultStateDir()
		if err != nil {
			return "", "", "", fmt.Errorf("resolve state dir: %w", err)
		}
	}
	sockPath = localnode.ResolveSocketPath(stateDir, rawSocket)
	configDir, err = resolveMCPConfigDir(cfg.configDir)
	if err != nil {
		return "", "", "", err
	}
	return stateDir, sockPath, configDir, nil
}

func runMCPCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMCPWithContext(ctx, args, stdin, stdout, stderr)
}

func runMCPWithContext(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cfg, ok := parseMCPFlags(args, stderr)
	if !ok {
		return 1
	}
	stateDir, sockPath, configDir, err := resolveMCPPaths(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "inferyardd mcp: %v\n", err)
		return 1
	}
	core.Version = effectiveVersion()
	svc, closeSvc, err := openHeadlessMCPService(ctx, stateDir, sockPath, configDir, cfg.clientID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "inferyardd mcp: %v\n", err)
		return 1
	}
	defer func() {
		if shutErr := closeSvc(); shutErr != nil {
			_, _ = fmt.Fprintf(stderr, "inferyardd mcp shutdown: %v\n", shutErr)
		}
	}()
	if err := mcp.RunStdioDirect(ctx, mcp.NewHandler(svc), stdin, stdout); err != nil {
		_, _ = fmt.Fprintf(stderr, "inferyardd mcp: %v\n", err)
		return 1
	}
	return 0
}

func openHeadlessMCPService(
	ctx context.Context,
	stateDir, sockPath, configDir, clientID string,
) (*core.Service, func() error, error) {
	selfBinary, _ := os.Executable()
	startupCtx, startupCancel := context.WithCancel(context.Background())
	stopAbort := context.AfterFunc(ctx, startupCancel)
	svc, err := core.New(startupCtx, core.Options{
		SettingsPath: filepath.Join(configDir, "settings.json"),
		RemoteHub:    headlessHub{},
		LocalNode: &localnode.DialConfig{
			StateDir:     stateDir,
			SocketPath:   sockPath,
			ClientID:     strings.TrimSpace(clientID),
			ClientKind:   localnode.ClientKindCLI,
			DaemonBinary: selfBinary,
		},
	})
	stopAbort()
	if err != nil {
		startupCancel()
		return nil, nil, err
	}
	// Never stop standalone or other-client services when inferyardd mcp exits.
	svc.SetKeepServicesOnShutdown(true)
	cleanup := func() error {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), mcpShutdownTimeout)
		defer cancel()
		shutErr := svc.ShutdownWithOptions(shutdownCtx, false)
		startupCancel()
		return shutErr
	}
	return svc, cleanup, nil
}

// headlessHub is a no-listener remote.Hub stub used by standalone `inferyardd mcp`
// so headless MCP never binds Studio's :48860 Hub port and can coexist with Studio GUI.
type headlessHub struct{}

var _ remote.Hub = headlessHub{}

func (headlessHub) Start(context.Context) error { return nil }
func (headlessHub) Close() error                { return nil }
func (headlessHub) Addr() string                { return "" }
func (headlessHub) HTTPJoinAddr() string        { return "" }
func (headlessHub) CASha256() string            { return "" }

func (headlessHub) StartPairingSession(context.Context, remote.PairingSessionOptions) (remote.PairingSession, error) {
	return remote.PairingSession{}, errHeadlessHubDisabled
}

func (headlessHub) ActivePairingSession() (remote.PairingSession, bool) {
	return remote.PairingSession{}, false
}

func (headlessHub) CancelPairingSession(string) error               { return errHeadlessHubDisabled }
func (headlessHub) PendingPairingRequests() []remote.PairingRequest { return nil }

func (headlessHub) DecidePairing(remote.PairingDecision) (remote.PairedNodeCredentials, error) {
	return remote.PairedNodeCredentials{}, errHeadlessHubDisabled
}

func (headlessHub) Peers() []remote.NodePeer            { return nil }
func (headlessHub) Peer(string) (remote.NodePeer, bool) { return nil, false }
func (headlessHub) RevokeNode(string) error             { return errHeadlessHubDisabled }

func (headlessHub) OpenTunnel(context.Context, remote.OpenTunnelRequest) (remote.TunnelInfo, error) {
	return remote.TunnelInfo{}, errHeadlessHubDisabled
}

func (headlessHub) CloseTunnel(string) error     { return errHeadlessHubDisabled }
func (headlessHub) Tunnels() []remote.TunnelInfo { return []remote.TunnelInfo{} }

func (headlessHub) SubscribeEvents() (<-chan remote.HubEvent, func()) {
	ch := make(chan remote.HubEvent)
	close(ch)
	return ch, func() {}
}
