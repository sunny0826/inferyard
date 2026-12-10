package preparation

import (
	"context"

	"inferyard/internal/provisioning"
)

// CreateCandidate routes `inferyard config create` between local-engine batch
// candidate creation and community / context-speed candidate creation, matching
// application/preparation.py:258-274.
func CreateCandidate(ctx context.Context, opts CreateCandidateOptions) (map[string]any, error) {
	if err := candCheckCtx(ctx); err != nil {
		return nil, err
	}
	isLocal := opts.Installation != "" ||
		(opts.Model != "" && opts.Profile == "" && opts.Preflight == "" && opts.Workspace == "")
	if isLocal {
		return CreateLocalCandidates(ctx, opts)
	}
	if opts.PromptCache != "" {
		return nil, provisioning.NewPrepError("local_engine_installation_required", 2, nil)
	}
	return CreateCommunityCandidate(ctx, opts)
}
