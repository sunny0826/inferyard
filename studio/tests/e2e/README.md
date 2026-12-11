# Studio e2e suite

Boundary-level pure-Go end-to-end tests executing the Go `cmd/inferyard` CLI and in-process Go Studio/RemoteNode runtimes against a fake engine (the Go test binary re-executing itself) in isolated temporary host/workspace directories.

From `studio/`:

```sh
mise exec -- go test ./tests/e2e/ -count=1 -timeout 900s -v
```

Environment variables:

- `INFERYARD_E2E_CLI`: explicit `inferyard` executable path (otherwise built once per test process from `./cmd/inferyard` with `CGO_ENABLED=0`).
- `INFERYARD_E2E_ROOT`: fresh directory to retain workspace, host state, and `transcript.jsonl` after the run.
- `STUDIO_SPEED_E2E_ROOT`: fresh directory to retain `TestContextSpeedPublicCLI` fixtures and output.
- `INFERYARD_POLYSTRATA_E2E`: set to `1` (or run `mise run test:studio:e2e:polystrata` from the repo root) to execute `TestPolystrataRealLifecycle` against an existing local PolyStrata installation and its smallest-spec model without downloading weights. Assets are staged into an isolated temporary workspace (APFS Copy-on-Write clone on macOS) and verified to leave host `~/.inferyard` untouched.
- `INFERYARD_POLYSTRATA_INSTALLATION`: optional explicit path to `installation.json` for `TestPolystrataRealLifecycle` (auto-discovers `~/.inferyard/engines/polystrata*/installation.json`, Studio `settings.json`, or `~/PolyStrata/installation.json`).
- `INFERYARD_BONSAI_E2E`: set to `1` (or run `mise run test:studio:e2e:bonsai` from the repo root) to execute `TestBonsaiRealLifecycle` against an existing local `llama.cpp` (PrismML Fork) build (`>= b12232`) and local Bonsai 2.5 27B (`PTQ1_0` / `PQ2_0`) GGUF weights without downloading assets. Assets are staged via APFS Copy-on-Write into an isolated workspace and verified to leave host `~/.inferyard` untouched.
- `INFERYARD_BONSAI_ENGINE`: optional explicit `llama.cpp` (PrismML Fork) directory or `llama-server` executable for `TestBonsaiRealLifecycle` (auto-discovers `~/.inferyard/engines` and Studio `settings.json`).
- `INFERYARD_BONSAI_MODEL`: optional explicit Bonsai 2.5 GGUF file or directory for `TestBonsaiRealLifecycle` (auto-discovers `~/.inferyard/models` and Studio `settings.json`, preferring the smallest file for execution).
- `INFERYARD_LAN_E2E`: set to `1` (or run `mise run test:studio:e2e:lan` from the repo root) to execute `TestRemoteNodeHostInterfacesAndHyperVFilter` and `TestRemoteNodeLANRealBroadcast` on a physical LAN. `TestRemoteNodeHostInterfacesAndHyperVFilter` inspects the **Hub host's** live interfaces (so verifying Windows Hyper-V external `vEthernet` preservation requires running the Go test on a Hyper-V-enabled Windows Hub host). `TestRemoteNodeLANRealBroadcast` starts a real Go Hub with live host interface detection, prints the two-step zero-IP commands (`inferyardd node join <CODE> --state-dir <tmp> --no-autostart` with `--discover-port` when non-default, followed by `inferyardd node connect --state-dir <tmp>`) for a second LAN peer, approves pairing, and verifies cross-host mTLS `RefreshNodeDevice` RPC. Optional overrides: `INFERYARD_LAN_HUB_PORT`, `INFERYARD_LAN_READY_FILE`, `INFERYARD_LAN_WAIT_TIMEOUT`, `INFERYARD_LAN_AGENT_TIMEOUT`, `INFERYARD_LAN_SKIP_AGENT=1`.

Boundary E2E tests inject isolated `INFERYARD_HOST_LOCK_DIR` per subprocess and stage fake engines with a local sidecar marker so tests run in parallel by default without Python or `uv` (setting `INFERYARD_E2E_ROOT` disables `t.Parallel` to keep a single output directory intact).
