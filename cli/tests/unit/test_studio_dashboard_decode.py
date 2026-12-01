"""Studio dashboards carry the median engine decode rate, or why it is missing."""

from inferyard.contracts.engine_timing import SERVER_DEFINITION, capture_timings
from inferyard.reporting.studio_dashboard import _decode


def _row(predicted_n, predicted_ms, *, state="completed"):
    raw = {"cache_n": 0, "prompt_n": 10, "prompt_ms": 100.0, "predicted_n": predicted_n,
           "predicted_ms": predicted_ms}
    return {"execution_state": state, "engine_build_verified": False,
            "engine_timings": [capture_timings(raw, final=True, definition=SERVER_DEFINITION)]}


def test_decode_is_median_of_completed_requests():
    rows = [_row(11, 1000.0), _row(21, 1000.0), _row(31, 1000.0), _row(5, 1.0, state="failed")]
    assert _decode(rows) == (20.0, None)


def test_decode_missing_reports_most_common_reason():
    rows = [{"execution_state": "completed"}, {"execution_state": "completed"}]
    assert _decode(rows) == (None, "evidence_missing")
    assert _decode([]) == (None, "no_completed_requests")
