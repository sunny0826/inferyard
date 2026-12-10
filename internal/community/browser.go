package community

import (
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
)

// OpenBrowser launches targetURL in the user's default web browser.
func OpenBrowser(targetURL string) error {
	trimmed := strings.TrimSpace(targetURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("invalid_browser_url")
	}
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", trimmed).Start()
	case "windows":
		if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", trimmed).Start(); err == nil {
			return nil
		}
		return exec.Command("cmd", "/c", "start", "", trimmed).Start()
	default:
		return exec.Command("xdg-open", trimmed).Start()
	}
}
