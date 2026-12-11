package community

import "regexp"

const (
	svgSuite          = "zh-svg-pelican"
	maxSubmissionSVGs = 4
	// Mirrors MAX_SVG_BYTES in the website's inferyard-submit edge function; larger artworks stay local.
	maxSubmissionSVGBytes = 64 * 1024
)

var submissionSVGCaseIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SubmissionSVG is one inspected SVG artwork attached to a zh-svg-pelican submission.
type SubmissionSVG struct {
	CaseID string `json:"case_id"`
	SVG    string `json:"svg"`
}

// RunSVGOutput is an SVG inspection result as recorded in a run's Studio report.
type RunSVGOutput struct {
	CaseID string  `json:"case_id"`
	Status string  `json:"status"`
	SVG    *string `json:"svg"`
}

func selectSubmissionSVGs(outputs []RunSVGOutput) []SubmissionSVG {
	var out []SubmissionSVG
	seen := map[string]bool{}
	for _, item := range outputs {
		if len(out) == maxSubmissionSVGs {
			break
		}
		if item.Status != "ok" || item.SVG == nil || *item.SVG == "" || len(*item.SVG) > maxSubmissionSVGBytes {
			continue
		}
		if !submissionSVGCaseIDRe.MatchString(item.CaseID) || seen[item.CaseID] {
			continue
		}
		seen[item.CaseID] = true
		out = append(out, SubmissionSVG{CaseID: item.CaseID, SVG: *item.SVG})
	}
	return out
}
