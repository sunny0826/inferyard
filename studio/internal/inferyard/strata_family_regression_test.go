package inferyard

import "testing"

func TestParseEngineDetectAcceptsCompleteStrataCandidate(t *testing.T) {
	raw := []byte(`{
		"definition":"local-engine-detect.v1",
		"candidates":[{
			"family":"strata",
			"executable":"/opt/strata/terminal/0.1.74/python/bin/python",
			"working_directory":"/opt/strata",
			"runtime_roots":["/opt/strata/terminal/0.1.74"],
			"models_root":null,
			"data_dir":"/opt/strata/Strata-data",
			"version":"0.1.74",
			"model_configs":["/opt/strata/install/strata-qwen4-35b-a3b-compact.json"],
			"label":"strata · 0.1.74"
		}],
		"model_requests_sent":0
	}`)

	parsed, err := ParseEngineDetect(raw)
	if err != nil {
		t.Fatalf("complete Strata detection was rejected: %v", err)
	}
	if len(parsed.Candidates) != 1 || parsed.Candidates[0].Family != StrataFamily {
		t.Fatalf("unexpected Strata candidates: %+v", parsed.Candidates)
	}
	if len(parsed.Candidates[0].ModelConfigs) != 1 {
		t.Fatalf("Strata model configs were not preserved: %+v", parsed.Candidates[0])
	}
}
