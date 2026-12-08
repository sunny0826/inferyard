package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"inferyard/studio/internal/localnode"
)

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

func runServiceCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: inferyardd service <list|start|stop> [flags]")
		return 1
	}
	switch args[0] {
	case "list":
		return runServiceList(args[1:], stdout, stderr)
	case "start":
		return runServiceStart(args[1:], stdout, stderr)
	case "stop":
		return runServiceStop(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown service command: %s\n", args[0])
		return 1
	}
}

func runServiceList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("service list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "daemon state directory")
	socketPath := fs.String("socket", "", "daemon socket path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliRPCTimeout)
	defer cancel()
	client, err := dialTarget(ctx, *stateDir, *socketPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "dial inferyardd: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	services, err := client.ListServices(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "list services: %v\n", err)
		return 1
	}
	if services == nil {
		services = []localnode.ServiceRecord{}
	}
	if err := writeJSON(stdout, localnode.ListServicesResult{Services: services}); err != nil {
		_, _ = fmt.Fprintf(stderr, "encode services: %v\n", err)
		return 1
	}
	return 0
}

type serviceStartFlags struct {
	stateDir   string
	socketPath string
	serviceID  string
	cmdPath    string
	retention  string
	clientID   string
	clientKind string
	lease      bool
	args       stringListFlag
	env        stringListFlag
}

func parseServiceStartFlags(args []string, stderr io.Writer) (serviceStartFlags, bool) {
	var cfg serviceStartFlags
	fs := flag.NewFlagSet("service start", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.stateDir, "state-dir", "", "daemon state directory")
	fs.StringVar(&cfg.socketPath, "socket", "", "daemon socket path")
	fs.StringVar(&cfg.serviceID, "id", "", "service ID")
	fs.StringVar(&cfg.cmdPath, "cmd", "", "executable command to spawn")
	fs.StringVar(&cfg.retention, "retention", localnode.RetentionKeepOnExit, "retention policy (keep_on_exit or stop_with_owner)")
	fs.StringVar(&cfg.clientID, "client-id", "", "client identifier (default cli-<pid>)")
	fs.StringVar(&cfg.clientKind, "client-kind", localnode.ClientKindCLI, "client kind (cli or studio)")
	fs.BoolVar(&cfg.lease, "lease", false, "acquire a lease for this client")
	fs.Var(&cfg.args, "arg", "repeatable command argument")
	fs.Var(&cfg.env, "env", "repeatable KEY=VALUE environment entry")
	if err := fs.Parse(args); err != nil {
		return cfg, false
	}
	cfg.args = append(cfg.args, fs.Args()...)
	if cfg.clientID == "" {
		cfg.clientID = fmt.Sprintf("cli-%d", os.Getpid())
	}
	return cfg, true
}

func runServiceStart(args []string, stdout, stderr io.Writer) int {
	cfg, ok := parseServiceStartFlags(args, stderr)
	if !ok {
		return 1
	}
	if cfg.serviceID == "" || cfg.cmdPath == "" {
		_, _ = fmt.Fprintln(stderr, "--id and --cmd are required")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliRPCTimeout)
	defer cancel()
	client, err := dialTarget(ctx, cfg.stateDir, cfg.socketPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "dial inferyardd: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	if _, err := client.RegisterClient(ctx, cfg.clientID, cfg.clientKind); err != nil {
		_, _ = fmt.Fprintf(stderr, "register client: %v\n", err)
		return 1
	}
	rec, err := client.StartService(ctx, localnode.StartServiceParams{
		ServiceID:    cfg.serviceID,
		Cmd:          cfg.cmdPath,
		Args:         []string(cfg.args),
		Env:          []string(cfg.env),
		Retention:    cfg.retention,
		AcquireLease: cfg.lease,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "start service: %v\n", err)
		return 1
	}
	_, _ = client.ClientDisconnect(ctx, cfg.clientID, false)
	if err := writeJSON(stdout, rec); err != nil {
		_, _ = fmt.Fprintf(stderr, "encode service: %v\n", err)
		return 1
	}
	return 0
}

func runServiceStop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("service stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "daemon state directory")
	socketPath := fs.String("socket", "", "daemon socket path")
	serviceID := fs.String("id", "", "service ID to stop")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	id := resolveTargetID(*serviceID, fs.Args())
	if id == "" {
		_, _ = fmt.Fprintln(stderr, "--id is required")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliRPCTimeout)
	defer cancel()
	client, err := dialTarget(ctx, *stateDir, *socketPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "dial inferyardd: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	rec, err := client.StopService(ctx, id)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "stop service: %v\n", err)
		return 1
	}
	if err := writeJSON(stdout, rec); err != nil {
		_, _ = fmt.Fprintf(stderr, "encode service: %v\n", err)
		return 1
	}
	return 0
}

func runJobCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: inferyardd job <list|enqueue|cancel> [flags]")
		return 1
	}
	switch args[0] {
	case "list":
		return runJobList(args[1:], stdout, stderr)
	case "enqueue":
		return runJobEnqueue(args[1:], stdout, stderr)
	case "cancel":
		return runJobCancel(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown job command: %s\n", args[0])
		return 1
	}
}

func runJobList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("job list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "daemon state directory")
	socketPath := fs.String("socket", "", "daemon socket path")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliRPCTimeout)
	defer cancel()
	client, err := dialTarget(ctx, *stateDir, *socketPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "dial inferyardd: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	jobs, err := client.ListJobs(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "list jobs: %v\n", err)
		return 1
	}
	if jobs == nil {
		jobs = []localnode.JobRecord{}
	}
	if err := writeJSON(stdout, localnode.ListJobsResult{Jobs: jobs}); err != nil {
		_, _ = fmt.Fprintf(stderr, "encode jobs: %v\n", err)
		return 1
	}
	return 0
}

func runJobEnqueue(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("job enqueue", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "daemon state directory")
	socketPath := fs.String("socket", "", "daemon socket path")
	jobID := fs.String("id", "", "job ID")
	ownerClientID := fs.String("owner-client-id", "", "optional owner client ID override")
	clientID := fs.String("client-id", "", "client identifier (default cli-<pid>)")
	clientKind := fs.String("client-kind", localnode.ClientKindCLI, "client kind (cli or studio)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	id := resolveTargetID(*jobID, fs.Args())
	if id == "" {
		_, _ = fmt.Fprintln(stderr, "--id is required")
		return 1
	}
	resolvedClientID := strings.TrimSpace(*clientID)
	if resolvedClientID == "" {
		resolvedClientID = fmt.Sprintf("cli-%d", os.Getpid())
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliRPCTimeout)
	defer cancel()
	client, err := dialTarget(ctx, *stateDir, *socketPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "dial inferyardd: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	if _, err := client.RegisterClient(ctx, resolvedClientID, *clientKind); err != nil {
		_, _ = fmt.Fprintf(stderr, "register client: %v\n", err)
		return 1
	}
	job, err := client.EnqueueJob(ctx, id, *ownerClientID)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "enqueue job: %v\n", err)
		return 1
	}
	_, _ = client.ClientDisconnect(ctx, resolvedClientID, false)
	if err := writeJSON(stdout, job); err != nil {
		_, _ = fmt.Fprintf(stderr, "encode job: %v\n", err)
		return 1
	}
	return 0
}

func runJobCancel(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("job cancel", flag.ContinueOnError)
	fs.SetOutput(stderr)
	stateDir := fs.String("state-dir", "", "daemon state directory")
	socketPath := fs.String("socket", "", "daemon socket path")
	jobID := fs.String("id", "", "job ID to cancel")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	id := resolveTargetID(*jobID, fs.Args())
	if id == "" {
		_, _ = fmt.Fprintln(stderr, "--id is required")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliRPCTimeout)
	defer cancel()
	client, err := dialTarget(ctx, *stateDir, *socketPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "dial inferyardd: %v\n", err)
		return 1
	}
	defer func() { _ = client.Close() }()

	job, err := client.CancelJob(ctx, id)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "cancel job: %v\n", err)
		return 1
	}
	if err := writeJSON(stdout, job); err != nil {
		_, _ = fmt.Fprintf(stderr, "encode job: %v\n", err)
		return 1
	}
	return 0
}

func resolveTargetID(flagValue string, positional []string) string {
	if trimmed := strings.TrimSpace(flagValue); trimmed != "" {
		return trimmed
	}
	if len(positional) > 0 {
		return strings.TrimSpace(positional[0])
	}
	return ""
}
