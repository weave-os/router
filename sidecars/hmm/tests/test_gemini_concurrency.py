import asyncio
from types import SimpleNamespace

import pytest

from hmm_sidecar.classifier_package import gemini_embeddings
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
