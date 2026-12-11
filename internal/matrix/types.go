package matrix

import (
	"context"
	"errors"
	"io"
	"time"

	"inferyard/internal/evidence"
)

const (
	// SchemaVersion is the active v3 schema version for matrix_plan and matrix_summary.
	SchemaVersion = evidence.SchemaVersion
	// DefaultVersion matches the repository release version when no explicit version is supplied.
	DefaultVersion = "0.0.49"
	// MaxReportTrials is the upper bound matching studio_report's 1..100 trial limit.
	MaxReportTrials = 100
	// NodeStateDir holds the private service supervisor state inside a matrix output directory.
	NodeStateDir = ".node-state"
	// OutputLockFile is the exclusive OS lock file placed inside a matrix output directory.
	OutputLockFile = ".matrix.lock"
	// MatrixLogFile is the combined stdout/stderr log file written by detached MCP starts.
	MatrixLogFile = "matrix.log"
	// StartedMarker is printed to stderr as soon as `matrix run` acquires the output lock.
	StartedMarker = "[matrix] started"
	// StartTokenEnv passes the handshake correlation token from MCP `matrix_start` to `matrix run`.
	StartTokenEnv = "INFERYARD_MATRIX_START_TOKEN"
	// GiB is 1024^3 bytes.
	GiB = int64(1024 * 1024 * 1024)

	// Exit codes matching cli/src/inferyard/matrix/runner.py and entrypoint.py.
	ExitComplete    = 0
	ExitBlocked     = 2
	ExitPartial     = 3
	ExitError       = 4
	ExitInterrupted = 130
)

var (
	privateEntries = map[string]bool{
		NodeStateDir:   true,
		OutputLockFile: true,
		MatrixLogFile:  true,
	}
	blockingReasons = map[string]bool{
		"host_lock_unavailable": true,
	}
	terminalStatuses = map[string]bool{
		"done":          true,
		"failed":        true,
		"smoke_blocked": true,
	}
)

// MatrixBlockedError represents a structured admission, lock, or plan-integrity block (exit 2).
type MatrixBlockedError struct {
	Reason string
}

func (e *MatrixBlockedError) Error() string {
	if e == nil {
		return ""
	}
	return e.Reason
}

// IsBlocked reports whether err wraps *MatrixBlockedError and returns its reason.
func IsBlocked(err error) (string, bool) {
	var target *MatrixBlockedError
	if errors.As(err, &target) && target != nil {
		return target.Reason, true
	}
	return "", false
}

// EngineSpec identifies one engine entry in a matrix plan group.
type EngineSpec struct {
	Name   string
	Path   string
	Family string
}

// ModelSpec identifies one model entry in a matrix plan group.
type ModelSpec struct {
	Name string
	Path string
}

// VariantSpec identifies one extra-args variant in a matrix plan group.
type VariantSpec struct {
	Label string
	Args  []string
}

// PreflightPolicy configures host admission thresholds evaluated before every trial.
type PreflightPolicy struct {
	MinAvailableRAMGiB *float64
	MinFreeVRAMGiB     *float64
	ForbidProcesses    []string
}

// Trial is one ordered, uniquely named trial expanded from a matrix plan.
type Trial struct {
	TrialID     string
	Group       string
	Engine      EngineSpec
	Model       ModelSpec
	ContextSize int
	Variant     string
	ExtraArgs   []string
	GPULayers   *int
	MinSpeedTPS *float64
	Preflight   PreflightPolicy
}

// PairKey returns the smoke gate identity: one engine binary with one model file.
func (t Trial) PairKey() string {
	return t.Engine.Path + "\n" + t.Model.Path
}

// TrialOutcome captures the terminal result of one smoke or formal trial execution.
type TrialOutcome struct {
	State   string
	Reason  string
	RunPath string
	Metrics map[string]any
}

// TrialExecutor runs a single smoke or formal trial in jobDir with params.
type TrialExecutor interface {
	RunTrial(ctx context.Context, jobDir string, params map[string]any) (TrialOutcome, error)
}

// TrialFunc adapts a function to the TrialExecutor interface.
type TrialFunc func(ctx context.Context, jobDir string, params map[string]any) (TrialOutcome, error)

// RunTrial executes f.
func (f TrialFunc) RunTrial(ctx context.Context, jobDir string, params map[string]any) (TrialOutcome, error) {
	return f(ctx, jobDir, params)
}

// ReportExporter exports verified runs to outDir and returns the studio.json path.
type ReportExporter func(ctx context.Context, runPaths []string, outDir string) (string, error)

// MatrixDeps holds injectable dependencies for RunMatrix.
type MatrixDeps struct {
	Executor       TrialExecutor
	ExportReport   ReportExporter
	Probes         *Probes
	SettleDuration *time.Duration
	Version        string
	Stderr         io.Writer
	Now            func() time.Time
}

// ExecuteOptions configures ExecuteMatrixRun (the application-level `matrix run` entrypoint).
type ExecuteOptions struct {
	PlanPath      string
	OutDir        string
	Version       string
	Stderr        io.Writer
	HostLockPath  string
	HostStatePath string
	Deps          *MatrixDeps
}

// CommandEnvelope mirrors InferYard's structured CLI CommandResult for `matrix run`.
type CommandEnvelope struct {
	Command      string
	Status       string
	Completeness string
	EvidenceDir  *string
	Limitations  []string
	Details      map[string]any
}
