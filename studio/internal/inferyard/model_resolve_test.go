package inferyard

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseModelResolveAcceptsHFMirrorDownloadURL(t *testing.T) {
	rev := strings.Repeat("a", 40)
	makePayload := func(pinnedURL, downloadURL string) []byte {
		return []byte(fmt.Sprintf(`{
			"command": "model resolve",
			"status": "resolved",
			"completeness": "complete",
			"run_id": null,
			"evidence_dir": null,
			"limitations": [],
			"details": {
				"definition": "model-resolve.v1",
				"platform": "huggingface",
				"repository": "org/repo",
				"revision": "%s",
				"path": "model.gguf",
				"pinned_url": "%s",
				"download_url": "%s",
				"filename": "model.gguf",
				"bytes": 12345,
				"already_pinned": false,
				"model_requests_sent": 0
			}
		}`, rev, pinnedURL, downloadURL))
	}

	pinned := fmt.Sprintf("https://huggingface.co/org/repo/blob/%s/model.gguf", rev)
	mirrorDL := fmt.Sprintf("https://hf-mirror.com/org/repo/resolve/%s/model.gguf", rev)
	got, err := ParseModelResolve(makePayload(pinned, mirrorDL))
	if err != nil {
		t.Fatalf("ParseModelResolve rejected hf-mirror download_url: %v", err)
	}
	if got.PinnedURL != pinned || got.DownloadURL != mirrorDL {
		t.Fatalf("unexpected resolved URLs: %+v", got)
	}

	// PinnedURL must still enforce canonical huggingface.co host.
	mirrorPinned := fmt.Sprintf("https://hf-mirror.com/org/repo/blob/%s/model.gguf", rev)
	if _, err := ParseModelResolve(makePayload(mirrorPinned, mirrorDL)); err == nil {
		t.Fatalf("expected ParseModelResolve to reject non-canonical pinned_url host")
	}
}
