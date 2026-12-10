//go:build windows

package provisioning

import (
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const winInetSettingsPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

func queryWindowsInternetSettings() (enabled bool, proxyServer, proxyOverride string) {
	key, err := registry.OpenKey(registry.CURRENT_USER, winInetSettingsPath, registry.QUERY_VALUE)
	if err != nil {
		return false, "", ""
	}
	defer key.Close()

	if val, _, err := key.GetIntegerValue("ProxyEnable"); err == nil {
		if val == 0 {
			return false, "", ""
		}
	} else if strVal, _, sErr := key.GetStringValue("ProxyEnable"); sErr == nil {
		n, pErr := strconv.Atoi(strings.TrimSpace(strVal))
		if pErr != nil || n == 0 {
			return false, "", ""
		}
	} else {
		return false, "", ""
	}

	server, _, _ := key.GetStringValue("ProxyServer")
	override, _, _ := key.GetStringValue("ProxyOverride")
	return true, server, override
}

func readOSProxyConfig() (string, []string, bool) {
	enabled, serverRaw, overrideRaw := queryWindowsInternetSettings()
	if !enabled || serverRaw == "" {
		return "", nil, false
	}
	origin := parseWindowsProxyServer(serverRaw)
	if origin == "" {
		return "", nil, false
	}
	return origin, splitNonEmpty(overrideRaw, ";"), false
}
