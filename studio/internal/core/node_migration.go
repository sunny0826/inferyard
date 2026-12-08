package core

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"inferyard/studio/internal/core/version"
	"inferyard/studio/internal/remote"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	defaultMigrationProbeTimeout = 30 * time.Second
	minMigrationProbeTimeout     = 1 * time.Second
	maxMigrationProbeTimeout     = 600 * time.Second
	maxMigrationIDLen            = 64
	nodeMigrationStageTimeout    = 5 * time.Minute
	nodeMigrationSwitchTimeout   = 30 * time.Second
	nodeMigrationRollbackTimeout = 5 * time.Second
)

var nodeMigrationPollInterval = 25 * time.Millisecond

type NodeRuntimeMigrationRequest struct {
	TargetVersion      string        `json:"target_version,omitempty"`
	MigrationID        string        `json:"migration_id,omitempty"`
	Proxy              string        `json:"proxy,omitempty"`
	ProbeTimeout       time.Duration `json:"probe_timeout,omitempty"`
	EnableAutostart    bool          `json:"enable_autostart,omitempty"`
	ExpectedServiceIDs []string      `json:"expected_service_ids,omitempty"`
}

type NodeRuntimeMigrationResult struct {
	MigrationID          string                      `json:"migration_id"`
	NodeID               string                      `json:"node_id"`
	TargetVersion        string                      `json:"target_version"`
	State                remote.MigrationState       `json:"state"`
	AdoptedServices      []remote.AdoptedServiceInfo `json:"adopted_services,omitempty"`
	AutostartMode        string                      `json:"autostart_mode,omitempty"`
	PreservedDisplayName string                      `json:"preserved_display_name,omitempty"`
}

type migrateStageAndProbeParams struct {
	Action        string  `json:"action"`
	MigrationID   string  `json:"migration_id"`
	TargetVersion string  `json:"target_version"`
	Proxy         string  `json:"proxy,omitempty"`
	ProbeTimeout  float64 `json:"probe_timeout"`
}

type migrateStageAndProbeResp struct {
	MigrationID       string   `json:"migration_id"`
	State             string   `json:"state"`
	TargetVersion     string   `json:"target_version"`
	RunningServiceIDs []string `json:"running_service_ids"`
}

type migrateSwitchAutostartParams struct {
	Action          string `json:"action"`
	MigrationID     string `json:"migration_id"`
	EnableAutostart bool   `json:"enable_autostart"`
}

type migrateSwitchAutostartResp struct {
	MigrationID string `json:"migration_id"`
	State       string `json:"state"`
	Autostart   struct {
		Mode      string `json:"mode"`
		Installed bool   `json:"installed"`
	} `json:"autostart"`
}

type migrateRollbackParams struct {
	Action      string `json:"action"`
	MigrationID string `json:"migration_id"`
	Reason      string `json:"reason,omitempty"`
}

type resolvedMigrationPlan struct {
	migHub               remote.MigrationHub
	migrationID          string
	targetVersion        string
	proxy                string
	probeTimeout         time.Duration
	enableAutostart      bool
	expectedServiceIDs   []string
	preservedDisplayName string
}

func (s *Service) MigrateNodeRuntime(ctx context.Context, nodeID string, req NodeRuntimeMigrationRequest) (NodeRuntimeMigrationResult, *ApiError) {
	if nodeID == LocalNodeID || !validNodeID(nodeID) {
		return NodeRuntimeMigrationResult{}, Err("invalid_request")
	}
	if s.nodes == nil {
		return NodeRuntimeMigrationResult{}, Err("not_found")
	}
	return s.nodes.MigrateNodeRuntime(ctx, nodeID, req)
}

func (m *NodeManager) MigrateNodeRuntime(ctx context.Context, nodeID string, req NodeRuntimeMigrationRequest) (NodeRuntimeMigrationResult, *ApiError) {
	ctx = m.migrationContext(ctx)
	plan, apiErr := m.prepareNodeMigration(nodeID, req)
	if apiErr != nil {
		return NodeRuntimeMigrationResult{}, apiErr
	}
	stageResp, apiErr := m.stageNodeMigration(ctx, nodeID, plan)
	if apiErr != nil {
		return NodeRuntimeMigrationResult{}, apiErr
	}
	expectedServices := mergeServiceIDs(plan.expectedServiceIDs, stageResp.RunningServiceIDs)
	candidate, apiErr := m.waitAndVerifyCandidate(ctx, nodeID, plan, expectedServices)
	if apiErr != nil {
		return NodeRuntimeMigrationResult{}, apiErr
	}
	switchResp, apiErr := m.switchNodeMigrationAutostart(ctx, nodeID, plan)
	if apiErr != nil {
		return NodeRuntimeMigrationResult{}, apiErr
	}
	return m.commitNodeMigration(ctx, nodeID, plan, candidate, switchResp)
}

func (m *NodeManager) migrationContext(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	if m.service != nil && m.service.ctx != nil {
		return m.service.ctx
	}
	return context.Background()
}

func (m *NodeManager) prepareNodeMigration(nodeID string, req NodeRuntimeMigrationRequest) (resolvedMigrationPlan, *ApiError) {
	if nodeID == LocalNodeID || !validNodeID(nodeID) {
		return resolvedMigrationPlan{}, Err("invalid_request")
	}
	if _, apiErr := m.peer(nodeID); apiErr != nil {
		return resolvedMigrationPlan{}, apiErr
	}
	migHub, ok := m.hub.(remote.MigrationHub)
	if !ok {
		return resolvedMigrationPlan{}, apiErrorWithDetail("node_migration_unsupported", "remote hub does not support runtime migration")
	}
	targetVersion, apiErr := normalizeMigrationTargetVersion(req.TargetVersion)
	if apiErr != nil {
		return resolvedMigrationPlan{}, apiErr
	}
	migrationID, apiErr := resolveMigrationID(req.MigrationID)
	if apiErr != nil {
		return resolvedMigrationPlan{}, apiErr
	}
	m.mu.RLock()
	preservedName := m.records[nodeID].DisplayName
	m.mu.RUnlock()
	return resolvedMigrationPlan{
		migHub:               migHub,
		migrationID:          migrationID,
		targetVersion:        targetVersion,
		proxy:                strings.TrimSpace(req.Proxy),
		probeTimeout:         clampMigrationProbeTimeout(req.ProbeTimeout),
		enableAutostart:      req.EnableAutostart,
		expectedServiceIDs:   slices.Clone(req.ExpectedServiceIDs),
		preservedDisplayName: preservedName,
	}, nil
}

func normalizeMigrationTargetVersion(raw string) (string, *ApiError) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		candidate = strings.TrimPrefix(strings.TrimSpace(Version), "v")
	}
	candidate = strings.TrimPrefix(candidate, "v")
	parsed, ok := version.ParseSemver(candidate)
	if !ok || parsed.String() != candidate {
		return "", apiErrorWithDetail("invalid_request", "invalid target_version")
	}
	return candidate, nil
}

func resolveMigrationID(raw string) (string, *ApiError) {
	id := strings.TrimSpace(raw)
	if id == "" {
		var buf [12]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return "", Err("internal_error")
		}
		return "mig-" + hex.EncodeToString(buf[:]), nil
	}
	if !validMigrationID(id) {
		return "", apiErrorWithDetail("invalid_request", "invalid migration_id")
	}
	return id, nil
}

func validMigrationID(id string) bool {
	if len(id) < 1 || len(id) > maxMigrationIDLen {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool { return !isMigrationIDRune(r) }) == -1
}

func isMigrationIDRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-'
}

func clampMigrationProbeTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultMigrationProbeTimeout
	}
	return min(max(d, minMigrationProbeTimeout), maxMigrationProbeTimeout)
}

func (m *NodeManager) stageNodeMigration(ctx context.Context, nodeID string, plan resolvedMigrationPlan) (migrateStageAndProbeResp, *ApiError) {
	stageCtx, cancel := context.WithTimeout(ctx, nodeMigrationStageTimeout)
	defer cancel()
	params := migrateStageAndProbeParams{
		Action:        "stage_and_probe",
		MigrationID:   plan.migrationID,
		TargetVersion: plan.targetVersion,
		Proxy:         plan.proxy,
		ProbeTimeout:  plan.probeTimeout.Seconds(),
	}
	var resp migrateStageAndProbeResp
	if apiErr := m.call(stageCtx, nodeID, remote.MethodNodeMigrateRuntime, params, &resp); apiErr != nil {
		return migrateStageAndProbeResp{}, apiErr
	}
	return resp, nil
}

func (m *NodeManager) waitAndVerifyCandidate(
	ctx context.Context,
	nodeID string,
	plan resolvedMigrationPlan,
	expectedServices []string,
) (remote.CandidateInfo, *ApiError) {
	candidate, probeErr := m.pollMigrationCandidate(ctx, nodeID, plan)
	if probeErr != nil {
		m.abortAndRollbackMigration(ctx, nodeID, plan.migHub, plan.migrationID, probeErr.Code)
		return remote.CandidateInfo{}, probeErr
	}
	if missing := missingAdoptedServices(expectedServices, candidate.AdoptedServices); len(missing) > 0 {
		m.abortAndRollbackMigration(ctx, nodeID, plan.migHub, plan.migrationID, "service_adoption_mismatch")
		return remote.CandidateInfo{}, migrationServiceMismatchError(plan.migrationID, missing)
	}
	return candidate, nil
}

func (m *NodeManager) pollMigrationCandidate(ctx context.Context, nodeID string, plan resolvedMigrationPlan) (remote.CandidateInfo, *ApiError) {
	probeCtx, cancel := context.WithTimeout(ctx, plan.probeTimeout)
	defer cancel()
	for {
		cand, err := plan.migHub.CandidateReady(probeCtx, plan.migrationID)
		if err == nil {
			return validateReadyCandidate(nodeID, plan.migrationID, cand)
		}
		if terminalErr := candidateTerminalFailure(plan.migHub, plan.migrationID); terminalErr != nil {
			return remote.CandidateInfo{}, terminalErr
		}
		if !sleepContext(probeCtx, nodeMigrationPollInterval) {
			if errors.Is(ctx.Err(), context.Canceled) {
				return remote.CandidateInfo{}, Err("cancelled")
			}
			return remote.CandidateInfo{}, migrationProbeTimeoutError(plan.migrationID, err.Error())
		}
	}
}

func validateReadyCandidate(nodeID, migrationID string, cand remote.CandidateInfo) (remote.CandidateInfo, *ApiError) {
	if cand.NodeID != "" && cand.NodeID != nodeID {
		return remote.CandidateInfo{}, migrationProbeTimeoutError(migrationID, "candidate node mismatch")
	}
	if !cand.Connected || !cand.Probed {
		return remote.CandidateInfo{}, migrationProbeTimeoutError(migrationID, "candidate not ready")
	}
	return cand, nil
}

func candidateTerminalFailure(migHub remote.MigrationHub, migrationID string) *ApiError {
	status, exists := migHub.MigrationStatus(migrationID)
	if !exists || status.State == remote.MigrationStatePending || status.State == remote.MigrationStateCommitted {
		return nil
	}
	return migrationProbeTimeoutError(migrationID, cmp.Or(status.Reason, string(status.State)))
}

func mergeServiceIDs(groups ...[]string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, group := range groups {
		for _, raw := range group {
			id := strings.TrimSpace(raw)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

func missingAdoptedServices(expected []string, adopted []remote.AdoptedServiceInfo) []string {
	if len(expected) == 0 {
		return nil
	}
	adoptedPIDs := make(map[string]int64, len(adopted))
	for _, svc := range adopted {
		if svc.ServiceID != "" && svc.PID > 0 {
			adoptedPIDs[svc.ServiceID] = svc.PID
		}
	}
	var missing []string
	for _, id := range expected {
		if adoptedPIDs[id] <= 0 {
			missing = append(missing, id)
		}
	}
	return missing
}

func (m *NodeManager) switchNodeMigrationAutostart(
	ctx context.Context,
	nodeID string,
	plan resolvedMigrationPlan,
) (migrateSwitchAutostartResp, *ApiError) {
	switchCtx, cancel := context.WithTimeout(ctx, nodeMigrationSwitchTimeout)
	defer cancel()
	params := migrateSwitchAutostartParams{
		Action:          "switch_autostart",
		MigrationID:     plan.migrationID,
		EnableAutostart: plan.enableAutostart,
	}
	var resp migrateSwitchAutostartResp
	if apiErr := m.call(switchCtx, nodeID, remote.MethodNodeMigrateRuntime, params, &resp); apiErr != nil {
		_ = plan.migHub.AbortMigration(plan.migrationID)
		return migrateSwitchAutostartResp{}, apiErr
	}
	return resp, nil
}

func (m *NodeManager) commitNodeMigration(
	ctx context.Context,
	nodeID string,
	plan resolvedMigrationPlan,
	candidate remote.CandidateInfo,
	switchResp migrateSwitchAutostartResp,
) (NodeRuntimeMigrationResult, *ApiError) {
	if err := plan.migHub.CommitMigration(plan.migrationID); err != nil {
		m.rollbackV1Migration(ctx, nodeID, plan.migrationID, "hub_commit_failed")
		return NodeRuntimeMigrationResult{}, migrationHubError(plan.migrationID, err)
	}
	status, ok := plan.migHub.MigrationStatus(plan.migrationID)
	if !ok || status.State != remote.MigrationStateCommitted {
		return NodeRuntimeMigrationResult{}, apiErrorWithDetail(
			"node_migration_commit_failed",
			fmt.Sprintf("migration %s state is %q after commit", plan.migrationID, status.State),
		)
	}
	autostartMode := strings.TrimSpace(switchResp.Autostart.Mode)
	finalName := m.preserveNodeAfterMigration(nodeID, plan.preservedDisplayName, autostartMode)
	adopted := status.AdoptedServices
	if len(adopted) == 0 {
		adopted = candidate.AdoptedServices
	}
	return NodeRuntimeMigrationResult{
		MigrationID:          plan.migrationID,
		NodeID:               nodeID,
		TargetVersion:        plan.targetVersion,
		State:                status.State,
		AdoptedServices:      slices.Clone(adopted),
		AutostartMode:        autostartMode,
		PreservedDisplayName: finalName,
	}, nil
}

func (m *NodeManager) preserveNodeAfterMigration(nodeID, preservedDisplayName, autostartMode string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[nodeID]
	if !ok || rec.Revoked {
		return preservedDisplayName
	}
	if preservedDisplayName != "" {
		rec.DisplayName = preservedDisplayName
	}
	if autostartMode != "" {
		installed := autostartMode != "none"
		rec.AutostartInstalled = &installed
	}
	m.records[nodeID] = rec
	_ = m.persistLocked()
	return rec.DisplayName
}

func (m *NodeManager) abortAndRollbackMigration(
	ctx context.Context,
	nodeID string,
	migHub remote.MigrationHub,
	migrationID string,
	reason string,
) {
	_ = migHub.AbortMigration(migrationID)
	m.rollbackV1Migration(ctx, nodeID, migrationID, reason)
}

func (m *NodeManager) rollbackV1Migration(ctx context.Context, nodeID, migrationID, reason string) {
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nodeMigrationRollbackTimeout)
	defer cancel()
	_ = m.call(rbCtx, nodeID, remote.MethodNodeMigrateRuntime, migrateRollbackParams{
		Action:      "rollback",
		MigrationID: migrationID,
		Reason:      reason,
	}, nil)
}

func migrationProbeTimeoutError(migrationID, detail string) *ApiError {
	e := apiErrorWithDetail("node_migration_probe_timeout", detail)
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	e.Details["migration_id"] = migrationID
	return e
}

func migrationServiceMismatchError(migrationID string, missing []string) *ApiError {
	e := apiErrorWithDetail("node_migration_service_mismatch", "candidate did not adopt all running services")
	if e.Details == nil {
		e.Details = map[string]any{}
	}
	e.Details["migration_id"] = migrationID
	e.Details["missing_service_ids"] = slices.Clone(missing)
	return e
}

func migrationHubError(migrationID string, err error) *ApiError {
	var apiErr *ApiError
	switch {
	case errors.Is(err, remote.ErrMigrationPeerMismatch):
		apiErr = apiErrorWithDetail("node_migration_peer_mismatch", err.Error())
	case errors.Is(err, remote.ErrMigrationNotFound):
		apiErr = apiErrorWithDetail("node_migration_not_found", err.Error())
	case errors.Is(err, remote.ErrMigrationNotActive):
		apiErr = apiErrorWithDetail("node_migration_not_active", err.Error())
	case errors.Is(err, remote.ErrMigrationDuplicate):
		apiErr = apiErrorWithDetail("node_migration_duplicate", err.Error())
	default:
		apiErr = nodeEventError(err)
	}
	if apiErr.Details == nil {
		apiErr.Details = map[string]any{}
	}
	apiErr.Details["migration_id"] = migrationID
	return apiErr
}

func nodeManualUpgradeCommand(target string) string {
	return "uv tool install --python 3.15 --upgrade inferyard==" + strings.TrimPrefix(strings.TrimSpace(target), "v") + " && inferyard agent run"
}

func formatNodeUpgradeCallError(ctx context.Context, failure *ApiError, target string) *ApiError {
	if failure.Code == "cancelled" && ctx.Err() == nil {
		return Err("node_upgrade_timeout")
	}
	if failure.Code != "cli_upgrade_unsupported" {
		return failure
	}
	out := *failure
	out.Details = maps.Clone(failure.Details)
	if out.Details == nil {
		out.Details = map[string]any{}
	}
	out.Details["manual_command"] = nodeManualUpgradeCommand(target)
	return &out
}
