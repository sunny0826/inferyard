package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

type stagedBonsai struct {
	EngineDir        string   `json:"engine_dir"`
	EngineBin        string   `json:"engine_bin"`
	ChosenModelPath  string   `json:"chosen_model_path"`
	ChosenModelName  string   `json:"chosen_model_name"`
	ChosenSourceJSON string   `json:"chosen_source_json"`
	AllModels        []string `json:"all_models"`
}

type stagedPolystrata struct {
	InstPath   string `json:"inst_path"`
	WorkDir    string `json:"work_dir"`
	DataDir    string `json:"data_dir"`
	ChosenPath string `json:"chosen_path"`
}

func resolvePythonForStager(t *testing.T, cliPath string) string {
	t.Helper()
	cliDir := filepath.Dir(cliPath)
	names := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		names = []string{"python.exe", "python3.exe"}
	}
	for _, dir := range []string{
		cliDir,
		filepath.Join(repoRoot(t), "cli", ".venv", "bin"),
		filepath.Join(repoRoot(t), "cli", ".venv", "Scripts"),
	} {
		for _, name := range names {
			cand := filepath.Join(dir, name)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Fatal("python interpreter required to invoke studio/tests/ui stager scripts")
	return ""
}

func runPythonStager(t *testing.T, cliPath, scriptName, workspace, realHome string, out any) {
	t.Helper()
	py := resolvePythonForStager(t, cliPath)
	script := filepath.Join(repoRoot(t), "studio", "tests", "ui", scriptName)
	snapPath := filepath.Join(t.TempDir(), scriptName+".snapshot.json")
	args := []string{script, "--workspace", workspace, "--snapshot-out", snapPath}
	if realHome != "" {
		args = append(args, "--home", realHome)
	}
	cmd := exec.Command(py, args...)
	rawOut, err := cmd.Output()
	if err != nil {
		var stderr string
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("python stager %s failed: %v\nstdout: %s\nstderr: %s", scriptName, err, string(rawOut), stderr)
	}
	if err := json.Unmarshal(rawOut, out); err != nil {
		t.Fatalf("decode stager %s output %q: %v", scriptName, string(rawOut), err)
	}
	t.Cleanup(func() {
		if verifyOut, vErr := exec.Command(py, script, "--verify", snapPath).CombinedOutput(); vErr != nil {
			t.Errorf("host immutability verification (%s) failed: %v\n%s", scriptName, vErr, string(verifyOut))
		}
	})
}

func stageLocalBonsai(t *testing.T, cliPath, realHome, workspace string) stagedBonsai {
	t.Helper()
	var staged stagedBonsai
	runPythonStager(t, cliPath, "bonsai_stage.py", workspace, realHome, &staged)
	t.Logf("staged local Bonsai models (%d total, primary=%s) and engine=%s", len(staged.AllModels), staged.ChosenModelName, staged.EngineBin)
	return staged
}

func stageLocalPolystrata(t *testing.T, cliPath, workspace string) stagedPolystrata {
	t.Helper()
	var staged stagedPolystrata
	runPythonStager(t, cliPath, "polystrata_stage.py", workspace, "", &staged)
	t.Logf("staged smallest local PolyStrata model config: %s", filepath.Base(staged.ChosenPath))
	return staged
}
