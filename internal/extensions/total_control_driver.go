package extensions

import (
	"context"
	"os"
	"time"
)

var (
	// TotalControlOrder defines the fixed four-arm ABBA sequence.
	TotalControlOrder = []string{"off", "on", "on", "off"}
	v1ControlCoverage = []string{
		"setup", "safety", "boundary", "periodic", "json_validation",
		"append", "snapshot", "flush", "fsync", "seal", "close",
	}
)

// TotalControlCoverage returns the expected coverage list for on-arms of v1 or v2 control protocols.
func TotalControlCoverage(isV2 bool) []string {
	out := append([]string(nil), v1ControlCoverage...)
	if isV2 {
		out = append(out, "offline_reconstruction")
	}
	return out
}

type totalArmObserver interface {
	Open(ctx context.Context) error
	Close() error
	DeferredEvidence() (map[string]any, error)
}

func runTotalArms(
	ctx context.Context,
	spec map[string]any,
	guard *IndependentGuard,
	observerFactory func(mode string) totalArmObserver,
	workload func(ctx context.Context, obs totalArmObserver) ([]map[string]any, error),
	clockNS func() int64,
	armSink func(arms []map[string]any) error,
) ([]map[string]any, error) {
	if err := validateTotalControlSpec(spec); err != nil {
		return nil, err
	}
	clk := resolveClock(clockNS)
	protoHash, err := canonicalDigest(spec)
	if err != nil {
		return nil, err
	}
	isV2 := asString(spec["definition"]) == "total_observer_control.v2"
	coverage := TotalControlCoverage(isV2)
	maxWallSec, _ := strictFiniteFloat(spec["max_wall_seconds"])
	wallCtx, cancelWall := context.WithTimeout(ctx, time.Duration(maxWallSec*float64(time.Second)))
	defer cancelWall()

	arms := make([]map[string]any, 0, len(TotalControlOrder))
	var prevEnd int64
	for _, mode := range TotalControlOrder {
		if guard.Stopped() {
			break
		}
		if err := wallCtx.Err(); err != nil {
			return nil, err
		}
		beginNS := clk()
		if prevEnd > 0 && beginNS < prevEnd {
			beginNS = prevEnd
		}
		armCov := []string{}
		if mode == "on" {
			armCov = append([]string(nil), coverage...)
		}
		arm := map[string]any{
			"mode":               mode,
			"client_pid":         int64(os.Getpid()),
			"clock_id":           guard.ClockID(),
			"begin_ns":           beginNS,
			"finalized":          false,
			"requests":           []map[string]any{},
			"protocol_sha256":    protoHash,
			"coverage":           armCov,
			"tool_source_sha256": spec["tool_source_sha256"],
			"config_sha256":      spec["config_sha256"],
			"bundle_sha256":      spec["bundle_sha256"],
		}
		arms = append(arms, arm)
		if armSink != nil {
			if err := armSink(arms); err != nil {
				return nil, err
			}
		}

		obs := observerFactory(mode)
		var workErr error
		var rows []map[string]any
		if openErr := obs.Open(wallCtx); openErr != nil {
			workErr = openErr
		} else {
			rows, workErr = workload(wallCtx, obs)
			if rows != nil {
				arm["requests"] = rows
			}
		}
		closeErr := obs.Close()
		afterClose := clk()
		var durSum int64
		for _, r := range rows {
			if d, ok := strictInt64(r["duration_ns"]); ok && d > 0 {
				durSum += d
			}
		}
		if minEnd := beginNS + durSum; afterClose < minEnd {
			afterClose = minEnd
		}
		if afterClose <= beginNS {
			afterClose = beginNS + 1
		}
		arm["after_close_ns"] = afterClose
		prevEnd = afterClose

		deferred, defErr := obs.DeferredEvidence()
		for k, v := range deferred {
			arm[k] = v
		}
		if armSink != nil {
			_ = armSink(arms)
		}
		if workErr != nil {
			return nil, workErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if defErr != nil {
			return nil, defErr
		}
		arm["finalized"] = true
		if armSink != nil {
			if err := armSink(arms); err != nil {
				return nil, err
			}
		}
	}
	return arms, nil
}
