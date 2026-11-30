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

func TestRemoteDownloadStageTextReplacesZeroBytesWhileInstalling(t *testing.T) {
	installing := core.RemoteDownloadTask{State: "preparing", Stage: "installing_packages"}
	if got := remoteDownloadStageText(installing); got != downloadStageLabel("installing_packages") || got == "" {
		t.Fatalf("installing stage text = %q", got)
	}
	for _, dl := range []core.RemoteDownloadTask{
		{State: "downloading", Stage: "downloading", DownloadedBytes: 4, TotalBytes: 8},
		{State: "failed", Stage: "failed"},
	} {
		if got := remoteDownloadStageText(dl); got != "" {
			t.Fatalf("stage text for %+v = %q, want byte progress", dl, got)
		}
	}
}
