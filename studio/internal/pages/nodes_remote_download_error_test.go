package pages

import (
	"strings"
	"testing"

	"inferyard/studio/internal/core"
)

func TestRemoteDownloadErrorTextLocalizesCodeAndKeepsDetail(t *testing.T) {
	withDetail := remoteDownloadErrorText(&core.ApiError{Code: "engine_install_failed", Message: "No solution for vllm"})
	if reason, _ := humanKnown("engine_install_failed"); !strings.Contains(withDetail, reason) || !strings.Contains(withDetail, "No solution for vllm") {
		t.Fatalf("missing reason or detail: %q", withDetail)
	}
	if got, want := remoteDownloadErrorText(&core.ApiError{Code: "download_failed", Message: "download_failed"}), human("download_failed"); got != want {
		t.Fatalf("code-only message = %q, want %q", got, want)
	}
	if got := remoteDownloadErrorText(&core.ApiError{Code: "brand_new_code", Message: "raw detail"}); got != "raw detail" {
		t.Fatalf("unknown code should fall back to raw message, got %q", got)
	}
}
