package inferyard

import "testing"

func TestParseAssetScanEngineMetadata(t *testing.T) {
	raw := []byte(`{
		"definition": "asset-scan.v1",
		"models": [],
		"engines": [
			{
				"path": "/opt/engines/llama-cpp-b8508/llama-server",
				"receipt": "/opt/engines/llama-cpp-b8508/engine-prepare.json",
				"family": "llama-cpp",
				"version": "b8508",
				"distribution": "b8508-cuda",
				"install_mode": "binary",
				"managed": true,
				"deletable": true,
				"modified_ns": 1764400000000000000
			}
		],
		"model_requests_sent": 0
	}`)
	scan, err := ParseAssetScan(raw)
	if err != nil {
		t.Fatalf("ParseAssetScan returned error: %v", err)
	}
	if len(scan.Engines) != 1 {
		t.Fatalf("expected 1 engine, got %d", len(scan.Engines))
	}
	eng := scan.Engines[0]
	if eng.Family != "llama-cpp" || eng.Version != "b8508" || eng.Distribution != "b8508-cuda" || eng.InstallMode != "binary" {
		t.Fatalf("unexpected engine metadata: %+v", eng)
	}
	if eng.Managed == nil || !*eng.Managed || eng.Deletable == nil || !*eng.Deletable {
		t.Fatalf("expected managed and deletable true: %+v", eng)
	}
}

func TestParseAssetScanEngineBackwardCompatible(t *testing.T) {
	raw := []byte(`{
		"definition": "asset-scan.v1",
		"models": [],
		"engines": [
			{"path": "/usr/local/bin/llama-server", "receipt": null, "modified_ns": 123}
		],
		"model_requests_sent": 0
	}`)
	scan, err := ParseAssetScan(raw)
	if err != nil {
		t.Fatalf("ParseAssetScan legacy payload failed: %v", err)
	}
	if len(scan.Engines) != 1 || scan.Engines[0].Managed != nil {
		t.Fatalf("unexpected legacy engine decode: %+v", scan.Engines)
	}
}

func TestParseAssetScanModelDeletable(t *testing.T) {
	raw := []byte(`{"definition":"asset-scan.v1","engines":[],"model_requests_sent":0,"models":[
		{"path":"C:\\old\\models\\a.gguf","format":"gguf","available":true,"deletable":true},
		{"path":"E:\\linked\\b.gguf","format":"gguf","available":true,"deletable":false},
		{"path":"D:\\AI\\models\\c.gguf","format":"gguf","available":true}]}`)
	scan, err := ParseAssetScan(raw)
	if err != nil || len(scan.Models) != 3 {
		t.Fatalf("ParseAssetScan = %+v, %v", scan, err)
	}
	if m := scan.Models; m[0].Deletable == nil || !*m[0].Deletable || m[1].Deletable == nil || *m[1].Deletable || m[2].Deletable != nil {
		t.Fatalf("unexpected deletable values: %+v", m)
	}
	bad := []byte(`{"definition":"asset-scan.v1","engines":[],"model_requests_sent":0,"models":[
		{"path":"/m/a.gguf","format":"gguf","available":true,"deletable":null}]}`)
	if _, err := ParseAssetScan(bad); err == nil {
		t.Fatal("null deletable accepted")
	}
}
