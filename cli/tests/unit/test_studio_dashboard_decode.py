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


def test_throughput_semantics_require_decode_value_and_reason_together():
    import pytest

    from inferyard.contracts.schemas_studio_report import _validate_throughput
    from inferyard.errors import ContractError

    base = {
        "requests_per_second": 1.0, "requests_per_second_reason": None,
        "output_tokens_per_second": 2.0, "output_tokens_per_second_reason": None,
        "goodput_per_second": None, "goodput_per_second_reason": "x",
    }
    _validate_throughput({"throughput": base}, "run")  # older reports omit both keys
    _validate_throughput(
        {"throughput": {**base, "decode_tokens_per_second": 3.0,
                        "decode_tokens_per_second_reason": None}}, "run")
    for partial in ({"decode_tokens_per_second": 3.0}, {"decode_tokens_per_second_reason": "x"}):
        with pytest.raises(ContractError):
            _validate_throughput({"throughput": {**base, **partial}}, "run")
