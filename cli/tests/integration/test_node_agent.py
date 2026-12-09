import asyncio
from pathlib import Path

from inferyard.node.credentials import load_config, save_pairing
from tests.integration.test_node_pairing import certificates
from tests.integration.test_runner import scenario as runner_scenario

scenario = runner_scenario


def make_state(tmp_path: Path, paths: dict, port: int) -> Path:
    response = {
        "node_id": "node-test",
        "ca_cert_pem": paths["ca"].read_text(),
        "client_cert_pem": paths["cert"].read_text(),
        "client_key_pem": paths["key"].read_text(),
        "hub_addrs": [f"127.0.0.1:{port}"],
    }
    state = tmp_path / "agent-state"
    save_pairing(state, response, ca_sha256=paths["fingerprint"], autostart_mode="none")
    return state


def test_interrupted_batch_report_export_marks_resumable_run(tmp_path, scenario):
    from inferyard.application.execution import execute_async
    from inferyard.node.report_export import export_report
    from tests.integration.test_batch_runner import batch

    request, deps = batch(tmp_path, scenario)

    async def cancel_batch():
        task = asyncio.create_task(execute_async(request, deps))
        while len(scenario[2]) < 1 and not task.done():
            await asyncio.sleep(0.001)
        task.cancel()
        return await task

    code, result = asyncio.run(cancel_batch())
    assert code == 130
    interrupted_run = Path(result.details["runs"][0]).resolve()
    exported = export_report(
        state_dir=tmp_path / "state",
        run_path=str(interrupted_run),
        out=str(tmp_path / "exported"),
    )
    assert exported["resumable_run_paths"] == [str(interrupted_run)]
    assert exported["rerunnable_run_paths"] == []


def test_pairing_records_the_uv_selected_by_the_join_script(tmp_path, monkeypatch):
    paths = certificates(tmp_path)
    uv = str(tmp_path / "bin" / "uv")
    monkeypatch.setenv("INFERYARD_UV", uv)
    state = make_state(tmp_path, paths, 1)
    assert load_config(state)["uv_path"] == uv
