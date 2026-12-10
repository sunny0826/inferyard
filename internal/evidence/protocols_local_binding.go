package evidence

import (
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	envNameRe         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	secretKeyRe       = regexp.MustCompile(`(?:PASSWORD|PASSWD|SECRET|API_?KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_KEY|BEARER|MYSQL_PWD)|(?:^|_)TOKEN(?:$|_)`)
	urlAuthorityRe    = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#"]+)`)
	windowsAbsDriveRe = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

func parseAbsPathNormalized(raw string) (string, bool, bool) {
	if raw == "" {
		return "", false, false
	}
	if strings.HasPrefix(raw, "/") {
		cleaned := path.Clean(raw)
		if cleaned != raw || strings.Contains("/"+raw+"/", "/../") {
			return "", false, false
		}
		return cleaned, false, true
	}
	if windowsAbsDriveRe.MatchString(raw) {
		norm := strings.ReplaceAll(raw, "/", `\`)
		for _, p := range strings.Split(norm[2:], `\`) {
			if p == ".." {
				return "", true, false
			}
		}
		drive := strings.ToLower(norm[:2])
		cleanTail := strings.TrimRight(norm[2:], `\`)
		if cleanTail == "" {
			cleanTail = `\`
		}
		return drive + strings.ToLower(cleanTail), true, true
	}
	return "", false, false
}

func sameAbsolutePath(a, b string) bool {
	na, wa, okA := parseAbsPathNormalized(a)
	nb, wb, okB := parseAbsPathNormalized(b)
	return okA && okB && wa == wb && na == nb
}

func pathBaseCrossOS(raw string) string {
	return path.Base(strings.ReplaceAll(raw, `\`, "/"))
}

func validateLocalEnvMap(env map[string]any) error {
	if env == nil {
		return &ContractError{Field: "installation.environment", Reason: "invalid declared process environment"}
	}
	for k, rawV := range env {
		v, ok := rawV.(string)
		if !envNameRe.MatchString(k) || !ok || strings.ContainsRune(v, '\x00') {
			return &ContractError{Field: "installation.environment", Reason: "invalid declared process environment"}
		}
		if secretKeyRe.MatchString(strings.ToUpper(k)) && strings.TrimSpace(v) != "" {
			return &ContractError{Field: "installation.environment", Reason: "plaintext credentials are not allowed in declared process environment"}
		}
		for _, m := range urlAuthorityRe.FindAllStringSubmatch(v, -1) {
			if strings.Contains(m[1], "@") {
				return &ContractError{Field: "installation.environment", Reason: "plaintext credentials are not allowed in declared process environment"}
			}
		}
	}
	if pm, exists := env["PROMETHEUS_MULTIPROC_DIR"]; exists {
		s, _ := pm.(string)
		if _, _, ok := parseAbsPathNormalized(s); !ok {
			return &ContractError{Field: "installation.environment", Reason: "invalid declared process environment"}
		}
	}
	return nil
}

// ValidateLocalBinding validates a local-engine-binding.v1 document against config.
func ValidateLocalBinding(binding, config map[string]any) (map[string]any, error) {
	if binding == nil || !hasExactKeys(binding, []string{"schema_version", "definition", "installation_sha256", "service"}) {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	sv, svOk := asInt64(binding["schema_version"])
	svc, svcOk := asMap(binding["service"])
	if !svOk || sv != SchemaVersion || binding["definition"] != "local-engine-binding.v1" || !isHex(binding["installation_sha256"], 64) || !svcOk {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	if !hasExactKeys(svc, []string{
		"pid", "start_ticks", "origin", "address", "port", "executable_sha256",
		"argv_sha256", "cwd_sha256", "listener_inode", "listener_identity",
		"listener_source", "model_binding", "workers",
	}) {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	pid, pidOk := asPosInt(svc["pid"])
	ticks, ticksOk := asPosInt(svc["start_ticks"])
	port, portOk := asInt64(svc["port"])
	src, _ := svc["listener_source"].(string)
	mb, mbOk := asMap(svc["model_binding"])
	workersRaw, wOk := asSlice(svc["workers"])
	if !pidOk || !ticksOk || !portOk || port < 1 || port > 65535 || !isLabel(svc["origin"]) || !isLabel(svc["address"]) ||
		!isHex(svc["executable_sha256"], 64) || !isHex(svc["argv_sha256"], 64) || !isHex(svc["cwd_sha256"], 64) ||
		svc["listener_inode"] != nil || !isLabel(svc["listener_identity"]) ||
		(src != "lsof:TCP:LISTEN:pid" && src != "psutil:TCP:LISTEN:pid") || !mbOk || !wOk {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	eng, _ := asMap(config["engine"])
	ep, _ := asMap(config["endpoint"])
	modelCfg, _ := asMap(config["model"])
	origin, _ := ep["url"].(string)
	parsed, err := url.Parse(origin)
	if err != nil {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	addr := parsed.Hostname()
	if addr == "localhost" {
		addr, _ = svc["address"].(string)
	}
	ip, ipErr := netip.ParseAddr(addr)
	if ipErr != nil || !ip.IsLoopback() {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	expPort := int64(80)
	if parsed.Scheme == "https" {
		expPort = 443
	}
	if ps := parsed.Port(); ps != "" {
		if n, err := strconv.ParseInt(ps, 10, 64); err == nil {
			expPort = n
		}
	}
	epPID, _ := asInt64(ep["server_pid"])
	epTicks, _ := asInt64(ep["process_start_ticks"])
	if binding["installation_sha256"] != eng["installation_sha256"] || pid != epPID || ticks != epTicks ||
		svc["origin"] != origin || svc["address"] != addr || port != expPort ||
		mb["engine"] != eng["family"] || mb["path"] != modelCfg["local_path"] {
		return nil, &PreflightError{Code: "local_engine_binding_invalid"}
	}
	var workerPIDs []int64
	parents := map[int64]int64{}
	for _, rw := range workersRaw {
		w, ok := asMap(rw)
		wpid, pOk := asPosInt(w["pid"])
		ppid, ppOk := asPosInt(w["parent_pid"])
		_, stOk := asPosInt(w["start_ticks"])
		if !ok || !pOk || !ppOk || !stOk || wpid == pid ||
			!isHex(w["executable_sha256"], 64) || !isHex(w["argv_sha256"], 64) || !isHex(w["cwd_sha256"], 64) {
			return nil, &PreflightError{Code: "local_engine_binding_invalid"}
		}
		workerPIDs = append(workerPIDs, wpid)
		parents[wpid] = ppid
	}
	for i := 1; i < len(workerPIDs); i++ {
		if workerPIDs[i] <= workerPIDs[i-1] {
			return nil, &PreflightError{Code: "local_engine_binding_invalid"}
		}
	}
	for _, wpid := range workerPIDs {
		cur := wpid
		seen := map[int64]bool{}
		for cur != pid {
			if seen[cur] {
				return nil, &PreflightError{Code: "local_engine_binding_invalid"}
			}
			parent, exists := parents[cur]
			if !exists {
				return nil, &PreflightError{Code: "local_engine_binding_invalid"}
			}
			seen[cur] = true
			cur = parent
		}
	}
	return svc, nil
}
