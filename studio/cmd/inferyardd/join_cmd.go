package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"inferyard/studio/internal/remotenode"
)

type joinHubListFlag struct {
	addrs []string
}

func (f *joinHubListFlag) String() string {
	return strings.Join(f.addrs, ",")
}

func (f *joinHubListFlag) Set(raw string) error {
	normalized, err := remotenode.NormalizeHubAddrsInput([]string{raw})
	if err != nil {
		return err
	}
	f.addrs = append(f.addrs, normalized...)
	return nil
}

type nodeJoinFlags struct {
	code         string
	hubs         []string
	caSHA256     string
	discoverPort int
	stateDir     string
	noAutostart  bool
	sourceHint   string
	jsonOutput   bool
}

var joinValueFlags = map[string]struct{}{
	"-code":          {},
	"--code":         {},
	"-hub":           {},
	"--hub":          {},
	"-ca-sha256":     {},
	"--ca-sha256":    {},
	"-discover-port": {},
	"--discover-port": {},
	"-state-dir":     {},
	"--state-dir":    {},
	"-source-hint":   {},
	"--source-hint":  {},
}

func splitJoinArgs(args []string) (flagArgs, positional []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			if !strings.Contains(arg, "=") {
				if _, takesValue := joinValueFlags[arg]; takesValue && i+1 < len(args) {
					i++
					flagArgs = append(flagArgs, args[i])
				}
			}
			continue
		}
		positional = append(positional, arg)
	}
	return flagArgs, positional
}

func parseNodeJoinFlags(args []string, stderr io.Writer) (nodeJoinFlags, int, bool) {
	var cfg nodeJoinFlags
	var hubs joinHubListFlag
	flagArgs, positional := splitJoinArgs(args)

	fs := flag.NewFlagSet("node join", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.code, "code", "", "six-digit one-time pairing code")
	fs.Var(&hubs, "hub", "optional Studio hub host:port (repeatable or comma-separated)")
	fs.StringVar(&cfg.caSHA256, "ca-sha256", "", "optional pinned root CA SPKI SHA-256 fingerprint")
	fs.IntVar(&cfg.discoverPort, "discover-port", 0, "optional UDP discovery port override (1..65535)")
	fs.StringVar(&cfg.stateDir, "state-dir", "", "node credential and runtime state directory")
	fs.BoolVar(&cfg.noAutostart, "no-autostart", false, "skip installing per-user autostart after pairing")
	fs.StringVar(&cfg.sourceHint, "source-hint", "", "optional source network hint (Tailscale, LAN, SSH)")
	fs.BoolVar(&cfg.jsonOutput, "json", false, "output result as JSON")

	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, 0, false
		}
		return cfg, 2, false
	}
	positional = append(positional, fs.Args()...)
	discoverPortSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "discover-port" {
			discoverPortSet = true
		}
	})
	cfg.hubs = hubs.addrs
	if err := validateNodeJoinFlags(&cfg, positional, discoverPortSet); err != nil {
		_, _ = fmt.Fprintln(stderr, err.Error())
		return cfg, 2, false
	}
	return cfg, 0, true
}

func isValidSourceHint(hint string) bool {
	switch hint {
	case "", "Tailscale", "LAN", "SSH":
		return true
	default:
		return false
	}
}

func validateNodeJoinFlags(cfg *nodeJoinFlags, positional []string, discoverPortSet bool) error {
	if len(positional) > 1 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(positional[1:], " "))
	}
	posCode := ""
	if len(positional) == 1 {
		posCode = strings.TrimSpace(positional[0])
	}
	code, err := resolveJoinCode(posCode, strings.TrimSpace(cfg.code))
	if err != nil {
		return err
	}
	cfg.code = code
	if discoverPortSet && (cfg.discoverPort < 1 || cfg.discoverPort > 65535) {
		return errors.New("invalid --discover-port: must be in 1..65535")
	}
	if !isValidSourceHint(cfg.sourceHint) {
		return fmt.Errorf("invalid --source-hint %q: must be Tailscale, LAN, or SSH", cfg.sourceHint)
	}
	if trimmedCA := strings.TrimSpace(cfg.caSHA256); trimmedCA != "" {
		normalized, err := remotenode.NormalizeFingerprint(trimmedCA)
		if err != nil {
			return err
		}
		cfg.caSHA256 = normalized
	}
	return nil
}

func resolveJoinCode(positional, flagCode string) (string, error) {
	if positional == "" && flagCode == "" {
		return "", errors.New("pairing code is required")
	}
	if positional != "" && flagCode != "" {
		normPos, err := remotenode.NormalizePairCode(positional)
		if err != nil {
			return "", err
		}
		normFlag, err := remotenode.NormalizePairCode(flagCode)
		if err != nil {
			return "", err
		}
		if normPos != normFlag {
			return "", errors.New("conflicting pairing codes")
		}
		return normFlag, nil
	}
	raw := flagCode
	if raw == "" {
		raw = positional
	}
	return remotenode.NormalizePairCode(raw)
}

func runNodeJoin(args []string, stdout, stderr io.Writer) int {
	cfg, exitCode, ok := parseNodeJoinFlags(args, stderr)
	if !ok {
		return exitCode
	}
	resolvedStateDir, err := remotenode.ResolveStateDir(cfg.stateDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "resolve state dir: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	joinOpts := remotenode.JoinOptions{
		Code:         cfg.code,
		Hubs:         cfg.hubs,
		CASha256:     cfg.caSHA256,
		StateDir:     resolvedStateDir,
		NoAutostart:  cfg.noAutostart,
		SourceHint:   cfg.sourceHint,
		DiscoverPort: cfg.discoverPort,
		CLIVersion:   effectiveVersion(),
	}
	if !cfg.noAutostart {
		joinOpts.AutostartManager = newAutostartManager(resolvedStateDir)
	}
	result, err := remotenode.Join(ctx, joinOpts)
	if err != nil {
		var pairErr *remotenode.PairingError
		if errors.As(err, &pairErr) {
			_, _ = fmt.Fprintf(stderr, "node join failed (%s): %s\n", pairErr.Reason, pairErr.Error())
			return 2
		}
		_, _ = fmt.Fprintf(stderr, "node join failed: %v\n", err)
		return 1
	}
	return writeNodeJoinOutput(stdout, stderr, result, cfg.jsonOutput)
}

func writeNodeJoinOutput(stdout, stderr io.Writer, result remotenode.JoinResult, asJSON bool) int {
	if asJSON {
		if err := writeJSON(stdout, result); err != nil {
			_, _ = fmt.Fprintf(stderr, "encode join result: %v\n", err)
			return 1
		}
		return 0
	}
	_, _ = fmt.Fprintf(
		stdout,
		"Paired node %s (state: %s, hubs: %s, autostart: %s)\n",
		result.NodeID,
		result.StateDir,
		strings.Join(result.HubAddrs, ","),
		result.Autostart.Mode,
	)
	return 0
}
