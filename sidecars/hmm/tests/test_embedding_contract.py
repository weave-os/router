from __future__ import annotations

import asyncio
from typing import Any

import httpx
import numpy as np
import pytest
import respx
from httpx import Response

import hmm_sidecar.embeddings as embedding_module
from hmm_sidecar.embeddings import (
    CachedEmbedder,
    EmbeddingError,
    GoogleEmbedder,
    OpenAICompatibleEmbedder,
    verify_embedding_contract,
)
from hmm_sidecar.schemas import EmbeddingContract


class FakeEmbedder:
    def __init__(self, vector: list[float]) -> None:
        self.vector = vector

    async def embed(self, texts: list[str]) -> list[list[float]]:
        return [self.vector for _ in texts]


class DelayedEmbedder:
    def __init__(self) -> None:
        self.started = asyncio.Event()
        self.release = asyncio.Event()

    async def embed(self, texts: list[str]) -> list[list[float]]:
        if texts == ["delayed"]:
            self.started.set()
            await self.release.wait()
        return [[1.0, 2.0, 3.0] for _ in texts]


def contract() -> EmbeddingContract:
    return EmbeddingContract(
        model="google/gemini-embedding-2",
        dimensions=3,
        probe_text="probe",
        probe_vector_file="probe.npy",
        minimum_cosine_similarity=0.99999,
    )


async def test_accepts_the_artifact_embedding_space() -> None:
    reference = np.asarray([1.0, 2.0, 3.0])

    similarity = await verify_embedding_contract(
        FakeEmbedder([1.0, 2.0, 3.0]), contract(), reference
    )

    assert similarity == pytest.approx(1.0)


async def test_rejects_an_incompatible_same_dimension_embedding() -> None:
    reference = np.asarray([1.0, 0.0, 0.0])

    with pytest.raises(EmbeddingError, match="incompatible"):
        await verify_embedding_contract(
            FakeEmbedder([0.0, 1.0, 0.0]), contract(), reference
        )


async def test_rejects_wrong_embedding_dimensions() -> None:
    with pytest.raises(EmbeddingError, match="shape"):
        await verify_embedding_contract(
            FakeEmbedder([1.0, 2.0]), contract(), np.asarray([1.0, 2.0, 3.0])
        )


@respx.mock
async def test_google_provider_uses_the_artifact_model_and_dimensions(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GOOGLE_API_KEY", "test-key")
    monkeypatch.setenv("HMM_EMBEDDING_MODEL", "google/gemini-embedding-2")
    request = respx.post(
        "https://generativelanguage.googleapis.com/v1beta/models/"
        "gemini-embedding-2:batchEmbedContents?key=test-key"
    ).mock(return_value=Response(200, json={"embeddings": [{"values": [1, 2, 3]}]}))

    vectors = await GoogleEmbedder(contract()).embed(["hello"])

    assert vectors == [[1, 2, 3]]
    assert request.called
    body = request.calls.last.request.content.decode()
    assert '"model":"models/gemini-embedding-2"' in body
    assert '"outputDimensionality":3' in body


@respx.mock
async def test_openai_compatible_provider_restores_response_order(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("HMM_EMBEDDING_BASE_URL", "https://embed.example/v1")
    monkeypatch.setenv("HMM_EMBEDDING_API_KEY", "test-key")
    respx.post("https://embed.example/v1/embeddings").mock(
        return_value=Response(
            200,
            json={
                "data": [
                    {"index": 1, "embedding": [4, 5, 6]},
                    {"index": 0, "embedding": [1, 2, 3]},
                ]
            },
        )
    )

    vectors = await OpenAICompatibleEmbedder(contract()).embed(["a", "b"])

    assert vectors == [[1, 2, 3], [4, 5, 6]]


@respx.mock
async def test_openai_compatible_provider_failure_raises_the_frozen_embedding_error(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("HMM_EMBEDDING_BASE_URL", "https://embed.example/v1")
    respx.post("https://embed.example/v1/embeddings").mock(return_value=Response(503))

    with pytest.raises(EmbeddingError, match="status 503"):
        await OpenAICompatibleEmbedder(contract()).embed(["a"])


@pytest.mark.parametrize(
    "bad_vector",
    [
        [True, 0.5],
        [False, 0.5],
        ["1.5", 0.5],
        [[1], 0.5],
        [float("nan"), 0.5],
        [float("inf"), 0.5],
        pytest.param([10**400, 0.5], id="overflow"),
        None,
        1.5,
    ],
)
async def test_cache_rejects_malformed_provider_vectors(bad_vector: Any) -> None:
    inner = FakeEmbedder(bad_vector)
    embedder = CachedEmbedder(inner, dimensions=2)

    with pytest.raises(EmbeddingError):
        await embedder.embed(["text"])
    assert "text" not in embedder.cache

    inner.vector = [1, 0.5]
    vectors, stats = await embedder.embed_with_stats(["text"])
    assert stats.fetched == 1
    np.testing.assert_array_equal(vectors[0], [1.0, 0.5])


async def test_cache_returns_hits_that_are_evicted_during_a_concurrent_fetch(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(embedding_module, "MAX_CACHE_ITEMS", 1)
    inner = DelayedEmbedder()
    embedder = CachedEmbedder(inner, dimensions=3)
    await embedder.embed(["cached"])

    delayed = asyncio.create_task(embedder.embed(["cached", "delayed"]))
    await inner.started.wait()
    await embedder.embed(["evicting"])
    inner.release.set()

    vectors = await delayed

    assert len(vectors) == 2
    np.testing.assert_array_equal(vectors[0], [1.0, 2.0, 3.0])
    np.testing.assert_array_equal(vectors[1], [1.0, 2.0, 3.0])


async def test_embed_stats_count_only_the_texts_that_crossed_the_network() -> None:
    """The fetched count is the signal the timing log exists to expose.

    The policy embeds the whole conversation on every turn, so a warm cache must
    leave only the new text to fetch. Counting requested texts instead of misses
    would report a constant batch size and hide the cache working (or not).
    """

    class CountingEmbedder:
        def __init__(self) -> None:
            self.calls: list[list[str]] = []

        async def embed(self, texts: list[str]) -> list[list[float]]:
            self.calls.append(list(texts))
            return [[1.0, 2.0, 3.0] for _ in texts]

    inner = CountingEmbedder()
    embedder = CachedEmbedder(inner, dimensions=3)

    _, first = await embedder.embed_with_stats(["turn-1", "turn-2"])
    assert (first.requested, first.unique, first.cached, first.fetched) == (2, 2, 0, 2)

    # Next turn of the same conversation: two texts already seen, one new.
    _, second = await embedder.embed_with_stats(["turn-1", "turn-2", "turn-3"])
    assert (second.requested, second.unique, second.cached, second.fetched) == (
        3,
        3,
        2,
        1,
    )
    assert inner.calls == [["turn-1", "turn-2"], ["turn-3"]]


async def test_embed_stats_collapse_duplicate_texts() -> None:
    """Duplicate turns are embedded once, and the stats must say so."""

    inner = FakeEmbedder([1.0, 2.0, 3.0])
    embedder = CachedEmbedder(inner, dimensions=3)

    vectors, stats = await embedder.embed_with_stats(["same", "same", "same"])

    assert len(vectors) == 3
    assert (stats.requested, stats.unique, stats.fetched) == (3, 1, 1)


async def test_embed_returns_the_same_vectors_with_or_without_stats() -> None:
    """embed() is the compatibility wrapper; it must not drift from the stats path."""

    inner = FakeEmbedder([4.0, 5.0, 6.0])
    embedder = CachedEmbedder(inner, dimensions=3)

    plain = await embedder.embed(["a", "b"])
    with_stats, _ = await embedder.embed_with_stats(["a", "b"])

    assert len(plain) == len(with_stats) == 2
    for left, right in zip(plain, with_stats, strict=True):
        np.testing.assert_array_equal(left, right)


def _counting_client_factory(
    monkeypatch: pytest.MonkeyPatch,
) -> list[httpx.AsyncClient]:
    created: list[httpx.AsyncClient] = []
    real_client = embedding_module.httpx.AsyncClient

    def counting_client(*args: object, **kwargs: object) -> httpx.AsyncClient:
        client = real_client(*args, **kwargs)
        created.append(client)
        return client

    monkeypatch.setattr(embedding_module.httpx, "AsyncClient", counting_client)
    return created


@respx.mock
async def test_google_embedder_reuses_one_client_and_closes_it(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    """Uncached turns must not pay a fresh connection setup per embed call."""
    monkeypatch.setenv("GOOGLE_API_KEY", "test-key")
    respx.post(
        "https://generativelanguage.googleapis.com/v1beta/models/"
        "gemini-embedding-2:batchEmbedContents?key=test-key"
    ).mock(return_value=Response(200, json={"embeddings": [{"values": [1, 2, 3]}]}))
    created = _counting_client_factory(monkeypatch)

    embedder = GoogleEmbedder(contract())
    await embedder.embed(["first"])
    await embedder.embed(["second"])

    assert len(created) == 1
    assert not embedder.client.is_closed

    await embedder.aclose()

    assert embedder.client.is_closed


@respx.mock
async def test_openai_compatible_embedder_reuses_one_client_and_closes_it(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("HMM_EMBEDDING_BASE_URL", "https://embed.example/v1")
    respx.post("https://embed.example/v1/embeddings").mock(
        return_value=Response(
            200, json={"data": [{"index": 0, "embedding": [1, 2, 3]}]}
        )
    )
    created = _counting_client_factory(monkeypatch)

    embedder = OpenAICompatibleEmbedder(contract())
    await embedder.embed(["first"])
    await embedder.embed(["second"])

    assert len(created) == 1

    await embedder.aclose()

    assert embedder.client.is_closed
