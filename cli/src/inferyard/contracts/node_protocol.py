"""Cross-process job and service event constants shared by InferYard node workers."""

from __future__ import annotations

METHOD_JOB_SPEED_RESULT = "job.speed_result"
JOB_ACTION_CANDIDATE_RUN = "candidate_run"
JOB_ACTION_CONTEXT_SPEED = "context_speed"

EVENT_SERVICE_UPDATED = "service.updated"
EVENT_SERVICE_EXITED = "service.exited"
EVENT_JOB_UPDATED = "job.updated"
EVENT_JOB_PROGRESS = "job.progress"

CANCEL_MARKER_FILENAME = "cancel.json"
