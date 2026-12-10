package analysis

// VerifyRun performs full offline verification of a trial run directory matching
// cli/src/inferyard/application/verification.py:execute_raw (kind == "run").
func VerifyRun(root string) (RunVerifyResult, error) {
	data, err := ReadTrial(root, ReadTrialOptions{AllowUnsealed: true})
	if err != nil {
		return RunVerifyResult{}, err
	}
	sealed := data.Manifest != nil
	integrity := "unsealed"
	status := "partial"
	exitCode := 3
	if sealed {
		integrity = "sealed"
		status = "verified"
		exitCode = 0
	}
	completeness := asString(data.Summary["completeness"])
	details := map[string]any{
		"verified":               sealed,
		"sealed":                 sealed,
		"integrity":              integrity,
		"semantic_validation":    true,
		"execution_completeness": completeness,
		"stop_reason":            data.Summary["stop_reason"],
		"run_id":                 data.Run["run_id"],
		"summary":                data.Summary,
		"requests":               nonNilMapSlice(data.Requests),
		"artifact_type":          "run",
	}
	return RunVerifyResult{
		ExitCode:     exitCode,
		Status:       status,
		Completeness: completeness,
		Limitations:  []string{},
		Details:      details,
	}, nil
}
