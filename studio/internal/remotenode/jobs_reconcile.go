package remotenode

import (
	"os"
	"path/filepath"
	"time"
)

var legacyJobStates = map[string]string{
	"finished":    "done",
	"error":       "failed",
	"blocked":     "failed",
	"interrupted": "failed",
}

// reconcileJobsOnTakeover marks pre-restart running/starting/queued jobs as failed
// once when this agent actually becomes the active node owner (never in NewAgent).
func (a *Agent) reconcileJobsOnTakeover() {
	if a.bridge != nil && a.bridge.IsRunning() {
		a.jobsReconciled.Store(true)
		return
	}
	if a.jobsReconciled.CompareAndSwap(false, true) {
		reconcileStaleJobsOnDisk(a.creds.StateDir)
	}
}

// onBridgeExit reconciles any jobs left running when the Python RPC bridge exits
// while this Go agent remains the active owner.
func (a *Agent) onBridgeExit() {
	if a.superseded.Load() {
		return
	}
	reconcileStaleJobsOnDisk(a.creds.StateDir)
}

// reconcileStaleJobsOnDisk mirrors Python JobRunner.__init__: any job still marked
// starting/running/queued from before this agent took ownership is transitioned to
// failed (agent_restarted) so cleanup and upgrade guards never see phantom run_active.
func reconcileStaleJobsOnDisk(stateDir string) {
	jobsDir := filepath.Join(stateDir, "jobs")
	entries, err := os.ReadDir(jobsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() {
			reconcileSingleJobFile(filepath.Join(jobsDir, ent.Name(), "job.json"))
		}
	}
}

func normalizedJobState(doc map[string]any) string {
	rawState, _ := doc["state"].(string)
	if rawState == "" {
		rawState, _ = doc["status"].(string)
	}
	if rawState == "" {
		return "failed"
	}
	if mapped, exists := legacyJobStates[rawState]; exists {
		return mapped
	}
	return rawState
}

func isActiveJobState(state string) bool {
	return state == "running" || state == "starting" || state == "queued"
}

func reconcileSingleJobFile(path string) {
	doc, err := readExistingJSONMap(path)
	if err != nil || doc == nil {
		return
	}
	jobID, ok := doc["job_id"].(string)
	if !ok || jobID == "" || !isActiveJobState(normalizedJobState(doc)) {
		return
	}
	if _, hasTaskID := doc["task_id"]; !hasTaskID {
		doc["task_id"] = jobID
	}
	doc["state"] = "failed"
	doc["status"] = "failed"
	if code, exists := doc["code"]; !exists || code == nil {
		doc["code"] = 4
	}
	if finished, _ := doc["finished_at"].(string); finished == "" {
		doc["finished_at"] = time.Now().UTC().Format(time.RFC3339)
	}
	doc["error"] = map[string]any{
		"code":        "agent_restarted",
		"message":     "node agent restarted before benchmark completed",
		"limitations": []string{"agent_restarted"},
	}
	_ = writeAtomicPrivateJSON(path, doc)
}
