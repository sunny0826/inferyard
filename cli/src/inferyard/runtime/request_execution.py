"""One serial request lifecycle, shared by single, fixed and duration trial drivers."""

from __future__ import annotations

import asyncio
import time
from contextlib import suppress

from inferyard.adapters.http_stream import ResponseState
from inferyard.adapters.requests import request_body
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.contracts.json_digest import JSONRecord
from inferyard.contracts.validation import validate_document
from inferyard.errors import ContractError, EvidenceError, PreflightError
from inferyard.evidence.reference import messages_sha256
from inferyard.runtime.service_observation import clean_observed, native, observe_service

_SCORER_RUNTIME_ERRORS = (ContractError, ValueError, TypeError, LookupError, ArithmeticError, RuntimeError)


class TrialRequests:
    def __init__(self, store, config, bundle, adapter, sampler, sampler_task, lock, guard, files, *, scorer=score_case):
        self.store, self.config, self.bundle = store, config, bundle
        self.adapter, self.sampler, self.sampler_task = adapter, sampler, sampler_task
        self.adapter.capture_arrivals = True
        self.lock, self.guard, self.files, self.scorer = lock, guard, files, scorer
        from inferyard.registry import registered_score

        self.unscorable, self.ordinal, self.formal_started, self.next_formal = False, 0, False, 0
        self.cancellation_reason = "user_cancelled"
        self.builtin_scorer = scorer in (score_case, registered_score)
        self.scoring = getattr(store, "scoring_context", None) or ScoringContext()
        if self.builtin_scorer:
            self.scoring.prepare([c for c in bundle["cases"] if c["case_id"] in store.selected])
        self.cases = {case["case_id"]: case for case in bundle["cases"]}

    async def idle(self, phase: str = "probe", key: str | None = None) -> bool:
        return await observe_service(
            self.adapter, self.config["execution"]["idle_wait_seconds"], self.store, phase, key
        )

    def _boundary(self, name: str) -> None:
        if hasattr(self.sampler, "boundary"):
            self.sampler.boundary(name)

    def _resolve_case(self, phase: str, prompt: str, index: int | None) -> JSONRecord | None:
        if phase == "formal":
            duration = getattr(self.store, "duration_protocol", None)
            limit = duration["max_requests"] if duration else len(self.store.selected)
            if index != self.next_formal or index >= limit:
                raise EvidenceError("formal_request_out_of_order")
            case = self.cases[self.store.selected[index % len(self.store.selected)]]
            if prompt != case["prompt"]:
                raise EvidenceError("formal_prompt_differs_from_plan")
            return case
        if phase not in ("probe", "warmup") or index is not None:
            raise EvidenceError("invalid_request_phase")
        return None

    async def _check_preconditions(self, phase: str, admission_deadline_ns: int | None) -> bool:
        if self.lock.fd is None:
            raise PreflightError("host_lock_not_held")
        if getattr(self.adapter, "local_profile", False):
            self.guard(self.config, self.files, service=False)
        else:
            self.guard(self.config, self.files)
        if self.sampler_task.done():
            await self.sampler_task
            raise EvidenceError("sampler_stopped_early")
        if not await self.idle(phase):
            self.lock.dirty(self.store.run_id, self.config["endpoint"], "pre_request_idle_unknown", kind=self.store.kind)
            raise PreflightError("service_not_idle")
        return admission_deadline_ns is None or time.monotonic_ns() < admission_deadline_ns

    def _prepare_body(self, phase: str, prompt: str, stream: bool) -> tuple[str, JSONRecord]:
        self.ordinal += 1
        key = f"{self.store.run_id}-{phase}-{self.ordinal}"
        body = request_body(self.config, prompt, stream=stream)
        if getattr(self.store, "cache_protocol", None):
            from inferyard.contracts.engine_profiles import request_value

            body["cache_prompt"], body["n_cache_reuse"] = request_value(self.config, phase, self.ordinal), 0
        if getattr(self.store, "strict_output", False):
            body["ignore_eos"] = True
        if hasattr(self.adapter, "prepare_request"):
            body = self.adapter.prepare_request(body)
        self.store.prepare_request(key, phase, self.ordinal, body)
        self.lock.dirty(self.store.run_id, self.config["endpoint"], key, kind=self.store.kind)
        self.sampler.set_phase(phase, key)
        if hasattr(self.sampler, "before_request"):
            self.sampler.before_request()
        return key, body

    async def _handle_cancelled(
        self, phase: str, key: str, started_ns: int | None, dispatch_ns: int, *, use_started: bool,
    ) -> None:
        if started_ns is not None:
            fallback_ns = started_ns if use_started else dispatch_ns
            state = self.adapter.last_state or ResponseState(fallback_ns)
            error = self.cancellation_reason + ("" if self.adapter.last_state else "_before_send")
            self.store.event("request_finished", phase, key, state.terminal(time.monotonic_ns(), error, "cancelled"))
            self._boundary("request_end")
        residual_key = key if started_ns is not None else None
        self.sampler.set_phase("residual", residual_key)
        if await self.idle("residual", residual_key):
            if self.adapter.last_state is None and not getattr(self.adapter, "native_uncertain", False):
                self.lock.clean()
            else:
                with suppress(PreflightError):
                    clean_observed(self.lock, self.adapter, self.store, run_id=self.store.run_id, key=residual_key)

    async def _await_generation(
        self, generation: asyncio.Task[JSONRecord | None], phase: str, key: str,
        state_ref: list[int | None], dispatch_ns: int, *, use_started: bool,
    ) -> JSONRecord | None:
        try:
            done, _ = await asyncio.wait([generation, self.sampler_task], return_when=asyncio.FIRST_COMPLETED)
            if self.sampler_task in done:
                generation.cancel()
                await asyncio.gather(generation, return_exceptions=True)
                raise EvidenceError("sampler_failed")
            return await generation
        except asyncio.CancelledError:
            generation.cancel()
            result = (await asyncio.gather(generation, return_exceptions=True))[0]
            if isinstance(result, BaseException) and not isinstance(result, asyncio.CancelledError):
                raise result from None
            await self._handle_cancelled(phase, key, state_ref[0], dispatch_ns, use_started=use_started)
            raise
        except BaseException:
            generation.cancel()
            await asyncio.gather(generation, return_exceptions=True)
            raise

    def _score_completed(self, case: JSONRecord, terminal: JSONRecord) -> JSONRecord:
        if self.adapter.last_state.redacted or self.store.redactor.contains_secret(case):
            return self.scoring.missing(case["category"], "redacted_scoring_input")
        try:
            if self.builtin_scorer:
                score = self.scoring.score(
                    case["case_id"], terminal["content"], self.bundle["answer_policy"],
                    finish_reason=terminal.get("raw_finish_reason"),
                )
            else:
                score = self.scorer(case, terminal["content"], self.bundle["answer_policy"])
                validate_document("score", score)
        except EvidenceError:
            raise
        except _SCORER_RUNTIME_ERRORS:
            return self.scoring.missing(case["category"], "scorer_exception")
        if score["category"] != case["category"] or score["scorer_sha256"] != self.store.scorer_sha256:
            raise EvidenceError("scorer_identity_mismatch")
        return score

    def _maybe_sample_cycle_rss(self, phase: str) -> None:
        if (
            phase == "formal"
            and getattr(self.store, "duration_protocol", None)
            and self.next_formal % len(self.store.selected) == 0
            and hasattr(self.sampler, "idle_cycle_rss")
        ):
            self.sampler.idle_cycle_rss()

    async def _finalize_terminal(
        self, phase: str, key: str, case: JSONRecord | None, terminal: JSONRecord,
    ) -> JSONRecord:
        self.store.event("request_finished", phase, key, terminal, monotonic_ns=terminal["t_terminal_ns"])
        self._boundary("request_end")
        self.sampler.set_phase("residual", key)
        idle = await self.idle("residual", key)
        if native(self.adapter) and terminal["execution_state"] == "failed":
            raise PreflightError("native_generation_failed:" + terminal["error_category"])
        if not idle:
            raise PreflightError("service_stop_unconfirmed")
        clean_observed(self.lock, self.adapter, self.store, run_id=self.store.run_id, key=key)
        self._maybe_sample_cycle_rss(phase)
        self._boundary("idle")
        self.sampler.set_phase("scoring", key)
        score = None
        if case is not None and terminal["execution_state"] == "completed":
            score = self._score_completed(case, terminal)
            self.store.event("score", "scoring", key, score)
        if getattr(self.adapter, "halt_on_failed", False) and terminal["execution_state"] == "failed":
            raise PreflightError("lab_generation_failed")
        if score and score["quality_state"] == "unscorable":
            self.unscorable = True
        return terminal

    async def one(
        self, phase: str, prompt: str, *, index: int | None = None,
        stream: bool = True, admission_deadline_ns: int | None = None,
    ) -> JSONRecord | None:
        case = self._resolve_case(phase, prompt, index)
        if not await self._check_preconditions(phase, admission_deadline_ns):
            return None
        key, body = self._prepare_body(phase, prompt, stream)
        started_ref: list[int | None] = [None]
        declined = False

        def start_request(send_ns: int) -> bool:
            nonlocal declined
            if admission_deadline_ns is not None and send_ns >= admission_deadline_ns:
                declined = True
                return False
            msgs = self.store.redactor.clean(body["messages"]) if self.store.redactor.secrets else body["messages"]
            self.store.event(
                "request_started", phase, key,
                {
                    "case_id": case["case_id"] if case else None, "plan_index": index, "attempt": 1,
                    "body": {
                        "model": body["model"], "messages_sha256": messages_sha256(msgs),
                        "stream": stream, "generation": self.config["generation"],
                    },
                },
                monotonic_ns=send_ns,
            )
            started_ref[0] = send_ns
            if phase == "formal":
                self.formal_started = True
                self.next_formal += 1
            return True

        if admission_deadline_ns is None:
            start_request(time.monotonic_ns())

        def emit(kind: str, data: JSONRecord, timestamp: int) -> None:
            self.store.event(kind, phase, key, data, monotonic_ns=timestamp)
            if kind == "arrival_capture":
                self._boundary("request_start")

        self.adapter.last_state = None
        dispatch_ns = time.monotonic_ns()
        options = {"before_send": start_request} if admission_deadline_ns is not None else {}
        generation = asyncio.create_task(
            self.adapter.generate(body, self.config["execution"]["timeout_seconds"], emit, **options)
        )
        terminal = await self._await_generation(
            generation, phase, key, started_ref, dispatch_ns, use_started=admission_deadline_ns is not None,
        )
        if terminal is None:
            if not declined or started_ref[0] is not None or self.adapter.last_state is not None:
                raise EvidenceError("request_terminal_missing")
            self.sampler.set_phase("residual", None)
            if not await self.idle("residual"):
                raise PreflightError("service_stop_unconfirmed")
            clean_observed(self.lock, self.adapter, self.store, run_id=self.store.run_id, key=None)
            return None
        return await self._finalize_terminal(phase, key, case, terminal)
