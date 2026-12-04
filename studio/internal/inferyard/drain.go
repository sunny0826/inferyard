package inferyard

import (
	"context"
	"time"
)

type drainGraceKey struct{}

func WithDrainGrace(ctx context.Context, grace time.Duration) context.Context {
	return context.WithValue(ctx, drainGraceKey{}, grace)
}

func effectiveDrainGrace(ctx context.Context, base time.Duration) time.Duration {
	grace := base
	if ctx != nil {
		if requested, ok := ctx.Value(drainGraceKey{}).(time.Duration); ok && requested > grace {
			grace = requested
		}
	}
	if grace <= 0 {
		grace = 2 * time.Second
	}
	return grace
}
