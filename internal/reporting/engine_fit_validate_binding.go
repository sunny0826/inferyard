package reporting

import (
	"fmt"
	"math/big"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"inferyard/internal/evidence"
)

const (
	efWinStartSource    = "GetProcessTimes:creation_FILETIME_100ns_since_1601"
	efWinListenerSource = "GetExtendedTcpTable:owner_pid"
)

var (
	efMaxUint64  = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1))
	efMaxUint128 = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
)

func efBindingExpectedKeys(raw any, engine string, macos, windows bool) []string {
	keys := []string{
		"pid", "start_ticks", "origin", "address", "port",
		"executable_sha256", "argv_sha256", "listener_inode", "model_binding",
	}
	if macos || windows {
		keys = append(keys, "listener_identity", "listener_source", "cwd_sha256")
	}
	if windows {
		keys = append(keys, "process_start_source")
	}
	if m, ok := raw.(map[string]any); ok && engine == "mlx-lm" {
		if _, hasEntry := m["entrypoint_sha256"]; hasEntry {
			keys = append(keys, "entrypoint_sha256")
		}
	}
	return keys
}

func efValidateBinding(raw any, plan map[string]any, engine string, macos, windows bool) error {
	val, err := efRequireFields(raw, efBindingExpectedKeys(raw, engine, macos, windows), "binding")
	if err != nil {
		return err
	}
	for _, key := range []string{"pid", "start_ticks", "port"} {
		n, ok := strictInt(val[key])
		if err := efRequire(ok && n > 0, "binding_"+key); err != nil {
			return err
		}
	}
	port, _ := strictInt(val["port"])
	if err := efRequire(port <= 65535, "binding_port"); err != nil {
		return err
	}
	if err := efRequire(efIsHex64(val["executable_sha256"]) && efIsHex64(val["argv_sha256"]), "binding_hash"); err != nil {
		return err
	}
	if err := efValidateBindingListener(val, macos, windows); err != nil {
		return err
	}
	if err := efValidateBindingOrigin(val, port); err != nil {
		return err
	}
	if err := efValidateModelBinding(val["model_binding"], plan, engine, windows); err != nil {
		return err
	}
	if engine == "mlx-lm" {
		if ep, hasEntry := val["entrypoint_sha256"]; hasEntry {
			return efRequire(efIsHex64(ep), "entrypoint_hash")
		}
	}
	return nil
}

func efValidateBindingListener(val map[string]any, macos, windows bool) error {
	if macos || windows {
		if err := efRequire(efIsHex64(val["cwd_sha256"]), "cwd_hash"); err != nil {
			return err
		}
		if err := efRequire(val["listener_inode"] == nil, "listener_inode"); err != nil {
			return err
		}
		expectedSrc, prefix := "lsof:TCP:LISTEN:pid", "macos"
		if windows {
			expectedSrc, prefix = efWinListenerSource, "windows"
		}
		if err := efRequire(val["listener_source"] == expectedSrc, "listener_source"); err != nil {
			return err
		}
		pid, _ := strictInt(val["pid"])
		port, _ := strictInt(val["port"])
		addrStr, _ := val["address"].(string)
		expectedID := fmt.Sprintf("%s:tcp:%s:%d:pid:%d", prefix, addrStr, port, pid)
		if err := efRequire(val["listener_identity"] == expectedID, "listener_identity"); err != nil {
			return err
		}
	} else {
		inode, ok := val["listener_inode"].(string)
		if err := efRequire(ok && efIsDigits(inode), "listener_inode"); err != nil {
			return err
		}
	}
	if windows {
		return efRequire(val["process_start_source"] == efWinStartSource, "process_start_source")
	}
	return nil
}

func efIsDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func efValidateBindingOrigin(val map[string]any, expectedPort int64) error {
	if err := efRequire(efText(val["origin"]) && efText(val["address"]), "binding_origin"); err != nil {
		return err
	}
	rawAddr := val["address"].(string)
	rawOrigin := val["origin"].(string)
	addr, err := netip.ParseAddr(rawAddr)
	if err != nil || addr.Zone() != "" || !addr.IsLoopback() {
		return evidence.NewEvidenceError("engine_fit_binding_origin")
	}
	u, err := url.Parse(rawOrigin)
	if err != nil || u.Opaque != "" || u.Host == "" {
		return evidence.NewEvidenceError("engine_fit_binding_origin")
	}
	hasUser := false
	if u.User != nil {
		_, hasPass := u.User.Password()
		hasUser = u.User.Username() != "" || hasPass
	}
	hasExtra := hasUser || u.Path != "" || u.RawQuery != "" || u.Fragment != ""
	portStr := u.Port()
	parsedPort, pErr := strconv.ParseInt(portStr, 10, 64)
	scheme := strings.ToLower(u.Scheme)
	valid := (scheme == "http" || scheme == "https") &&
		strings.ToLower(u.Hostname()) == rawAddr &&
		pErr == nil && portStr != "" && parsedPort == expectedPort &&
		!hasExtra
	return efRequire(valid, "binding_origin")
}

func efValidateModelBinding(raw any, plan map[string]any, engine string, windows bool) error {
	model, err := efRequireFields(raw, []string{"engine", "path", "device", "inode", "source"}, "model_binding")
	if err != nil {
		return err
	}
	planModel := asMap(plan["model"])
	if err := efRequire(model["engine"] == engine && model["path"] == planModel["path"], "model_binding"); err != nil {
		return err
	}
	expectedSrc := "verified_startup_directory_identity"
	if engine == "llama-cpp" {
		expectedSrc = "verified_startup_file_identity"
	}
	if err := efRequire(model["source"] == expectedSrc, "model_binding_source"); err != nil {
		return err
	}
	if windows {
		dev, okDev := efStrictBigInt(model["device"])
		ino, okIno := efStrictBigInt(model["inode"])
		zero := big.NewInt(0)
		ok := okDev && okIno &&
			dev.Cmp(zero) >= 0 && dev.Cmp(efMaxUint64) <= 0 &&
			ino.Cmp(zero) >= 0 && ino.Cmp(efMaxUint128) <= 0
		return efRequire(ok, "model_binding_identity")
	}
	return efRequire(efNumber(model["device"], true) && efNumber(model["inode"], true), "model_binding_identity")
}
