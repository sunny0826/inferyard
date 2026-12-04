package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const recentConnProbeTTL = 2 * time.Second

type cachedConnProbe struct {
	probe ExternalConnProbe
	at    time.Time
}

func connProbeCacheKey(port int, excludePIDs []int) string {
	pids := uniquePositivePIDs(excludePIDs)
	sort.Ints(pids)
	var b strings.Builder
	fmt.Fprintf(&b, "%d:", port)
	for i, pid := range pids {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d", pid)
	}
	return b.String()
}

func (s *Service) rememberConnProbe(port int, excludePIDs []int, res ExternalConnProbe) {
	if s == nil || port <= 0 || (res.Status != ExclusivityExclusive && res.Status != ExclusivityExternal) {
		return
	}
	key := connProbeCacheKey(port, excludePIDs)
	cp := ExternalConnProbe{
		Status:  res.Status,
		Clients: append([]string(nil), res.Clients...),
		Count:   res.Count,
		Port:    res.Port,
	}
	nowAt := time.Now()
	s.connProbeMu.Lock()
	if s.connProbes == nil {
		s.connProbes = map[string]cachedConnProbe{}
	}
	if len(s.connProbes) >= 64 {
		clear(s.connProbes)
	}
	s.connProbes[key] = cachedConnProbe{probe: cp, at: nowAt}
	s.connProbeMu.Unlock()
}

func (s *Service) recentConnProbe(port int, excludePIDs []int, maxAge time.Duration) (ExternalConnProbe, time.Time, bool) {
	if s == nil || port <= 0 || maxAge <= 0 {
		return ExternalConnProbe{}, time.Time{}, false
	}
	key := connProbeCacheKey(port, excludePIDs)
	s.connProbeMu.Lock()
	entry, ok := s.connProbes[key]
	s.connProbeMu.Unlock()
	if !ok || time.Since(entry.at) > maxAge {
		return ExternalConnProbe{}, time.Time{}, false
	}
	return ExternalConnProbe{
		Status:  entry.probe.Status,
		Clients: append([]string(nil), entry.probe.Clients...),
		Count:   entry.probe.Count,
		Port:    entry.probe.Port,
	}, entry.at, true
}

func (s *Service) resolveRunProbeTarget(t *runEntry) (int, []int) {
	var port int
	var pids []int
	if t.probeEndpoint != "" {
		port = portFromEndpoint(t.probeEndpoint)
	}
	if t.probePID > 0 {
		pids = append(pids, t.probePID)
	}
	if port <= 0 && t.local != nil && t.local.bound != nil {
		port = portFromEndpoint(t.local.bound.Endpoint)
		if t.local.bound.Pid > 0 {
			pids = append(pids, int(t.local.bound.Pid))
		}
	}
	if port <= 0 && t.Task.ConfigPath != nil {
		cfgPort, cfgPID := readConfigEndpointTarget(*t.Task.ConfigPath)
		if cfgPort > 0 {
			port = cfgPort
		}
		if cfgPID > 0 {
			pids = append(pids, cfgPID)
		}
	}
	if port <= 0 && t.Task.ResumeFrom != nil && *t.Task.ResumeFrom != "" {
		cfgPort, cfgPID := readInputsEndpointTarget(*t.Task.ResumeFrom)
		if cfgPort > 0 {
			port = cfgPort
		}
		if cfgPID > 0 {
			pids = append(pids, cfgPID)
		}
	}
	if port <= 0 && t.Task.ContextSpeed != nil {
		eng := s.Engine()
		if p := portFromEndpoint(eng.Endpoint); p > 0 {
			port = p
		}
		if eng.Pid > 0 {
			pids = append(pids, int(eng.Pid))
		}
	}
	if port > 0 {
		pids = append(pids, s.managedPIDsOnPort(port)...)
	}
	return port, pids
}

func readInputsEndpointTarget(runDir string) (int, int) {
	if strings.TrimSpace(runDir) == "" {
		return 0, 0
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "inputs.json"))
	if err != nil {
		return 0, 0
	}
	ep := obj(payload(raw, "config")["endpoint"])
	if ep == nil {
		return 0, 0
	}
	var serverPID int
	if p := integer(ep["server_pid"]); p != nil && *p > 0 {
		serverPID = int(*p)
	}
	return portFromEndpoint(str(text(ep["url"]))), serverPID
}

func readConfigEndpointTarget(configPath string) (int, int) {
	if configPath == "" {
		return 0, 0
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return 0, 0
	}
	var endpointURL string
	var serverPID int
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[]")
			continue
		}
		if section != "endpoint" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "url":
			_ = json.Unmarshal([]byte(strings.TrimSpace(v)), &endpointURL)
		case "server_pid":
			var p int64
			if json.Unmarshal([]byte(strings.TrimSpace(v)), &p) == nil && p > 0 {
				serverPID = int(p)
			}
		}
	}
	return portFromEndpoint(endpointURL), serverPID
}

func descendantPIDsOf(rootPID int) []int {
	if runtime.GOOS == "windows" || rootPID <= 0 {
		return nil
	}
	rows, err := engineProcessTable()
	if err != nil {
		return nil
	}
	children := map[int64][]int64{}
	for _, r := range rows {
		children[r.parent] = append(children[r.parent], r.pid)
	}
	var out []int
	queue := []int64{int64(rootPID)}
	seen := map[int64]bool{int64(rootPID): true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if seen[ch] || ch <= 0 {
				continue
			}
			seen[ch] = true
			out = append(out, int(ch))
			queue = append(queue, ch)
		}
	}
	return out
}
