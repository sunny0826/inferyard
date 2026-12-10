package remotenode

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

func mustWriteFile(t *testing.T, path string, data []byte, perm os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, perm); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeServicePlanTestGGUF(t *testing.T, path, name, arch string, ctxLen uint32) string {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("GGUF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(3))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(12))
	_ = binary.Write(&buf, binary.LittleEndian, uint64(5))
	writeStr := func(k, v string) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(8))
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(v)))
		buf.WriteString(v)
	}
	writeU32 := func(k string, v uint32) {
		_ = binary.Write(&buf, binary.LittleEndian, uint64(len(k)))
		buf.WriteString(k)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(4))
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	writeStr("general.name", name)
	writeStr("general.architecture", arch)
	writeU32(arch+".context_length", ctxLen)
	writeU32(arch+".block_count", 8)
	writeStr("tokenizer.chat_template", "{{ messages }}")
	return mustWriteFile(t, path, buf.Bytes(), 0o644)
}

func assertFlagValue(t *testing.T, argv []string, flag, want string) {
	t.Helper()
	if idx := slices.Index(argv, flag); idx < 0 || idx+1 >= len(argv) || argv[idx+1] != want {
		t.Fatalf("expected %s %s in argv %v", flag, want, argv)
	}
}

func newTestAgentWithoutPython(t *testing.T) *Agent {
	t.Helper()
	isolatePureGoNoPythonEnv(t)
	h := startPairedHubHarness(t)
	missingPy := filepath.Join(t.TempDir(), "nonexistent-python")
	if _, err := ResolvePythonExecutable(PythonExecOptions{
		StateDir: h.stateDir, PythonExecutable: missingPy,
	}); !errors.Is(err, ErrPythonRuntimeUnavailable) {
		t.Fatalf("expected ErrPythonRuntimeUnavailable, got %v", err)
	}
	agent, err := NewAgent(AgentOptions{StateDir: h.stateDir, PythonExecutable: missingPy})
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	t.Cleanup(func() { agent.services.Close() })
	return agent
}

func TestServicePlanCommunityGGUFZeroPython(t *testing.T) {
	agent := newTestAgentWithoutPython(t)
	tmp := t.TempDir()

	engDir := filepath.Join(tmp, "llama-cpp-pkg")
	binName := "llama-server"
	if runtime.GOOS == "windows" {
		binName = "llama-server.exe"
	}
	mustWriteFile(t, filepath.Join(engDir, "engine", binName), []byte("bin"), 0o755)
	model := writeServicePlanTestGGUF(t, filepath.Join(tmp, "demo.gguf"), "Demo-Qwen", "qwen3", 32768)
	svcDir := filepath.Join(tmp, "svc-community")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}

	plan, rpcErr := agent.services.prepareServicePlan(context.Background(), map[string]any{
		"engine_path":  engDir,
		"model_path":   model,
		"context_size": json.Number("4096"),
		"lan_access":   true,
		"gpu_layers":   json.Number("24"),
		"threads":      json.Number("6"),
		"extra_args":   []any{" --flash-attn ", "-ctk", "q8_0"},
	}, svcDir, 49101)
	if rpcErr != nil {
		t.Fatalf("prepareServicePlan community: %+v", rpcErr)
	}
	if plan.EndpointURL != "http://0.0.0.0:49101" || plan.Family != "llama-cpp" || plan.Engine != "llama-cpp" ||
		plan.Adapter != "prism_llama_server_v1" || plan.EnginePath != engDir || plan.WorkingDirectory == "" {
		t.Fatalf("unexpected community plan metadata: %+v", plan)
	}
	if plan.ContextSize == nil || *plan.ContextSize != 4096 || !slices.Equal(plan.ExtraArgs, []string{"--flash-attn", "-ctk", "q8_0"}) {
		t.Fatalf("unexpected context/extra_args: ctx=%v extra=%v", plan.ContextSize, plan.ExtraArgs)
	}
	assertFlagValue(t, plan.Argv, "--host", "0.0.0.0")
	assertFlagValue(t, plan.Argv, "--port", "49101")
	assertFlagValue(t, plan.Argv, "--n-gpu-layers", "24")
	assertFlagValue(t, plan.Argv, "--threads", "6")
	assertFlagValue(t, plan.Argv, "-ctk", "q8_0")
	assertFlagValue(t, plan.Argv, "--alias", "Demo-Qwen")
	if !slices.Contains(plan.Argv, "--flash-attn") {
		t.Fatalf("expected --flash-attn in argv %v", plan.Argv)
	}
	var cmdArgv []string
	if err := json.Unmarshal(plan.Command, &cmdArgv); err != nil || !slices.Equal(cmdArgv, plan.Argv) {
		t.Fatalf("command=%v mismatch argv=%v (err=%v)", cmdArgv, plan.Argv, err)
	}
	planDoc, err := readExistingJSONMap(filepath.Join(svcDir, "serve-plan.json"))
	if err != nil || fmt.Sprint(planDoc["schema_version"]) != "3" || planDoc["adapter"] != "prism_llama_server_v1" {
		t.Fatalf("unexpected serve-plan.json: %+v err=%v", planDoc, err)
	}
}

func TestServicePlanLocalInstallationStartAndPolystrataLAN(t *testing.T) {
	agent := newTestAgentWithoutPython(t)
	tmp := t.TempDir()

	// 1. Local llama-cpp installation launched end-to-end via handleServiceStart with zero Python.
	model := writeServicePlanTestGGUF(t, filepath.Join(tmp, "local.gguf"), "Local-Qwen", "qwen3", 16384)
	instDir := filepath.Join(tmp, "inst-llama")
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		t.Fatal(err)
	}
	instPath := filepath.Join(instDir, "installation.json")
	if err := writeAtomicPrivateJSON(instPath, map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1",
		"family": "llama-cpp", "executable": os.Args[0], "working_directory": instDir,
		"environment": map[string]string{sleepHelperEnv: "1", "INFERYARD_TEST_ENV": "custom-ok"},
	}); err != nil {
		t.Fatal(err)
	}

	rawStart, err := json.Marshal(map[string]any{
		"service_id": "svc-go-local", "installation": instPath, "model_path": model,
		"context_size": 4096, "gpu_layers": -1, "threads": 4,
		"extra_args": []string{"-fa", "on"}, "ready_timeout": 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	resAny, rpcErr := agent.handleServiceStart(context.Background(), rawStart)
	if rpcErr != nil {
		t.Fatalf("handleServiceStart zero Python: %+v", rpcErr)
	}
	rec := resAny.(ServiceRecord)
	t.Cleanup(func() { _, _ = agent.StopService(context.Background(), rec.ServiceID, 2*time.Second) })
	if rec.ServiceID != "svc-go-local" || rec.PID <= 0 || rec.Port <= 0 ||
		rec.Family != "llama-cpp" || rec.Adapter != "local_openai_v1" || rec.EnginePath != instPath {
		t.Fatalf("unexpected ServiceRecord: %+v", rec)
	}
	if rec.ContextSize == nil || *rec.ContextSize != 4096 || rec.GPULayers == nil || *rec.GPULayers != -1 ||
		rec.Threads == nil || *rec.Threads != 4 || !slices.Equal(rec.ExtraArgs, []string{"-fa", "on"}) {
		t.Fatalf("unexpected params on ServiceRecord: %+v", rec)
	}
	var cmdArgv []string
	if err := json.Unmarshal(rec.Command, &cmdArgv); err != nil {
		t.Fatalf("unmarshal command: %v", err)
	}
	assertFlagValue(t, cmdArgv, "--n-gpu-layers", "-1")
	assertFlagValue(t, cmdArgv, "--threads", "4")
	assertFlagValue(t, cmdArgv, "-fa", "on")
	if _, err := os.Stat(filepath.Join(agent.StateDir(), servicesDirName, "svc-go-local", "serve-plan.json")); err != nil {
		t.Fatalf("missing serve-plan.json: %v", err)
	}
	if stopped, stopErr := agent.StopService(context.Background(), "svc-go-local", 2*time.Second); stopErr != nil || stopped.Status != "stopped" {
		t.Fatalf("StopService = (%+v, %v), want stopped", stopped, stopErr)
	}

	// 2. PolyStrata local installation with lan_access=true rewrites polystrata-lan-config.json and --host.
	polyRoot := filepath.Join(tmp, "polystrata-v0.2.20")
	pyRel, polyBin, strataBin := filepath.Join(".venv", "bin", "python"), "strata-poly", "strata"
	if runtime.GOOS == "windows" {
		pyRel, polyBin, strataBin = filepath.Join(".venv", "Scripts", "python.exe"), "strata-poly.exe", "strata.exe"
	}
	pyExe := mustWriteFile(t, filepath.Join(polyRoot, pyRel), []byte("stub\n"), 0o755)
	mustWriteFile(t, filepath.Join(polyRoot, ".venv", "pyvenv.cfg"), []byte("home=/usr\n"), 0o644)
	mustWriteFile(t, filepath.Join(polyRoot, "terminal", "serve", "server.py"), []byte("#\n"), 0o644)
	mustWriteFile(t, filepath.Join(polyRoot, "terminal", "setup.py"), []byte("#\n"), 0o644)
	mustWriteFile(t, filepath.Join(polyRoot, "terminal", "engine-poly", polyBin), []byte("bin"), 0o755)
	mustWriteFile(t, filepath.Join(polyRoot, "terminal", "engine", strataBin), []byte("bin"), 0o755)

	polyInst := filepath.Join(polyRoot, "installation.json")
	if err := writeAtomicPrivateJSON(polyInst, map[string]any{
		"schema_version": 3, "definition": "local-engine-installation.v1",
		"family": "polystrata", "executable": pyExe, "working_directory": polyRoot,
		"runtime_roots": []string{filepath.Join(polyRoot, "terminal", "engine-poly"), filepath.Join(polyRoot, "terminal", "engine")},
		"environment":   map[string]string{"POLY_FLAG": "yes"},
	}); err != nil {
		t.Fatal(err)
	}
	gemma := writeServicePlanTestGGUF(t, filepath.Join(tmp, "models", "gemma4.gguf"), "Gemma4-LAN", "gemma4", 16384)
	polySvcDir := filepath.Join(tmp, "svc-poly")
	if err := os.MkdirAll(polySvcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	polyPlan, rpcErr := agent.services.prepareServicePlan(context.Background(), map[string]any{
		"installation": polyInst, "model_path": gemma, "context_size": 4096, "lan_access": true,
	}, polySvcDir, 49102)
	if rpcErr != nil {
		t.Fatalf("prepareServicePlan polystrata lan: %+v", rpcErr)
	}
	if polyPlan.Family != "polystrata" || polyPlan.Adapter != "local_openai_v1" ||
		polyPlan.EndpointURL != "http://0.0.0.0:49102" || polyPlan.Environment["POLY_FLAG"] != "yes" {
		t.Fatalf("unexpected polystrata plan: %+v", polyPlan)
	}
	lanCfgPath := filepath.Join(polySvcDir, "polystrata-lan-config.json")
	if lanDoc, err := readExistingJSONMap(lanCfgPath); err != nil || lanDoc["host"] != "0.0.0.0" {
		t.Fatalf("expected polystrata-lan-config.json host=0.0.0.0, got %+v err=%v", lanDoc, err)
	}
	assertFlagValue(t, polyPlan.Argv, "--config", lanCfgPath)
	assertFlagValue(t, polyPlan.Argv, "--host", "0.0.0.0")
}

func TestServicePlanExtraArgsValidationAndCommandRedaction(t *testing.T) {
	agent := newTestAgentWithoutPython(t)
	tmp := t.TempDir()
	svcDir := filepath.Join(tmp, "svc-args")
	if err := os.MkdirAll(svcDir, 0o700); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		extraArgs any
		wantMsg   string
	}{
		{"host non-loopback", []string{"--host", "0.0.0.0"}, "engine_host_not_loopback"},
		{"api key", []string{"--api-key=secret"}, "engine_credentials_forbidden"},
		{"hf token", []string{"--hf-token", "hf_1234567890"}, "engine_credentials_forbidden"},
		{"url creds", []string{"--proxy=https://user:pass@proxy.local:8080"}, "engine_credentials_forbidden"},
		{"forbidden port", []string{"--port", "9999"}, "invalid_extra_args"},
		{"forbidden ctx", []string{"-c", "4096"}, "invalid_extra_args"},
		{"blank item", []string{"   "}, "invalid_extra_args"},
		{"non-list type", "--flash-attn", "invalid_extra_args"},
		{"non-string element", []any{"--flash-attn", 123}, "invalid_extra_args"},
		{"over 32 items", make([]string, 33), "invalid_extra_args"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rpcErr := agent.services.prepareServicePlan(context.Background(), map[string]any{
				"model_path": filepath.Join(tmp, "unused.gguf"), "extra_args": tc.extraArgs,
			}, svcDir, 49103)
			if rpcErr == nil || rpcErr.Code != "invalid_params" || rpcErr.Message != tc.wantMsg {
				t.Fatalf("case %s: got %+v, want invalid_params/%s", tc.name, rpcErr, tc.wantMsg)
			}
		})
	}
	if got := string(encodeDisplayCommand([]string{"llama-server", "--api-key=secret"})); got != "null" {
		t.Fatalf("expected redacted command null, got %s", got)
	}
	if got := string(encodeDisplayCommand([]string{"llama-server", "--metrics"})); got != `["llama-server","--metrics"]` {
		t.Fatalf("unexpected clean command: %s", got)
	}
}

func TestServicePlanErrorsReceiptsContextDetailsAndCancel(t *testing.T) {
	agent := newTestAgentWithoutPython(t)
	tmp := t.TempDir()
	model := writeServicePlanTestGGUF(t, filepath.Join(tmp, "small.gguf"), "Small", "qwen3", 8192)
	binPath := mustWriteFile(t, filepath.Join(tmp, "llama-server"), []byte("bin"), 0o755)

	// 1. Missing model returns invalid_params.
	if _, rpcErr := agent.services.Start(context.Background(), map[string]any{
		"service_id": "svc-no-model", "engine_path": binPath,
	}); rpcErr == nil || rpcErr.Code != "invalid_params" {
		t.Fatalf("expected invalid_params for missing model, got %+v", rpcErr)
	}

	// 2. Missing engine binary returns invalid_input and cleans up serviceDir.
	if _, rpcErr := agent.services.Start(context.Background(), map[string]any{
		"service_id": "svc-missing-bin", "engine_path": filepath.Join(tmp, "missing-bin"), "model_path": model,
	}); rpcErr == nil || rpcErr.Code != "invalid_input" {
		t.Fatalf("expected invalid_input for missing binary, got %+v", rpcErr)
	}
	if _, err := os.Stat(filepath.Join(agent.StateDir(), servicesDirName, "svc-missing-bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected failed service dir cleaned up, err=%v", err)
	}

	// 3. Explicit and sibling corrupt runtime-receipt.json return runtime_receipt_invalid.
	badReceipt := mustWriteFile(t, filepath.Join(tmp, "bad-receipt.json"), []byte("{not-json"), 0o600)
	if _, rpcErr := agent.services.Start(context.Background(), map[string]any{
		"service_id": "svc-bad-receipt", "runtime_receipt": badReceipt, "model_path": model,
	}); rpcErr == nil || rpcErr.Code != "runtime_receipt_invalid" {
		t.Fatalf("expected runtime_receipt_invalid for explicit bad receipt, got %+v", rpcErr)
	}
	recDir := filepath.Join(tmp, "receipt-pkg")
	recBin := mustWriteFile(t, filepath.Join(recDir, "engine", "llama-server"), []byte("bin"), 0o755)
	mustWriteFile(t, filepath.Join(recDir, "runtime-receipt.json"), []byte("{}"), 0o600)
	if _, rpcErr := agent.services.Start(context.Background(), map[string]any{
		"service_id": "svc-sibling-receipt", "engine_path": recBin, "model_path": model,
	}); rpcErr == nil || rpcErr.Code != "runtime_receipt_invalid" {
		t.Fatalf("expected runtime_receipt_invalid for sibling receipt, got %+v", rpcErr)
	}

	// 4. Context size exceeding model max preserves model_context_unsupported + scalar details.
	_, ctxErr := agent.services.Start(context.Background(), map[string]any{
		"service_id": "svc-ctx-too-big", "engine_path": binPath, "model_path": model, "context_size": 65536,
	})
	if ctxErr == nil || ctxErr.Code != "model_context_unsupported" ||
		ctxErr.Details["requested_context_size"] != 65536 || ctxErr.Details["max_context_size"] != 8192 {
		t.Fatalf("expected model_context_unsupported with details, got %+v", ctxErr)
	}

	// 5. Cancelled context returns cancelled and cleans up service slot.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, rpcErr := agent.services.Start(cctx, map[string]any{
		"service_id": "svc-cancelled", "engine_path": binPath, "model_path": model,
	}); rpcErr == nil || rpcErr.Code != "cancelled" {
		t.Fatalf("expected cancelled RPCError, got %+v", rpcErr)
	}
	if _, err := os.Stat(filepath.Join(agent.StateDir(), servicesDirName, "svc-cancelled")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected cancelled service dir cleaned up, err=%v", err)
	}
}
