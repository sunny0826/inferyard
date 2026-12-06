//go:build windows

package core

import (
	"encoding/binary"
	"strconv"
	"strings"
	"syscall"
)

const internetSettingsRegPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

func readOSDownloadProxy() osDownloadProxyConfig {
	subkey, err := syscall.UTF16PtrFromString(internetSettingsRegPath)
	if err != nil {
		return osDownloadProxyConfig{}
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, subkey, 0, syscall.KEY_QUERY_VALUE, &key); err != nil {
		return osDownloadProxyConfig{}
	}
	defer syscall.RegCloseKey(key)

	if !regQueryProxyEnabled(key) {
		return osDownloadProxyConfig{}
	}
	server := regQueryStringValue(key, "ProxyServer")
	if server == "" {
		return osDownloadProxyConfig{}
	}
	return osDownloadProxyConfig{Origin: parseWindowsProxyServer(server)}
}

func regQueryProxyEnabled(key syscall.Handle) bool {
	namePtr, err := syscall.UTF16PtrFromString("ProxyEnable")
	if err != nil {
		return false
	}
	var valType uint32
	var buf [64]byte
	bufLen := uint32(len(buf))
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, &buf[0], &bufLen); err != nil || bufLen == 0 {
		return false
	}
	if valType == syscall.REG_DWORD && bufLen >= 4 {
		return binary.LittleEndian.Uint32(buf[:4]) != 0
	}
	if (valType == syscall.REG_SZ || valType == syscall.REG_EXPAND_SZ) && bufLen >= 2 {
		text := decodeUTF16LE(buf[:bufLen])
		n, convErr := strconv.Atoi(strings.TrimSpace(text))
		return convErr == nil && n != 0
	}
	return false
}

func regQueryStringValue(key syscall.Handle, name string) string {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	var valType uint32
	var bufLen uint32
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, nil, &bufLen); err != nil {
		return ""
	}
	if (valType != syscall.REG_SZ && valType != syscall.REG_EXPAND_SZ) || bufLen < 2 || bufLen > 8192 {
		return ""
	}
	buf := make([]byte, bufLen)
	if err := syscall.RegQueryValueEx(key, namePtr, nil, &valType, &buf[0], &bufLen); err != nil || bufLen < 2 {
		return ""
	}
	return decodeUTF16LE(buf[:bufLen])
}

func decodeUTF16LE(raw []byte) string {
	count := len(raw) / 2
	u16 := make([]uint16, count)
	for i := 0; i < count; i++ {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return syscall.UTF16ToString(u16)
}
