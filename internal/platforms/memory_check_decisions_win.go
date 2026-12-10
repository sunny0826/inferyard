package platforms

import (
	"fmt"
	"sort"
	"strings"
)

var (
	memWindowsProtectedNames = map[string]bool{
		"system": true, "registry": true, "secure system": true, "memory compression": true,
		"smss.exe": true, "csrss.exe": true, "wininit.exe": true, "winlogon.exe": true,
		"services.exe": true, "svchost.exe": true, "lsass.exe": true, "lsaiso.exe": true,
		"msmpeng.exe": true, "nissrv.exe": true, "mssense.exe": true,
		"securityhealthservice.exe": true, "securityhealthsystray.exe": true,
		"sgrmbroker.exe": true, "senseir.exe": true, "sensece.exe": true,
		"codex.exe": true, "claude.exe": true, "lody.exe": true, "cursor.exe": true,
		"code.exe": true, "dimagent.exe": true, "kimi.exe": true, "kimicu.exe": true,
		"grokbot.exe": true, "llama-server.exe": true, "ollama.exe": true,
		"lm studio.exe": true, "ssh.exe": true, "sshd.exe": true, "mosh.exe": true,
		"powershell.exe": true, "pwsh.exe": true, "cmd.exe": true,
		"windowsterminal.exe": true, "conhost.exe": true, "openconsole.exe": true,
		"rustdesk.exe": true, "anydesk.exe": true, "teamviewer.exe": true,
		"uuremote.exe": true,
	}
	memWindowsProtectedParts = map[string]bool{
		".lody": true, ".codex": true, ".claude": true,
		"windows defender":                            true,
		"windows defender advanced threat protection": true,
	}
)

func memWindowsParentVerified(row, parent map[string]any) bool {
	if parent == nil {
		return false
	}
	rs, okR := memStrictInt(row["start_identity"])
	ps, okP := memStrictInt(parent["start_identity"])
	rps, okRP := memStrictInt(row["parent_start_identity"])
	return okR && okP && okRP &&
		row["parent_identity_missing_reason"] == nil &&
		rps == ps && ps <= rs
}

func memWindowsMissing(row map[string]any) bool {
	if row["missing_reason"] != nil || row["parent_identity_missing_reason"] != nil {
		return true
	}
	if own, ok := row["ownership"].(map[string]any); ok && own["missing_reason"] != nil {
		return true
	}
	if priv, ok := row["private_commit"].(map[string]any); ok && priv["missing_reason"] != nil {
		return true
	}
	return false
}

func memWinPathParts(p string) ([]string, string) {
	if p == "" {
		return nil, ""
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	raw := strings.Split(norm, `\`)
	parts := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	base := ""
	if len(parts) > 0 && !strings.HasSuffix(parts[len(parts)-1], ":") {
		base = parts[len(parts)-1]
	}
	return parts, base
}

func memWindowsIsRelativeTo(p, root string) bool {
	if p == "" || root == "" {
		return false
	}
	pNorm := strings.ReplaceAll(p, "/", `\`)
	rNorm := strings.ReplaceAll(root, "/", `\`)
	if strings.HasPrefix(pNorm, `\\`) != strings.HasPrefix(rNorm, `\\`) {
		return false
	}
	pParts, _ := memWinPathParts(pNorm)
	rParts, _ := memWinPathParts(rNorm)
	if len(rParts) == 0 || len(pParts) < len(rParts) {
		return false
	}
	for i := range rParts {
		if !strings.EqualFold(pParts[i], rParts[i]) {
			return false
		}
	}
	return true
}

func memWindowsProtectedReason(row, snapshot map[string]any) string {
	pid64, _ := memStrictInt(row["pid"])
	if pid64 == 0 || pid64 == 4 {
		return "system_process"
	}
	if sess, ok := memStrictInt(row["session"]); ok && sess == 0 {
		return "service_session"
	}
	rowOwner, okRO := row["owner"].(string)
	callerOwner, okCO := snapshot["caller_owner"].(string)
	if okRO && okCO {
		if rowOwner != callerOwner {
			return "other_account"
		}
		if !memNullableIntEqual(row["session"], snapshot["caller_session"]) {
			return "other_session"
		}
	}
	exe := memAsString(row["executable"])
	parts, base := memWinPathParts(exe)
	if memWindowsProtectedNames[strings.ToLower(memAsString(row["name"]))] ||
		memWindowsProtectedNames[strings.ToLower(base)] {
		return "agent_security_service_or_connection"
	}
	for _, part := range parts {
		if memWindowsProtectedParts[strings.ToLower(part)] {
			return "agent_security_service_or_connection"
		}
	}
	if root := memAsString(snapshot["system_root"]); root != "" && memWindowsIsRelativeTo(exe, root) {
		return "system_process"
	}
	return ""
}

func memProjectWindows(
	snapshot map[string]any,
	protectPIDs []int,
) ([]map[string]any, []map[string]any, []map[string]any) {
	rows, sortedPIDs := memIndexRows(snapshot["rows"], true)
	for _, pid := range sortedPIDs {
		row := rows[pid]
		ppid64, okPPID := memStrictInt(row["parent_pid"])
		parent := rows[int(ppid64)]
		rps, okRP := memStrictInt(row["parent_start_identity"])
		if okPPID && parent != nil && okRP {
			if ps, okP := memStrictInt(parent["start_identity"]); okP && rps != ps {
				row["parent_start_identity"] = nil
				row["parent_identity_missing_reason"] = "parent_identity_changed"
			}
		}
	}

	protected := make(map[int]string)
	for _, key := range []string{"caller_pid", "collector_pid"} {
		if cpid, ok := memStrictInt(snapshot[key]); ok {
			for pid := range memAncestors(int(cpid), rows, true) {
				protected[pid] = "collector_or_caller_ancestor"
			}
		}
	}
	requests := memVerifyProtectPIDs(rows, protectPIDs, protected, false)
	for _, pid := range sortedPIDs {
		if reason := memWindowsProtectedReason(rows[pid], snapshot); reason != "" {
			if protected[pid] == "collector_or_caller_ancestor" && reason != "system_process" {
				protected[pid] = reason
			} else if _, exists := protected[pid]; !exists {
				protected[pid] = reason
			}
		}
	}
	memPropagateDescendants(
		sortedPIDs, rows, protected,
		map[string]bool{"": true, "collector_or_caller_ancestor": true, "system_process": true},
		true, true,
	)

	processes := make([]map[string]any, 0, len(sortedPIDs))
	grouped := make(map[string][]map[string]any)
	for _, pid := range sortedPIDs {
		row := rows[pid]
		relation := "unknown"
		ownerReason := row["ownership_missing_reason"]
		rowOwner, okRO := row["owner"].(string)
		callerOwner, okCO := snapshot["caller_owner"].(string)
		if okRO && okCO {
			if rowOwner == callerOwner {
				relation = "same_account"
			} else {
				relation = "other_account"
			}
		} else if ownerReason == nil {
			ownerReason = "caller_ownership_unavailable"
		}
		var gid any
		var gidStr string
		if img, ok := row["image"].(map[string]any); ok && img != nil && relation != "unknown" && ownerReason == nil {
			sess, _ := memStrictInt(row["session"])
			key := fmt.Sprintf("%s:%s:%d", memAsString(img["key"]), rowOwner, sess)
			gidStr = memGroupID("exe", key)
			gid = gidStr
		}
		code := memFirstNonEmpty(
			protected[pid],
			row["missing_reason"],
			ownerReason,
			row["parent_identity_missing_reason"],
			"application_ownership_unverified",
		)
		status := "unknown"
		if _, isProt := protected[pid]; isProt {
			status = "protected"
		}
		extra := map[string]any{
			"private_commit": row["private_commit"],
			"ownership": map[string]any{
				"relation":       relation,
				"session_id":     row["session"],
				"missing_reason": ownerReason,
			},
		}
		pub := memPublicProcess(
			pid, row, memWindowsIdentitySource, memAsString(row["name"]), gid,
			memDecision(status, code, pid), extra,
		)
		processes = append(processes, pub)
		if gidStr != "" {
			grouped[gidStr] = append(grouped[gidStr], pub)
		}
	}

	outGroups := make([]map[string]any, 0, len(grouped))
	for gidStr, members := range grouped {
		memberSet, memberPIDs := memMemberPIDs(members)
		rootPIDs := make([]int, 0)
		for _, m := range members {
			mpid, _ := memStrictInt(m["pid"])
			mppid, _ := memStrictInt(m["parent_pid"])
			_, inGroup := memberSet[int(mppid)]
			if !inGroup || !memWindowsParentVerified(m, rows[int(mppid)]) {
				rootPIDs = append(rootPIDs, int(mpid))
			}
		}
		sort.Ints(rootPIDs)
		entry := map[string]any{
			"group_id":        gidStr,
			"display_name":    members[0]["display_name"],
			"member_pids":     memberPIDs,
			"root_pids":       rootPIDs,
			"grouping_source": "verified_executable_owner_session",
			"decision":        memGroupDecision(members, false),
		}
		for k, v := range memMetricSummary(members, "rss") {
			entry[k] = v
		}
		for k, v := range memMetricSummary(members, "private_commit") {
			entry[k] = v
		}
		outGroups = append(outGroups, entry)
	}
	memSortGroupsByRSS(outGroups)
	return processes, outGroups, requests
}
