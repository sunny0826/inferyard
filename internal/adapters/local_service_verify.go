package adapters

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"inferyard/internal/config"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

const (
	localBindingDefinition = "local-engine-binding.v1"
	localAssetCacheLimit   = 8
)

type fileStamp struct {
	path    string
	device  uint64
	inode   uint64
	size    int64
	mtimeNS int64
}

type cachedLocalAssets struct {
	runtime      map[string]any
	runtimeFiles []config.FileIdentity
	assetFiles   []config.FileIdentity
	fileStamps   []fileStamp
	parentStamps []fileStamp
}

var (
	localAssetCacheMu    sync.Mutex
	localAssetCacheOrder []string
	localAssetCache      = map[string]cachedLocalAssets{}
)

// VerifyBoundLocalService verifies the live local engine process, listener, workers,
// and assets against the frozen local-engine-binding.v1 artifact, matching
// cli/src/inferyard/platforms/local_engines/service.py:verify_bound_service.
func VerifyBoundLocalService(
	ctx context.Context,
	cfg map[string]any,
	boundFiles []config.FileIdentity,
) (map[string]any, error) {
	ep, _ := asMap(cfg["endpoint"])
	binding, _, err := config.ReadBoundJSON(ctx, stringVal(ep["binding_path"]), stringVal(ep["binding_sha256"]))
	if err != nil {
		return nil, err
	}
	if _, err := evidence.ValidateLocalBinding(binding, cfg); err != nil {
		return nil, err
	}
	for _, f := range boundFiles {
		if !f.Unchanged() {
			return nil, &evidence.PreflightError{Code: "local_engine_bound_file_changed"}
		}
	}
	eng, _ := asMap(cfg["engine"])
	if err := requireLocalFamilyPlatform(stringVal(eng["family"])); err != nil {
		return nil, err
	}
	runtimeDoc, err := loadCachedLocalAssets(ctx, cfg)
	if err != nil {
		return nil, err
	}
	current, err := bindLiveLocalService(ctx, cfg, runtimeDoc)
	if err != nil {
		return nil, err
	}
	if !evidence.ValuesEqual(current, binding) {
		return nil, &evidence.PreflightError{Code: "local_engine_bound_service_changed"}
	}
	svc, ok := asMap(current["service"])
	if !ok {
		return nil, &evidence.PreflightError{Code: "local_engine_bound_service_changed"}
	}
	return svc, nil
}

func requireLocalFamilyPlatform(family string) error {
	if strataFamilySet[family] || family == "llama-cpp" || family == "ninfer" {
		ok := (runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") ||
			(runtime.GOOS == "linux" && runtime.GOARCH == "amd64") ||
			(runtime.GOOS == "windows" && runtime.GOARCH == "amd64")
		if !ok {
			return &evidence.PreflightError{Code: "local_engine_platform_unsupported"}
		}
		return nil
	}
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		return &evidence.PreflightError{Code: "local_engine_requires_darwin_arm64"}
	}
	return nil
}

func bindLiveLocalService(ctx context.Context, cfg, runtimeDoc map[string]any) (map[string]any, error) {
	decl, _ := asMap(runtimeDoc["installation"])
	eng, _ := asMap(cfg["engine"])
	ep, _ := asMap(cfg["endpoint"])
	modelCfg, _ := asMap(cfg["model"])
	cond, _ := asMap(cfg["conditions"])

	pid64, _ := asStrictInt64(ep["server_pid"])
	pid := int(pid64)
	expTicks, _ := asStrictInt64(ep["process_start_ticks"])
	family := stringVal(eng["family"])
	ctxSize, _ := asStrictInt64(cond["context_size"])
	startupArgs, _ := stringSliceField(eng, "startup_args")

	snap, err := platforms.InspectLiveProcess(pid)
	if err != nil {
		return nil, mapBindErr(err)
	}
	if !snap.SameUser {
		return nil, &evidence.PreflightError{Code: "local_engine_service_user_mismatch"}
	}
	if snap.StartTicks != expTicks {
		return nil, &evidence.PreflightError{Code: "local_engine_pid_reused"}
	}
	declExe := stringVal(decl["executable"])
	declCWD := stringVal(decl["working_directory"])
	expectedCWD := stringVal(eng["working_directory"])
	if expectedCWD == "" {
		expectedCWD = declCWD
	}
	if err := engines.ValidateLocalStartup(engines.StartupValidationInput{
		Family:               family,
		ExpectedExecutable:   declExe,
		ExpectedCWD:          expectedCWD,
		DeclarationCWD:       declCWD,
		StartupArgs:          startupArgs,
		ModelPath:            stringVal(modelCfg["local_path"]),
		ContextSize:          int(ctxSize),
		PolystrataConfigPath: stringVal(eng["polystrata_config_path"]),
		Executable:           snap.Executable,
		Argv:                 snap.Argv,
		CWD:                  snap.CWD,
	}); err != nil {
		return nil, err
	}
	exeID, err := config.HashFile(ctx, snap.Executable, "")
	if err != nil {
		return nil, mapBindErr(err)
	}
	origin, address, port, err := ServiceOrigin(stringVal(ep["url"]), nil)
	if err != nil {
		return nil, mapBindErr(err)
	}
	ownerPID, rawListenerID, err := platforms.VerifyTCPListenerOwner(address, port, pid, runtime.GOOS == "windows")
	if err != nil {
		return nil, mapBindErr(err)
	}
	modelRes, err := evidence.ResolvePathStrict(stringVal(modelCfg["local_path"]))
	if err != nil {
		return nil, mapBindErr(err)
	}
	modelInfo, err := os.Stat(modelRes)
	if err != nil {
		return nil, &evidence.PreflightError{Code: "local_engine_service_unavailable"}
	}
	modelDev, modelIno, okDev := platforms.FileDeviceInode(modelRes)
	if !okDev || modelIno == 0 {
		return nil, &evidence.PreflightError{Code: "local_engine_service_unavailable"}
	}
	afterSnap, err := platforms.InspectLiveProcess(pid)
	if err != nil {
		return nil, mapBindErr(err)
	}
	if afterSnap.StartTicks != snap.StartTicks ||
		afterSnap.Executable != snap.Executable ||
		afterSnap.CWD != snap.CWD ||
		!slices.Equal(afterSnap.Argv, snap.Argv) {
		return nil, &evidence.PreflightError{Code: "local_engine_service_changed"}
	}
	workers, err := platforms.ObserveWorkerTree(pid)
	if err != nil {
		return nil, mapBindErr(err)
	}
	workersAny := make([]any, len(workers))
	for i, w := range workers {
		workersAny[i] = w
	}
	canonicalArgv := append([]string{declExe}, startupArgs...)
	listenerSource, listenerID := formatAdapterListenerIdentity(family, address, port, ownerPID, rawListenerID)
	modelSource := "verified_startup_file_identity"
	if modelInfo.IsDir() {
		modelSource = "verified_startup_directory_identity"
	}
	svc := map[string]any{
		"pid":               pid64,
		"start_ticks":       snap.StartTicks,
		"origin":            origin,
		"address":           address,
		"port":              int64(port),
		"executable_sha256": exeID.SHA256,
		"argv_sha256":       engines.CanonicalArgvSHA256(canonicalArgv),
		"cwd_sha256":        engines.CanonicalPathSHA256(snap.CWD),
		"listener_inode":    nil,
		"listener_identity": listenerID,
		"listener_source":   listenerSource,
		"model_binding": map[string]any{
			"engine": family,
			"path":   modelRes,
			"device": int64(modelDev),
			"inode":  int64(modelIno),
			"source": modelSource,
		},
		"workers": workersAny,
	}
	result := map[string]any{
		"schema_version":      int64(evidence.SchemaVersion),
		"definition":          localBindingDefinition,
		"installation_sha256": eng["installation_sha256"],
		"service":             svc,
	}
	if _, err := evidence.ValidateLocalBinding(result, cfg); err != nil {
		return nil, err
	}
	return result, nil
}

func formatAdapterListenerIdentity(family, address string, port, ownerPID int, rawListenerID string) (string, string) {
	if runtime.GOOS == "darwin" || (!strataFamilySet[family] && family != "llama-cpp") {
		return "lsof:TCP:LISTEN:pid", fmt.Sprintf("macos:tcp:%s:%d:pid:%d", address, port, ownerPID)
	}
	return "psutil:TCP:LISTEN:pid", rawListenerID
}

func mapBindErr(err error) error {
	var pf *evidence.PreflightError
	if errors.As(err, &pf) {
		return err
	}
	return &evidence.PreflightError{Code: "local_engine_service_unavailable"}
}

func localAssetCacheKey(cfg map[string]any) string {
	eng, _ := asMap(cfg["engine"])
	model, _ := asMap(cfg["model"])
	cond, _ := asMap(cfg["conditions"])
	ctxSize, _ := asStrictInt64(cond["context_size"])
	env, _ := asMap(eng["environment"])
	envKeys := make([]string, 0, len(env))
	for k := range env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	var b strings.Builder
	for _, part := range []string{
		stringVal(eng["family"]),
		stringVal(eng["installation_path"]),
		stringVal(eng["installation_sha256"]),
		stringVal(eng["polystrata_config_path"]),
		stringVal(eng["polystrata_config_sha256"]),
		stringVal(model["local_path"]),
		stringVal(model["kind"]),
		stringVal(model["template_path"]),
		stringVal(model["template_sha256"]),
		strconv.FormatInt(ctxSize, 10),
	} {
		b.WriteString(part)
		b.WriteByte('\x00')
	}
	for _, k := range envKeys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(stringVal(env[k]))
		b.WriteByte('\x00')
	}
	return b.String()
}

func statFileStamp(p string) (fileStamp, bool) {
	info, err := os.Stat(p)
	if err != nil {
		return fileStamp{}, false
	}
	dev, ino, _ := platforms.FileDeviceInode(p)
	return fileStamp{path: p, device: dev, inode: ino, size: info.Size(), mtimeNS: info.ModTime().UnixNano()}, true
}

func buildStampGroups(identities []config.FileIdentity) ([]fileStamp, []fileStamp, bool) {
	files := make([]fileStamp, 0, len(identities))
	parentSet := map[string]struct{}{}
	for _, item := range identities {
		st, ok := statFileStamp(item.Path)
		if !ok {
			return nil, nil, false
		}
		files = append(files, st)
		parentSet[filepath.Dir(item.Path)] = struct{}{}
	}
	parentPaths := make([]string, 0, len(parentSet))
	for p := range parentSet {
		parentPaths = append(parentPaths, p)
	}
	sort.Strings(parentPaths)
	parents := make([]fileStamp, 0, len(parentPaths))
	for _, p := range parentPaths {
		st, ok := statFileStamp(p)
		if !ok {
			return nil, nil, false
		}
		parents = append(parents, st)
	}
	return files, parents, true
}

func stampsUnchanged(files, parents []fileStamp) bool {
	if len(files) == 0 && len(parents) == 0 {
		return false
	}
	for _, st := range files {
		cur, ok := statFileStamp(st.path)
		if !ok || cur != st {
			return false
		}
	}
	for _, st := range parents {
		cur, ok := statFileStamp(st.path)
		if !ok || cur != st {
			return false
		}
	}
	return true
}

func loadCachedLocalAssets(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	key := localAssetCacheKey(cfg)
	localAssetCacheMu.Lock()
	cached, ok := localAssetCache[key]
	localAssetCacheMu.Unlock()
	if ok && stampsUnchanged(cached.fileStamps, cached.parentStamps) {
		return cached.runtime, nil
	}
	runtimeDoc, runtimeFiles, assetFiles, err := config.InspectLocalAssets(ctx, cfg)
	if err != nil {
		return nil, err
	}
	allIDs := append(append([]config.FileIdentity(nil), runtimeFiles...), assetFiles...)
	unchanged := true
	for _, id := range allIDs {
		if !id.Unchanged() {
			unchanged = false
			break
		}
	}
	if unchanged {
		if fs, ps, stOK := buildStampGroups(allIDs); stOK {
			localAssetCacheMu.Lock()
			if _, exists := localAssetCache[key]; !exists {
				localAssetCacheOrder = append(localAssetCacheOrder, key)
			}
			localAssetCache[key] = cachedLocalAssets{
				runtime:      runtimeDoc,
				runtimeFiles: runtimeFiles,
				assetFiles:   assetFiles,
				fileStamps:   fs,
				parentStamps: ps,
			}
			for len(localAssetCacheOrder) > localAssetCacheLimit {
				evict := localAssetCacheOrder[0]
				localAssetCacheOrder = localAssetCacheOrder[1:]
				delete(localAssetCache, evict)
			}
			localAssetCacheMu.Unlock()
		}
	}
	return runtimeDoc, nil
}
