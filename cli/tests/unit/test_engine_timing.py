"""Pinned engine counters must not be replaced by client timing or visible text."""

from inferyard.contracts.engine_timing import capture_timings, engine_rates

RAW = {"cache_n": 20, "prompt_n": 80, "prompt_ms": 400, "predicted_n": 11, "predicted_ms": 500}


def row(raw=RAW, *, final=True, state="completed"):
    return {
        "execution_state": state,
        "engine_build_verified": True,
        "engine_timings": [capture_timings(raw, final=final)],
    }


def test_no_final_no_evidence_and_failure_never_infer_decode_from_e2e():
    unknown = row()
    unknown["engine_build_verified"] = False
    assert engine_rates(unknown)["L07"]["reason"] == "engine_build_unverified"
    assert engine_rates(row(final=False))["L07"]["reason"] == "final_engine_timings_missing"
    assert (
        engine_rates(
            {
                "execution_state": "completed",
                "completion_tokens": 12,
                "t_first_content_ns": 200_000_000,
                "t_terminal_ns": 1_200_000_000,
            }
        )["L07"]["reason"]
        == "evidence_missing"
    )
    assert engine_rates(row(state="failed"))["L07"]["reason"] == "request_not_completed"
    duplicate = row()
    duplicate["engine_timings"] *= 2
    assert engine_rates(duplicate)["L07"]["reason"] == "ambiguous_engine_timings"


def test_llama_server_timings_need_no_calibrated_build():
    from inferyard.contracts.engine_timing import SERVER_DEFINITION

    server = {
        "execution_state": "completed",
        "engine_build_verified": False,
        "engine_timings": [capture_timings(RAW, final=True, definition=SERVER_DEFINITION)],
    }
    rates = engine_rates(server)
    assert rates["L07"]["value"] == 10 / 0.5 and rates["L07"]["source"] == SERVER_DEFINITION
    assert rates["L06"]["value"] == 80 / 0.4
    prism = row()
    prism["engine_build_verified"] = False
    assert engine_rates(prism)["L07"]["reason"] == "engine_build_unverified"


def test_dashboard_decode_median_missing_and_throughput_schema():
    import pytest

    from inferyard.contracts.engine_timing import SERVER_DEFINITION
    from inferyard.contracts.schemas_studio_report import _validate_throughput
    from inferyard.errors import ContractError
    from inferyard.reporting.studio_dashboard import _decode

    def _drow(predicted_n, predicted_ms, *, state="completed"):
        raw = {"cache_n": 0, "prompt_n": 10, "prompt_ms": 100.0, "predicted_n": predicted_n, "predicted_ms": predicted_ms}
        return {"execution_state": state, "engine_build_verified": False, "engine_timings": [capture_timings(raw, final=True, definition=SERVER_DEFINITION)]}

    assert _decode([_drow(11, 1000.0), _drow(21, 1000.0), _drow(31, 1000.0), _drow(5, 1.0, state="failed")]) == (20.0, None)
    assert _decode([{"execution_state": "completed"}, {"execution_state": "completed"}]) == (None, "evidence_missing")
    assert _decode([]) == (None, "no_completed_requests")

    base = {
        "requests_per_second": 1.0, "requests_per_second_reason": None,
        "output_tokens_per_second": 2.0, "output_tokens_per_second_reason": None,
        "goodput_per_second": None, "goodput_per_second_reason": "x",
    }
    _validate_throughput({"throughput": base}, "run")
    _validate_throughput({"throughput": {**base, "decode_tokens_per_second": 3.0, "decode_tokens_per_second_reason": None}}, "run")
    for partial in ({"decode_tokens_per_second": 3.0}, {"decode_tokens_per_second_reason": "x"}):
        with pytest.raises(ContractError):
            _validate_throughput({"throughput": {**base, **partial}}, "run")
