import asyncio
from types import SimpleNamespace

import pytest

from hmm_sidecar.classifier_package import gemini_embeddings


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


async def test_provider_error_stops_outstanding_work(embed):
    started = asyncio.Event()
    stopped = asyncio.Event()

    async def provider(*, contents, **kwargs):
        if contents == "bad":
            await started.wait()
            raise ValueError("invalid")
        started.set()
        try:
            await asyncio.Event().wait()
        finally:
            stopped.set()

    async with asyncio.timeout(2):
        with pytest.raises(gemini_embeddings.EmbeddingError):
            await embed(["slow", "bad", "queued"], provider, 2)
    assert stopped.is_set()
