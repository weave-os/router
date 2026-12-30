import asyncio
import math
import struct
import sys
from array import array
from functools import partial
from pathlib import Path
from types import SimpleNamespace

import numpy as np
import pytest

from hmm_sidecar.classifier_package import agent_flow_sidecar, gemini_embeddings
from hmm_sidecar.classifier_package.state_representation import (
    GEMINI_EMBEDDING_2_RAW_ROUTER_V5_ELEMENT,
)
from hmm_sidecar.inference_deadline import LastReadoutStore, infer_within_deadline
from hmm_sidecar.inference_work import drain_retained_inference


@pytest.fixture
def embed(monkeypatch):
    models = SimpleNamespace()
    client = SimpleNamespace(aio=SimpleNamespace(models=models))
    monkeypatch.setenv("HMM_GEMINI_TRANSPORT", "vertex")
    monkeypatch.setattr(gemini_embeddings, "_client", lambda *_: client)

    async def fetch(texts, provider, concurrency):
        models.embed_content = provider
        return await gemini_embeddings.embed_texts_uncached(
            texts,
            model="google/gemini-embedding-2",
            vertex_project="test",
            vertex_request_concurrency=concurrency,
        )

    return fetch


def vector(text):
    return SimpleNamespace(embeddings=[SimpleNamespace(values=[float(len(text))])])


async def test_refills_before_slowest_call_finishes_and_preserves_order(embed):
    calls = []
    refilled = asyncio.Event()

    async def provider(*, contents, **kwargs):
        calls.append(contents)
        if contents == "a":
            await refilled.wait()
        if contents == "ccc":
            refilled.set()
        return vector(contents)

    async with asyncio.timeout(2):
        vectors = await embed(["a", "bb", "ccc", "a"], provider, 2)
    assert calls == ["a", "bb", "ccc"]
    assert list(vectors.items()) == [("a", [1.0]), ("bb", [2.0]), ("ccc", [3.0])]


async def test_overlapping_requests_share_worker_capacity(embed):
    active = [0] * 8
    peak = [0] * 8
    total_peak = 0
    full = asyncio.Event()
    release = asyncio.Event()

    async def provider(*, contents, **kwargs):
        nonlocal total_peak
        index = int(contents.split("-")[0])
        active[index] += 1
        peak[index] = max(peak[index], active[index])
        total_peak = max(total_peak, sum(active))
        if total_peak == 48:
            full.set()
        try:
            await release.wait()
            return vector(contents)
        finally:
            active[index] -= 1

    async with asyncio.timeout(2), asyncio.TaskGroup() as group:
        for i in range(len(active)):
            group.create_task(embed([f"{i}-{j}" for j in range(24)], provider, 12))
        await full.wait()
        release.set()
    assert total_peak == 48
    assert max(peak) == 12


async def test_expired_slot_waiters_yield_to_fresh_inference(embed):
    store = LastReadoutStore()
    full = asyncio.Event()
    release = asyncio.Event()
    calls = []

    async def provider(*, contents, **kwargs):
        calls.append(contents)
        if len(calls) == 48:
            full.set()
        await release.wait()
        return vector(contents)

    async def classify(session, deadline):
        async def infer():
            texts = [f"{session}-{i}" for i in range(12)]
            return await embed(texts, provider, 12), None

        store.put(session, "prior")
        return await infer_within_deadline(
            infer=infer, session_id=session, store=store, deadline_seconds=deadline
        )

    async with asyncio.timeout(3):
        holders = asyncio.gather(*(classify(f"holder-{i}", 0.05) for i in range(4)))
        await full.wait()
        expired = await asyncio.gather(
            *(classify(f"expired-{i}", 0.05) for i in range(4))
        )
        assert all(result.degraded for result in [*await holders, *expired])
        fresh = asyncio.create_task(classify("fresh", 1))
        await asyncio.sleep(0)
        release.set()
        assert not (await fresh).degraded
        await drain_retained_inference(1, lambda: None)
    assert len(calls) == 60
    assert all(text.startswith("fresh-") for text in calls[48:])
    for i in range(4):
        assert len(store.get(f"holder-{i}").readout) == 12
        assert store.get(f"expired-{i}").readout == "prior"


@pytest.mark.parametrize(
    ("failure", "expected"),
    [
        (ValueError, gemini_embeddings.EmbeddingError),
        (asyncio.CancelledError, asyncio.CancelledError),
    ],
)
async def test_provider_error_stops_outstanding_work(embed, failure, expected):
    started = asyncio.Event()
    stopped = asyncio.Event()

    async def provider(*, contents, **kwargs):
        if contents == "bad":
            await started.wait()
            raise failure()
        started.set()
        try:
            await asyncio.Event().wait()
        finally:
            stopped.set()

    with pytest.raises(expected):
        async with asyncio.timeout(2):
            await embed(["slow", "bad", "queued"], provider, 2)
    assert stopped.is_set()


class CacheOnlySidecar(agent_flow_sidecar.AgentFlowHMMSidecar):
    sequence_representation = GEMINI_EMBEDDING_2_RAW_ROUTER_V5_ELEMENT
    embedding_model = "google/gemini-embedding-2"

    async def _ainfer_state_vectors(self, turns, state_vectors, **kwargs):
        return [list(state_vector) for state_vector in state_vectors]

    sequence_contract = {
        "feature_schema": {"categorical_dim": 13},
        "state_dimension": 3,
    }

    async def embed(self, text):
        return await self.ainfer_turns([agent_flow_sidecar.LiveFlowTurn(text)])


@pytest.fixture
def cached_sidecar(monkeypatch):
    models = SimpleNamespace()
    client = SimpleNamespace(aio=SimpleNamespace(models=models))
    monkeypatch.setenv("HMM_GEMINI_TRANSPORT", "vertex")
    monkeypatch.setattr(gemini_embeddings, "_client", lambda *_: client)
    monkeypatch.setattr(agent_flow_sidecar, "EMBEDDING_CACHE_MAX_TEXTS", 1)

    def build(provider):
        models.embed_content = provider
        return CacheOnlySidecar(
            workweave_dir=Path("."), bundle_dir=Path("unused"), vertex_project="test"
        )

    return build


async def test_cache_packs_vectors_without_changing_any_bit(cached_sidecar):
    values = [-0.0, 5e-324, sys.float_info.max, math.nextafter(1, 2), 0.1, 1 / 3] * 512
    exact = struct.pack(f"={len(values)}d", *values)

    async def provider(**kwargs):
        return SimpleNamespace(embeddings=[SimpleNamespace(values=values)])

    sidecar = cached_sidecar(provider)
    (fetched,) = await sidecar.embed("text")
    (cached,) = await sidecar.embed("text")

    assert struct.pack(f"={len(values)}d", *fetched) == exact
    assert struct.pack(f"={len(values)}d", *cached) == exact
    assert sidecar._embedding_cache["text"].tobytes() == exact


@pytest.mark.parametrize("failure", [None, ValueError, asyncio.CancelledError])
async def test_embedding_cache_shares_fetches_and_recovers(cached_sidecar, failure):
    calls = []
    failures = [failure] if failure else []

    async def provider(*, contents, **kwargs):
        calls.append(contents)
        await asyncio.sleep(0)
        if failures:
            raise failures.pop()()
        return vector(contents)

    sidecar = cached_sidecar(provider)
    outcomes = await asyncio.gather(
        sidecar.embed("one"), sidecar.embed("one"), return_exceptions=True
    )
    assert calls == ["one"]
    if failure:
        assert all(isinstance(outcome, BaseException) for outcome in outcomes)
        assert not sidecar._embedding_cache
    else:
        assert outcomes == [[[3.0]], [[3.0]]]

    calls.clear()
    assert [await sidecar.embed(text) for text in ("one", "three", "one")] == [
        [[3.0]],
        [[5.0]],
        [[3.0]],
    ]
    assert calls == (["one"] if failure else []) + ["three", "one"]
    assert len(sidecar._embedding_cache) == 1


@pytest.mark.parametrize("pack", [list, partial(array, "d")])
def test_element_chain_reads_packed_vectors_and_rejects_non_finite(
    cached_sidecar, pack
):
    sidecar = cached_sidecar(None)
    turns = [agent_flow_sidecar.LiveFlowTurn("a"), agent_flow_sidecar.LiveFlowTurn("b")]
    first, second = [0.1, -0.0, 5e-324], [1 / 3, 2.0, sys.float_info.max]

    features = sidecar._raw_feature_matrix(turns, [pack(first), pack(second)])
    width = 13 + 1
    expected = np.array([first + [0.0] * width, second + [0.0] * 13 + [1.0]])
    assert features.tobytes() == expected.tobytes()

    for position, value in enumerate([math.nan, math.inf, -math.inf]):
        broken = list(second)
        broken[position] = value
        with pytest.raises(
            agent_flow_sidecar.AgentFlowSidecarError,
            match="state encoder returned a non-finite vector",
        ):
            sidecar._raw_feature_matrix(turns, [pack(first), pack(broken)])


@pytest.mark.parametrize("fail_shared", [False, True])
async def test_completed_embedding_is_reusable_while_peer_is_pending(
    monkeypatch, fail_shared
):
    monkeypatch.setattr(agent_flow_sidecar, "EMBEDDING_CACHE_MAX_TEXTS", 1)
    started, ready, release = asyncio.Event(), asyncio.Event(), asyncio.Event()
    calls = []

    async def fetch(texts, **kwargs):
        calls.append(texts)
        if "shared" in texts:
            started.set()
            await release.wait()
            if fail_shared:
                raise ValueError("shared fetch failed")
        else:
            ready.set()
        return {text: [float(len(text))] for text in texts}, None

    sidecar = CacheOnlySidecar(
        workweave_dir=Path("."), bundle_dir=Path("unused"), embed_uncached=fetch
    )
    turn = agent_flow_sidecar.LiveFlowTurn
    async with asyncio.timeout(2):
        owner = asyncio.create_task(sidecar.embed("shared"))
        await started.wait()
        mixed = asyncio.create_task(sidecar.ainfer_turns([turn("shared"), turn("new")]))
        await ready.wait()
        try:
            assert not mixed.done()
            result, timing = await sidecar.ainfer_turns_with_timings([turn("new")])
        finally:
            release.set()
            outcomes = await asyncio.gather(owner, mixed, return_exceptions=True)

    assert calls == [["shared"], ["new"]]
    assert result == [[3.0]]
    assert timing.embed_cache_hits == 1
    assert sidecar._embed_cache_misses_total == 2
    if fail_shared:
        assert all(isinstance(outcome, ValueError) for outcome in outcomes)
        assert list(sidecar._embedding_cache) == ["new"]
        assert sidecar._embed_cache_evictions_total == 0
    else:
        assert outcomes == [[[6.0]], [[6.0], [3.0]]]
        assert list(sidecar._embedding_cache) == ["shared"]
        assert sidecar._embed_cache_evictions_total == 1
