package platforms

import (
	"sort"
	"strings"
)

var (
	memProtectedApps = map[string]bool{
		"lody": true, "cursor": true, "visual studio code": true, "terminal": true,
		"iterm": true, "iterm2": true, "warp": true, "lm studio": true, "omlx": true,
		"raycast": true, "clash verge": true, "uuremote": true, "rustdesk": true,
		"anydesk": true, "teamviewer": true, "magpie": true, "kimi": true,
		"kimicu": true, "grok bot": true,
	}
	memProtectedBinaries = map[string]bool{
		"codex": true, "claude": true, "lody": true, "llama-server": true,
		"ollama": true, "omlx": true, "sshd": true, "ssh": true, "mosh": true,
	}
	memMacOSSystemPrefixes = []string{
		"/System/", "/usr/bin/", "/usr/sbin/", "/usr/libexec/", "/sbin/", "/bin/",
	}
)

func memPosixParts(p string) (string, []string, string) {
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" && strings.HasPrefix(p, "/") {
		return "/", []string{"/"}, ""
	}
	rawParts := strings.Split(p, "/")
	parts := make([]string, 0, len(rawParts))
	for _, seg := range rawParts {
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	norm := strings.Join(parts, "/")
	if strings.HasPrefix(p, "/") {
		norm = "/" + norm
	}
	base := ""
	if len(parts) > 0 {
		base = parts[len(parts)-1]
	}
	return norm, parts, base
}

func memMacOSProtectedReason(row map[string]any, uid int) string {
	pid64, _ := memStrictInt(row["pid"])
	if pid64 == 0 {
		return "system_process"
	}
	if row["uid"] != nil {
		if ruid, ok := memStrictInt(row["uid"]); ok && int(ruid) != uid {
			return "other_account"
		}
	}
	if exe, ok := row["executable"].(string); ok && exe != "" {
		norm, parts, base := memPosixParts(exe)
		for _, pref := range memMacOSSystemPrefixes {
			if strings.HasPrefix(norm, pref) {
				return "system_process"
			}
		}
		for _, part := range parts {
			if part == ".lody" {
				return "agent_or_service"
			}
		}
		if memProtectedBinaries[strings.ToLower(base)] {
			return "agent_or_service"
		}
	}
	if bundle, ok := row["bundle"].(map[string]any); ok && bundle != nil {
		if bname, ok := bundle["name"].(string); ok && memProtectedApps[strings.ToLower(bname)] {
			return "agent_service_or_connection_application"
		}
	}
	return ""
}

func memProjectMacOS(
	snapshot map[string]any,
	protectPIDs []int,
	uid int,
) ([]map[string]any, []map[string]any, []map[string]any) {
	rows, sortedPIDs := memIndexRows(snapshot["rows"], false)
	callerPID64, _ := memStrictInt(snapshot["caller_pid"])
	protected := make(map[int]string)
	for pid := range memAncestors(int(callerPID64), rows, false) {
		protected[pid] = "collector_or_caller_ancestor"
	}
	requests := memVerifyProtectPIDs(rows, protectPIDs, protected, true)
	for _, pid := range sortedPIDs {
		if reason := memMacOSProtectedReason(rows[pid], uid); reason != "" {
			if _, exists := protected[pid]; !exists {
				protected[pid] = reason
			}
		}
	}
	memPropagateDescendants(
		sortedPIDs, rows, protected,
		map[string]bool{
			"": true, "collector_or_caller_ancestor": true,
			"system_process": true, "other_account": true,
		},
		false, false,
	)
	incomplete := memMacOSIncompleteClassification(snapshot, rows, sortedPIDs, requests, protected, uid)
	assignments, sources := memResolveMacOSBundles(rows, sortedPIDs)

	type macGroupAcc struct {
		groupID     string
		displayName string
		members     []map[string]any
	}
	processes := make([]map[string]any, 0, len(sortedPIDs))
	groupsMap := make(map[string]*macGroupAcc)
	for _, pid := range sortedPIDs {
		row := rows[pid]
		bundle := assignments[pid]
		var gid any
		var gidStr string
		if bundle != nil {
			gidStr = memGroupID("app", memAsString(bundle["key"]))
			gid = gidStr
		}
		var selected map[string]any
		if protReason, ok := protected[pid]; ok {
			selected = memDecision("protected", protReason, pid)
		} else if row["missing_reason"] != nil || row["parent_identity_missing_reason"] != nil || incomplete {
			code := memFirstNonEmpty(row["missing_reason"], row["parent_identity_missing_reason"], "incomplete_protection_checks")
			selected = memDecision("unknown", code, pid)
		} else if bundle != nil && memUIDEquals(row["uid"], uid) {
			selected = memDecision("review", "verified_application_requires_user_review", pid)
		} else {
			selected = memDecision("unknown", "application_or_dependency_unverified", pid)
		}
		dname := memAsString(row["name"])
		if bundle != nil {
			dname = memAsString(bundle["name"])
		}
		pub := memPublicProcess(pid, row, memMacOSIdentitySource, dname, gid, selected, nil)
		processes = append(processes, pub)
		if gidStr != "" {
			acc, ok := groupsMap[gidStr]
			if !ok {
				acc = &macGroupAcc{groupID: gidStr, displayName: memAsString(pub["display_name"])}
				groupsMap[gidStr] = acc
			}
			acc.members = append(acc.members, pub)
		}
	}

	outGroups := make([]map[string]any, 0, len(groupsMap))
	for _, g := range groupsMap {
		memberSet, memberPIDs := memMemberPIDs(g.members)
		rootPIDs := make([]int, 0)
		groupSrc := "verified_bundle"
		for _, m := range g.members {
			mpid, _ := memStrictInt(m["pid"])
			mppid, _ := memStrictInt(m["parent_pid"])
			if _, inGroup := memberSet[int(mppid)]; !inGroup {
				rootPIDs = append(rootPIDs, int(mpid))
			}
			if sources[int(mpid)] != "verified_bundle" {
				groupSrc = "verified_bundle_and_parent"
			}
		}
		sort.Ints(rootPIDs)
		entry := map[string]any{
			"group_id":        g.groupID,
			"display_name":    g.displayName,
			"member_pids":     memberPIDs,
			"root_pids":       rootPIDs,
			"grouping_source": groupSrc,
			"decision":        memGroupDecision(g.members, true),
		}
		for k, v := range memMetricSummary(g.members, "rss") {
			entry[k] = v
		}
		outGroups = append(outGroups, entry)
	}
	memSortGroupsByRSS(outGroups)
	return processes, outGroups, requests
}

func memMacOSIncompleteClassification(
	snapshot map[string]any,
	rows map[int]map[string]any,
	sortedPIDs []int,
	requests []map[string]any,
	protected map[int]string,
	uid int,
) bool {
	if snapshot["truncation_reason"] != nil {
		return true
	}
	for _, req := range requests {
		if req["status"] != "verified" {
			return true
		}
	}
	for _, pid := range sortedPIDs {
		row := rows[pid]
		mr := row["missing_reason"]
		if mr == nil || mr == "process_exited" {
			continue
		}
		if _, isProt := protected[pid]; isProt {
			continue
		}
		ruid, hasUID := memStrictInt(row["uid"])
		if !hasUID || int(ruid) == uid {
			return true
		}
	}
	return false
}

func memResolveMacOSBundles(
	rows map[int]map[string]any,
	sortedPIDs []int,
) (map[int]map[string]any, map[int]string) {
	assignments := make(map[int]map[string]any)
	sources := make(map[int]string)
	nativeBundles := make(map[int]map[string]any)
	for _, pid := range sortedPIDs {
		if b, ok := rows[pid]["bundle"].(map[string]any); ok && b != nil {
			assignments[pid] = b
			sources[pid] = "verified_bundle"
			nativeBundles[pid] = b
		}
	}
	for _, pid := range sortedPIDs {
		parents := memAncestors(pid, rows, false)
		bundles := make(map[string]map[string]any)
		for p := range parents {
			if p == pid {
				continue
			}
			if nb, ok := nativeBundles[p]; ok {
				bundles[memAsString(nb["key"])] = nb
			}
		}
		own := assignments[pid]
		ownKey := ""
		if own != nil {
			ownKey = memAsString(own["key"])
		}
		if len(bundles) > 1 || (own != nil && len(bundles) > 0 && bundles[ownKey] == nil) {
			delete(assignments, pid)
			delete(sources, pid)
		} else if own == nil && len(bundles) == 1 && rows[pid]["missing_reason"] == nil {
			for _, b := range bundles {
				assignments[pid] = b
				sources[pid] = "verified_bundle_and_parent"
			}
		}
	}
	return assignments, sources
}
