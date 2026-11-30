package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"inferyard/studio/internal/core"
	"inferyard/studio/internal/remote"
)

type linuxRealRun struct {
	t            *testing.T
	svc          *core.Service
	hub          remote.Hub
	workspace    string
	nodeID       string
	modelsRoot   string
	hasNvidiaGPU bool
	evidence     map[string]any
	dir          string
	failures     []string
}

func requireLinuxE2E(t *testing.T) {
	t.Helper()
	if strings.TrimSpace(os.Getenv("INFERYARD_LINUX_E2E")) != "1" {
		t.Skip("set INFERYARD_LINUX_E2E=1 to drive a real Linux node through the remote lifecycle")
	}
}

// TestRemoteNodeLinuxReal pairs a real Linux node with a headless Hub and records each lifecycle stage.
//
// Environment:
//   - INFERYARD_LINUX_HUB_PORT: Hub TCP/UDP port (default 48870, keeps a running Studio on 48860 untouched)
//   - INFERYARD_LINUX_EVIDENCE_DIR: writes ready.json (join parameters) and evidence.json
//   - INFERYARD_LINUX_JOIN_TIMEOUT: wait for the node to join and come online (default 20m)
//   - INFERYARD_LINUX_ENGINE_TIMEOUT: per-engine install timeout (default 30m)
//   - INFERYARD_E2E_ROOT: persist Hub CA and node records so later runs reuse the paired node
func TestRemoteNodeLinuxReal(t *testing.T) {
	requireLinuxE2E(t)
	if strings.TrimSpace(os.Getenv("INFERYARD_LINUX_E2E_FULL")) == "1" && strings.TrimSpace(os.Getenv("INFERYARD_LINUX_UPGRADE_TARGET")) == "" {
		t.Fatal("INFERYARD_LINUX_UPGRADE_TARGET is required when INFERYARD_LINUX_E2E_FULL=1")
	}
	port := strings.TrimSpace(os.Getenv("INFERYARD_LINUX_HUB_PORT"))
	if port == "" {
		port = "48870"
	}
	dir := strings.TrimSpace(os.Getenv("INFERYARD_LINUX_EVIDENCE_DIR"))
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	cliPath := ResolveCLI(t)
	env := NewEnv(t, cliPath)
	isolatedHome := filepath.Join(filepath.Dir(env.Settings), "home")
	if err := os.MkdirAll(isolatedHome, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", isolatedHome)
	if err := os.MkdirAll(env.Workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsRaw, err := json.MarshalIndent(map[string]string{
		"inferyard_path": cliPath,
		"workspace_root": env.Workspace,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(env.Settings, append(settingsRaw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	hubDir := filepath.Join(t.TempDir(), "hub")
	if root := strings.TrimSpace(os.Getenv("INFERYARD_E2E_ROOT")); root != "" {
		hubDir = filepath.Join(root, "hub")
	}
	hub, err := remote.NewHub(remote.HubConfig{
		DataDir: hubDir, ListenAddr: ":" + port, UDPJoinAddr: ":" + port, CLIVersion: core.Version,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.Options.RemoteHub = hub
	svc, err := core.New(context.Background(), env.Options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = svc.Shutdown(ctx)
	})
	effective := svc.Settings().Effective
	if effective.WorkspaceRoot == nil || filepath.Clean(*effective.WorkspaceRoot) != filepath.Clean(env.Workspace) {
		t.Fatalf("isolated workspace_root did not take effect: got %v want %q", effective.WorkspaceRoot, env.Workspace)
	}

	run := &linuxRealRun{
		t: t, svc: svc, hub: hub, workspace: env.Workspace, dir: dir,
		evidence: map[string]any{"hub_version": core.Version, "hub_workspace": env.Workspace}, failures: []string{},
	}
	defer run.writeEvidence()
	run.pair(port)
	run.device()
	run.cancelEngineInstall()
	run.installEngines()
	run.lifecycle()
	if len(run.failures) > 0 {
		t.Fatalf("linux real lifecycle failures:\n%s", strings.Join(run.failures, "\n"))
	}
}

func (r *linuxRealRun) record(stage string, value any) {
	r.evidence[stage] = value
	raw, _ := json.Marshal(value)
	r.t.Logf("E2E_STAGE:%s:%s", stage, raw)
}

func (r *linuxRealRun) fail(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	r.failures = append(r.failures, msg)
	r.t.Log("E2E_FAIL: " + msg)
}

func (r *linuxRealRun) fatal(format string, args ...any) {
	r.fail(format, args...)
	r.t.FailNow()
}

func (r *linuxRealRun) writeEvidence() {
	r.evidence["failures"] = r.failures
	raw, err := json.MarshalIndent(r.evidence, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(r.dir, "evidence.json"), append(raw, '\n'), 0o600)
	}
	if err != nil {
		r.t.Errorf("write evidence: %v", err)
	}
}

func (r *linuxRealRun) pair(port string) {
	t := r.t
	timeout := parseEnvDuration("INFERYARD_LINUX_JOIN_TIMEOUT", 20*time.Minute)
	for _, node := range r.svc.Nodes() {
		if node.Record.NodeID != core.LocalNodeID && !node.Record.Revoked && node.Record.Platform == "linux/amd64" {
			cachedRoot := strings.TrimSpace(node.Record.ModelsRoot)
			if r.fullMode() && cachedRoot != "" && !r.isIsolatedPath(cachedRoot) {
				continue
			}
			r.nodeID = node.Record.NodeID
			r.waitOnline(time.Now().Add(timeout), timeout)
			return
		}
	}
	session, apiErr := r.svc.StartNodePairing(context.Background(), remote.PairingSessionOptions{TTL: 30 * time.Minute})
	if apiErr != nil {
		r.fatal("StartNodePairing: %+v", apiErr)
	}
	var hubs []string
	for _, cand := range session.Candidates {
		if ip := net.ParseIP(cand.Host); ip != nil && ip.To4() != nil && !ip.IsLoopback() && !isFakeIPv4(ip) {
			hubs = append(hubs, net.JoinHostPort(cand.Host, port))
		}
	}
	ready := map[string]any{"code": session.Code, "ca_sha256": session.CASha256, "hubs": hubs, "expires_at": session.ExpiresAt}
	raw, _ := json.MarshalIndent(ready, "", "  ")
	if err := os.WriteFile(filepath.Join(r.dir, "ready.json"), append(raw, '\n'), 0o600); err != nil {
		r.fatal("write ready.json: %v", err)
	}
	t.Logf("E2E_READY:%s", raw)

	deadline := time.Now().Add(timeout)
	var request remote.PairingRequest
	for request.RequestID == "" && time.Now().Before(deadline) {
		if pending := r.svc.PendingPairingRequests(); len(pending) > 0 {
			request = pending[0]
		}
		time.Sleep(200 * time.Millisecond)
	}
	if request.RequestID == "" {
		r.fatal("no pairing request within %s", timeout)
	}
	r.record("pairing_request", request)
	if request.Platform != "linux/amd64" {
		r.fatal("pairing request from %s (%s), want linux/amd64", request.Hostname, request.Platform)
	}
	creds, apiErr := r.svc.DecideNodePairing(remote.PairingDecision{
		RequestID: request.RequestID, Option: remote.PairingApprove, DisplayName: "Linux-Real-E2E",
	})
	if apiErr != nil {
		r.fatal("DecideNodePairing: %+v", apiErr)
	}
	r.nodeID = creds.NodeID
	r.waitOnline(deadline, timeout)
}

func (r *linuxRealRun) waitOnline(deadline time.Time, timeout time.Duration) {
	for time.Now().Before(deadline) {
		if snap, err := r.svc.Node(r.nodeID); err == nil && snap.Online {
			r.record("node_record", snap.Record)
			if snap.Record.Platform != "linux/amd64" {
				r.fatal("node platform %q, want linux/amd64", snap.Record.Platform)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			roots, apiErr := r.svc.GetNodeModelRoots(ctx, r.nodeID)
			cancel()
			r.record("model_roots", map[string]any{"roots": roots, "error": apiErr})
			r.modelsRoot = strings.TrimSpace(roots.PrimaryRoot)
			if r.fullMode() {
				if apiErr != nil {
					r.fatal("GetNodeModelRoots failed: %+v", apiErr)
				}
				if !r.isIsolatedPath(r.modelsRoot) {
					r.fatal("node %s live primary model root %q is outside isolated prefix %q", r.nodeID, r.modelsRoot, r.isolatedPrefix())
				}
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	r.fatal("node %s did not come online within %s", r.nodeID, timeout)
}

func (r *linuxRealRun) device() {
	ctx := context.Background()
	device, apiErr := r.svc.RefreshNodeDevice(ctx, r.nodeID)
	if apiErr != nil {
		r.fail("RefreshNodeDevice: %+v", apiErr)
	} else {
		r.record("device_snapshot", json.RawMessage(device.Snapshot))
		var parsed struct {
			Hardware struct {
				GPU struct {
					Devices []struct {
						Vendor string `json:"vendor"`
					} `json:"devices"`
				} `json:"gpu"`
			} `json:"hardware"`
		}
		if json.Unmarshal(device.Snapshot, &parsed) == nil {
			for _, dev := range parsed.Hardware.GPU.Devices {
				if strings.EqualFold(strings.TrimSpace(dev.Vendor), "nvidia") {
					r.hasNvidiaGPU = true
				}
			}
		}
	}
	r.recordAssets("assets_initial")
}

func (r *linuxRealRun) recordAssets(stage string) core.Registry {
	if _, apiErr := r.svc.RefreshNodeAssets(context.Background(), r.nodeID); apiErr != nil {
		r.fail("RefreshNodeAssets(%s): %+v", stage, apiErr)
	}
	snap, err := r.svc.Node(r.nodeID)
	if err != nil {
		r.fail("Node(%s): %v", stage, err)
		return core.Registry{}
	}
	reg := core.ProjectNodeRegistry(snap)
	r.record(stage, map[string]any{"engines": reg.Engines, "models": reg.Models})
	return reg
}

func isActionableManagedVenvFailure(apiErr *core.ApiError) bool {
	if apiErr == nil {
		return false
	}
	code := strings.TrimSpace(apiErr.Code)
	switch code {
	case "", "remote_rpc_failed", "internal_error":
		return false
	}
	msg := strings.TrimSpace(apiErr.Message)
	if msg == "" {
		return false
	}
	lower := strings.ToLower(msg)
	switch lower {
	case "engine_install_failed", "download_failed", "remote_rpc_failed", "internal_error",
		"calledprocesserror", "worker exited", "io_error", "invalid_input", "preflight_blocked":
		return false
	}
	if strings.HasPrefix(lower, "exit ") {
		return false
	}
	if idx := strings.Index(msg, ":"); idx > 0 && strings.TrimSpace(msg[idx+1:]) == "" {
		return false
	}
	return true
}

func TestIsActionableManagedVenvFailure(t *testing.T) {
	cases := []struct {
		name string
		err  *core.ApiError
		want bool
	}{
		{"nil", nil, false},
		{"bare_exit_code", &core.ApiError{Code: "engine_install_failed", Message: "exit 1"}, false},
		{"init_io_error", &core.ApiError{Code: "engine_install_failed", Message: "io_error"}, false},
		{"init_invalid_input", &core.ApiError{Code: "engine_install_failed", Message: "invalid_input"}, false},
		{"init_preflight_blocked", &core.ApiError{Code: "engine_install_failed", Message: "preflight_blocked"}, false},
		{"uv_stderr_cause", &core.ApiError{Code: "engine_install_failed", Message: "No solution found for vllm==0.31.0"}, true},
		{"uv_missing", &core.ApiError{Code: "engine_install_failed", Message: "uv_not_found"}, true},
		{"download_failed_with_permission_detail", &core.ApiError{Code: "download_failed", Message: "PermissionError: [Errno 13] Permission denied"}, true},
		{"download_failed_generic", &core.ApiError{Code: "download_failed", Message: "download_failed"}, false},
		{"download_failed_empty_detail", &core.ApiError{Code: "download_failed", Message: "RuntimeError: "}, false},
		{"remote_rpc_failed", &core.ApiError{Code: "remote_rpc_failed", Message: "transport closed"}, false},
		{"internal_error", &core.ApiError{Code: "internal_error", Message: "RuntimeError"}, false},
	}
	for _, tc := range cases {
		if got := isActionableManagedVenvFailure(tc.err); got != tc.want {
			t.Errorf("%s: got %t, want %t (err=%+v)", tc.name, got, tc.want, tc.err)
		}
	}
}

func (r *linuxRealRun) installEngines() {
	catalog, apiErr := r.svc.EngineCatalogForNode(r.nodeID)
	if apiErr != nil {
		r.fail("EngineCatalogForNode: %+v", apiErr)
		return
	}
	snap, _ := r.svc.Node(r.nodeID)
	platform := snap.Record.Platform
	results := map[string]any{}
	installable, cudaAttempted, venvAttempted, venvActionableFailure := 0, false, false, false
	for _, family := range catalog {
		var builds []string
		for _, release := range family.Releases {
			for _, build := range release.Builds {
				builds = append(builds, fmt.Sprintf("%s/%s:%s", release.ID, build.ID, build.AcquireMode))
				if !build.CanDirectDownloadOn(platform) && !build.CanManagedVenvInstallOn(platform) {
					continue
				}
				installable++
				if family.ID == "llama-cpp" && strings.Contains(strings.ToLower(build.Variant+" "+build.Profile), "cuda") {
					cudaAttempted = true
				}
				if build.CanManagedVenvInstallOn(platform) {
					venvAttempted = true
				}
				res := r.installEngine(family, release, build, platform)
				if build.CanManagedVenvInstallOn(platform) && res["actionable_failure"] == true {
					venvActionableFailure = true
				}
				results[family.ID+"/"+release.ID+"/"+build.ID] = res
			}
		}
		results[family.ID+"/catalog"] = builds
	}
	r.record("engine_installs", results)
	if installable == 0 {
		r.fail("no installable engine build in catalog for %s", platform)
	}
	reg := r.recordAssets("assets_after_engines")
	if r.fullMode() {
		var hasCPU, hasCUDA, hasVenv bool
		for _, eng := range reg.Engines {
			if eng.Family == "llama-cpp" && strings.HasSuffix(eng.Distribution, "-cpu") {
				hasCPU = true
			}
			if eng.Family == "llama-cpp" && strings.HasSuffix(eng.Distribution, "-cuda") {
				hasCUDA = true
			}
			if eng.InstallMode == "managed_venv" {
				hasVenv = true
			}
		}
		if !hasCPU {
			r.fail("full mode requires a registered CPU llama-cpp engine")
		}
		if r.hasNvidiaGPU && (!cudaAttempted || !hasCUDA) {
			r.fail("NVIDIA node requires a registered CUDA llama-cpp build (attempted=%t registered=%t)", cudaAttempted, hasCUDA)
		}
		if !venvAttempted || (!hasVenv && !venvActionableFailure) {
			r.fail("full mode requires a managed_venv engine install or actionable failure (attempted=%t registered=%t actionable_failure=%t)", venvAttempted, hasVenv, venvActionableFailure)
		}
	}
}

func (r *linuxRealRun) installEngine(family core.EngineFamilyCatalog, release core.EngineRelease, build core.EnginePlatformBuild, platform string) map[string]any {
	req := core.NodeDownloadStartRequest{
		Kind: "engine", Title: family.Name + " · " + release.Version, Format: family.ModelFormat,
		Source: "github", SourceURL: build.PrimaryURL(), TotalBytes: build.TotalBytes(),
		Family: family.ID, ReleaseID: release.ID, BuildID: build.ID, TargetPlatform: platform,
		InstallMode: string(build.AcquireMode),
	}
	if family.ID == "llama-cpp" {
		variant := strings.ToLower(build.Variant + " " + build.Profile)
		if strings.Contains(variant, "cuda") {
			req.OutName = family.ID + "-" + release.ID + "-cuda"
		} else if platform == "linux/amd64" {
			req.OutName = family.ID + "-" + release.ID + "-cpu"
		}
	}
	dirName := req.OutName
	if dirName == "" {
		dirName = family.ID + "-" + release.ID
	}
	snap, _ := r.svc.Node(r.nodeID)
	for _, engine := range core.ProjectNodeRegistry(snap).Engines {
		if path.Base(strings.TrimRight(engine.DeletePath, "/")) == dirName {
			return map[string]any{"reused": engine.Name, "path": engine.DeletePath}
		}
	}
	started := time.Now()
	task, apiErr := r.svc.StartNodeDownload(context.Background(), r.nodeID, req)
	if apiErr != nil {
		r.fail("StartNodeDownload %s/%s: %+v", family.ID, build.ID, apiErr)
		return map[string]any{"start_error": apiErr}
	}
	timeout := parseEnvDuration("INFERYARD_LINUX_ENGINE_TIMEOUT", 30*time.Minute)
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(time.Second) {
		snap, err := r.svc.Node(r.nodeID)
		if err != nil {
			continue
		}
		for _, dl := range snap.Downloads {
			if dl.TaskID != task.TaskID || (dl.State != "done" && dl.State != "failed" && dl.State != "cancelled") {
				continue
			}
			result := map[string]any{"task": dl, "seconds": int(time.Since(started).Seconds())}
			if dl.State != "done" {
				if build.CanManagedVenvInstallOn(platform) && dl.State == "failed" && isActionableManagedVenvFailure(dl.Error) {
					result["actionable_failure"] = true
					return result
				}
				r.fail("engine %s/%s ended %s: %+v", family.ID, build.ID, dl.State, dl.Error)
				return result
			}
			result["registered"] = r.engineRegistered(dl.OutPath)
			if result["registered"] == "" {
				r.fail("engine %s/%s done but %q missing from node engines", family.ID, build.ID, dl.OutPath)
			}
			return result
		}
	}
	r.fail("engine %s/%s install timed out after %s", family.ID, build.ID, timeout)
	cancelCtx, cancel := r.cleanupContext()
	cancelled, apiErr := r.svc.CancelNodeDownload(cancelCtx, r.nodeID, task.TaskID)
	cancel()
	return map[string]any{"task_id": task.TaskID, "timeout": timeout.String(), "cancel": cancelled, "cancel_error": apiErr}
}

func (r *linuxRealRun) engineRegistered(outPath string) string {
	clean := strings.TrimRight(strings.TrimSpace(outPath), "/")
	if clean == "" {
		return ""
	}
	within := func(p string) bool { return p == clean || strings.HasPrefix(p, clean+"/") }
	for _, engine := range r.recordAssets("assets_after_" + path.Base(clean)).Engines {
		if within(engine.Path) || within(engine.DeletePath) {
			return engine.Name
		}
	}
	return ""
}
