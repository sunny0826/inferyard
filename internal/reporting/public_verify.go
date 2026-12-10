package reporting

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"strconv"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

var (
	publicExpectedFiles = []string{"candidate.json", "redactions.json", "REPRODUCE.md"}
	publicAllFiles      = []string{"candidate.json", "redactions.json", "REPRODUCE.md", "manifest.json"}
	publicPolicyRe      = regexp.MustCompile(`\Apublic-summary\.v([0-9]+)\z`)
)

func hasExactMapKeys(m map[string]any, want []string) bool {
	if len(m) != len(want) {
		return false
	}
	for _, k := range want {
		if _, ok := m[k]; !ok {
			return false
		}
	}
	return true
}

func hasExactKeySet(m map[string]any, want map[string]bool) bool {
	if len(m) != len(want) {
		return false
	}
	for k := range m {
		if !want[k] {
			return false
		}
	}
	return true
}

// VerifyPublicPackage verifies a public candidate summary directory offline and optionally
// recomputes the projection against fromRunDir, matching public_package.py:verify_public.
func VerifyPublicPackage(ctx context.Context, outDir, fromRunDir string) (map[string]any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	manifestPath, err := evidence.LocalFile(outDir, "manifest.json")
	if err != nil {
		return nil, err
	}
	savedRaw, err := evidence.ReadJSON(manifestPath)
	if err != nil {
		return nil, err
	}
	saved, ok := savedRaw.(map[string]any)
	filesMap, okFiles := map[string]any(nil), false
	if ok {
		filesMap, okFiles = saved["files"].(map[string]any)
	}
	if !ok || !okFiles || !hasExactMapKeys(filesMap, publicExpectedFiles) {
		return nil, evidence.NewEvidenceError("public_inventory_mismatch")
	}
	if err := RequireOnlyFilesWithReason(outDir, publicAllFiles, "public_unlisted_files"); err != nil {
		return nil, err
	}
	for _, name := range publicExpectedFiles {
		p, err := evidence.LocalFile(outDir, name)
		if err != nil {
			return nil, err
		}
		sha, _, err := evidence.SHA256File(p)
		if err != nil {
			return nil, err
		}
		wantHash, okH := filesMap[name].(string)
		if !okH || sha != wantHash {
			return nil, evidence.NewEvidenceError("public_hash_mismatch")
		}
	}

	candPath, err := evidence.LocalFile(outDir, "candidate.json")
	if err != nil {
		return nil, err
	}
	candRaw, err := evidence.ReadJSON(candPath)
	if err != nil {
		return nil, err
	}
	candidate, okCand := candRaw.(map[string]any)
	policy, okPol := saved["policy"].(string)
	polMatch := publicPolicyRe.FindStringSubmatch(policy)
	candPolicy, okCP := "", false
	fmtVer, okFV := int64(0), false
	if okCand {
		candPolicy, okCP = candidate["policy"].(string)
		fmtVer, okFV = strictInt(candidate["format_version"])
	}
	if !okCand || !okPol || len(polMatch) != 2 || !okCP || candPolicy != policy || !okFV {
		return nil, evidence.NewEvidenceError("public_policy_mismatch")
	}
	polVer, parseErr := strconv.ParseInt(polMatch[1], 10, 64)
	if parseErr != nil || fmtVer != polVer {
		return nil, evidence.NewEvidenceError("public_policy_mismatch")
	}

	identity, okID := candidate["candidate_id"].(string)
	savedID, okSID := saved["candidate_id"].(string)
	body := make(map[string]any, len(candidate))
	for k, v := range candidate {
		if k != "candidate_id" {
			body[k] = v
		}
	}
	bodyDigest, err := canonicalDigest(body)
	if err != nil {
		return nil, err
	}
	if !okID || !okSID || identity != "candidate-"+bodyDigest[:32] || identity != savedID {
		return nil, evidence.NewEvidenceError("public_candidate_identity_mismatch")
	}

	if err := evidence.RequireVersion(saved, "policy", []any{publicPolicy}, "public-summary"); err != nil {
		return nil, err
	}
	if err := evidence.RequireVersion(candidate, "format_version", []any{5}, "public-summary"); err != nil {
		return nil, err
	}

	expectedPayloads, err := publicPayloads(candidate)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"redactions.json", "REPRODUCE.md"} {
		p, err := evidence.LocalFile(outDir, name)
		if err != nil {
			return nil, err
		}
		onDisk, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(onDisk, expectedPayloads[name]) {
			return nil, evidence.NewEvidenceError("public_policy_payload_mismatch")
		}
	}
	if err := validatePublicMetrics(candidate["metrics"]); err != nil {
		return nil, err
	}

	result := map[string]any{
		"integrity_verified":          true,
		"policy_consistency_verified": true,
		"candidate_id":                identity,
		"source_authenticated":        false,
	}
	if fromRunDir != "" {
		td, err := analysis.ComparisonInput(fromRunDir, false)
		if err != nil {
			return nil, err
		}
		projected, err := publicProjection(td, policy)
		if err != nil {
			return nil, err
		}
		expected, err := publicPayloads(projected)
		if err != nil {
			return nil, err
		}
		for _, name := range publicExpectedFiles {
			p, err := evidence.LocalFile(outDir, name)
			if err != nil {
				return nil, err
			}
			onDisk, err := os.ReadFile(p)
			if err != nil || !bytes.Equal(onDisk, expected[name]) {
				return nil, evidence.NewEvidenceError("public_source_projection_mismatch")
			}
		}
		result["source_projection_verified"] = true
	}
	return result, nil
}
