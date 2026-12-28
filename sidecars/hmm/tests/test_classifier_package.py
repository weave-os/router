from __future__ import annotations

import asyncio
import hashlib
import json
import logging
import os
import tarfile
from pathlib import Path
from types import SimpleNamespace

import numpy as np
import pytest

from hmm_sidecar import artifacts
from hmm_sidecar.classifier_package import gemini_embeddings
from hmm_sidecar.classifier_package.runtime_contract import ReferenceProbe
from hmm_sidecar.classifier_package.serving_profile import EmbeddingProvider

FIXTURES = Path(__file__).parent / "fixtures" / "classifier_package"


def _manifest(classifier_files: dict[str, str], hmm_files: dict[str, str]) -> dict:
    return {
        "schema_version": "hmm_router_classifier_package_v1",
        "runtime_contract": {
            "input_mode": "raw_v5_configured_serving_v1",
            "selection_owner": "go",
        },
        "classifier_files": classifier_files,
        "hmm_bundle_files": hmm_files,
    }


def _sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _write_package(root: Path, *, tamper: bool = False) -> None:
    (root / "classifier").mkdir(parents=True)
    (root / "hmm_bundle").mkdir()
    (root / "classifier" / "model.json").write_bytes(b"classifier")
    (root / "hmm_bundle" / "manifest.json").write_bytes(b"bundle")
    manifest = _manifest(
        {"model.json": _sha(b"classifier")},
        {"manifest.json": _sha(b"bundle" if not tamper else b"other")},
    )
    (root / "manifest.json").write_text(json.dumps(manifest))


def test_manifest_detection_requires_the_configured_input_mode() -> None:
    manifest = _manifest({}, {})
    assert artifacts.is_classifier_package_manifest(manifest)
    manifest["runtime_contract"] = {"input_mode": "legacy"}
    assert not artifacts.is_classifier_package_manifest(manifest)
    assert not artifacts.is_classifier_package_manifest(
        {"schema_version": "hmm_router_frozen_package_v1"}
    )


def test_manifest_verifies_every_classifier_and_bundle_file(
    tmp_path: Path,
) -> None:
    _write_package(tmp_path)
    manifest = artifacts._verify_manifest(tmp_path)
    assert isinstance(manifest, dict)

    tampered = tmp_path / "tampered"
    _write_package(tampered, tamper=True)
    with pytest.raises(ValueError, match="hmm_bundle/manifest.json"):
        artifacts._verify_manifest(tampered)


def test_artifact_id_matches_the_registry_model_id() -> None:
    sha = "ee62a7cc4f188b5e" + "0" * 48
    loaded = artifacts.FrozenArtifacts(Path("."), None, sha, None, package_manifest={})
    assert loaded.model_id == "hmm_router_sidecar_package_ee62a7cc4f188b5e"


@pytest.mark.parametrize(
    ("env", "expected"),
    [
        ({"GEMINI_API_KEY": "k"}, gemini_embeddings.GeminiTransport.API_KEY),
        ({}, gemini_embeddings.GeminiTransport.VERTEX),
        (
            {"GEMINI_API_KEY": "k", "HMM_GEMINI_TRANSPORT": "vertex"},
            gemini_embeddings.GeminiTransport.VERTEX,
        ),
    ],
)
def test_gemini_transport_resolution(monkeypatch, env, expected) -> None:
    for name in ("GEMINI_API_KEY", "GOOGLE_API_KEY", "HMM_GEMINI_TRANSPORT"):
        monkeypatch.delenv(name, raising=False)
    for name, value in env.items():
        monkeypatch.setenv(name, value)
    assert gemini_embeddings.resolve_gemini_transport() is expected


def test_gemini_transport_rejects_unknown_values(monkeypatch) -> None:
    monkeypatch.setenv("HMM_GEMINI_TRANSPORT", "voyage")
    with pytest.raises(gemini_embeddings.EmbeddingError):
        gemini_embeddings.resolve_gemini_transport()


class _FakeModels:
    def __init__(self) -> None:
        self.calls: list[tuple[str, str, object]] = []

    async def embed_content(self, *, model, contents, config):
        self.calls.append((model, contents, config))
        return SimpleNamespace(
            embeddings=[SimpleNamespace(values=[float(len(contents))] * 3)]
        )


def test_api_key_transport_embeds_each_text_with_the_pinned_contract(
    monkeypatch,
) -> None:
    models = _FakeModels()
    monkeypatch.setenv("GEMINI_API_KEY", "k")
    monkeypatch.delenv("HMM_GEMINI_TRANSPORT", raising=False)
    monkeypatch.setattr(
        gemini_embeddings,
        "_client",
        lambda *_args: SimpleNamespace(aio=SimpleNamespace(models=models)),
    )
    vectors = asyncio.run(
        gemini_embeddings.embed_texts_uncached(
            ["a", "bb", "a"],
            model="google/gemini-embedding-2",
            vertex_output_dimensionality=3072,
            batch_size=8,
        )
    )
    assert vectors == {"a": [1.0] * 3, "bb": [2.0] * 3}
    assert sorted(call[1] for call in models.calls) == ["a", "bb"]
    model, _, config = models.calls[0]
    assert model == "gemini-embedding-2"
    assert config.output_dimensionality == 3072
    assert config.auto_truncate is None


def test_vertex_transport_disables_auto_truncation(monkeypatch) -> None:
    models = _FakeModels()
    monkeypatch.setenv("HMM_GEMINI_TRANSPORT", "vertex")
    monkeypatch.setenv("HMM_VERTEX_PROJECT", "p")
    monkeypatch.setattr(
        gemini_embeddings,
        "_client",
        lambda *_args: SimpleNamespace(aio=SimpleNamespace(models=models)),
    )
    asyncio.run(
        gemini_embeddings.embed_texts_uncached(["a"], model="google/gemini-embedding-2")
    )
    assert models.calls[0][2].auto_truncate is False


def test_rolling_embedding_concurrency_is_scoped_to_claude_code_gemini() -> None:
    from hmm_sidecar.classifier_package.schemas import RouterHarness
    from hmm_sidecar.classifier_package.serving import ServingOptions

    options = ServingOptions()
    for harness in RouterHarness:
        expected = 12 if harness is RouterHarness.CLAUDE_CODE else None
        assert (
            options.rolling_concurrency(harness, EmbeddingProvider.GEMINI) == expected
        )
        assert (
            options.rolling_concurrency(harness, EmbeddingProvider.OPENAI_COMPATIBLE)
            is None
        )
    limited = ServingOptions(embedding_request_concurrency=3)
    assert (
        limited.rolling_concurrency(RouterHarness.CLAUDE_CODE, EmbeddingProvider.GEMINI)
        == 3
    )


def test_inference_timing_logs_only_uuid_and_aggregate_statistics(caplog) -> None:
    from hmm_sidecar.classifier_package import serving

    timing = serving.InferTimings(
        documents_ms=1,
        embed_ms=200,
        posterior_ms=3,
        total_ms=204,
        documents=9,
        embed_cache_hits=2,
        embed_cache_misses=5,
        embed_inflight_joins=2,
        embed_cache_evictions=1,
    )
    route_id = "12345678-1234-4123-8123-123456789abc"
    with caplog.at_level(logging.INFO, logger=serving.__name__):
        serving._log_inference_timing(route_id, timing)
        serving._log_inference_timing("private text\nembed_ms=0", timing)
    assert caplog.messages == [
        f"hmm inference timing route_id={identifier} total_ms=204.0 "
        "documents_ms=1.0 embed_ms=200.0 posterior_ms=3.0 documents=9 "
        "embed_cache_hits=2 embed_cache_misses=5 embed_inflight_joins=2 "
        "embed_cache_evictions=1"
        for identifier in (route_id, "-")
    ]


def _stub_vector(text: str, dim: int) -> list[float]:
    seed = int.from_bytes(hashlib.sha256(text.encode()).digest()[:8], "little")
    vector = np.random.default_rng(seed).standard_normal(dim)
    return (vector / np.linalg.norm(vector)).tolist()


@pytest.mark.skipif(
    not os.environ.get("HMM_RAW_V5_PARITY_PACKAGE"),
    reason="set HMM_RAW_V5_PARITY_PACKAGE to a raw-V5 package tarball to run parity",
)
def test_matches_the_production_golden(monkeypatch, tmp_path: Path) -> None:
    """Golden readouts were produced by Weave's production sidecar on the same
    package with the same deterministic stub embeddings."""
    from hmm_sidecar.classifier_package import agent_flow_sidecar
    from hmm_sidecar.classifier_package.serving import PackageClassifier

    async def stub_embeddings(texts, *, model, **kwargs):
        dim = kwargs.get("vertex_output_dimensionality") or 3072
        vectors = {text: _stub_vector(text, dim) for text in texts}
        return (vectors, None) if kwargs.get("return_info") else vectors

    monkeypatch.setattr(agent_flow_sidecar, "embed_texts_uncached", stub_embeddings)
    monkeypatch.setenv("HMM_VERTEX_PROJECT", "stub")
    with tarfile.open(os.environ["HMM_RAW_V5_PARITY_PACKAGE"]) as archive:
        archive.extractall(tmp_path, filter="data")
    manifest = artifacts._verify_manifest(tmp_path)
    assert isinstance(manifest, dict)
    classifier = PackageClassifier(tmp_path, manifest)
    cases = json.loads((FIXTURES / "cases.json").read_text())
    golden = {
        row["route_id"]: row
        for row in json.loads((FIXTURES / "golden.json").read_text())
    }

    for case in cases:
        readout, _ = asyncio.run(classifier.classify(case))
        expected = golden[case["route_id"]]
        assert readout.label == expected["label"]
        assert readout.state_id == expected["state_id"]
        assert list(readout.state_path) == expected["state_path"]
        np.testing.assert_allclose(
            [readout.probabilities[label] for label in sorted(expected["probs"])],
            [expected["probs"][label] for label in sorted(expected["probs"])],
            rtol=0,
            atol=1e-9,
        )
        np.testing.assert_allclose(
            readout.state_probabilities, expected["gamma_row"], rtol=0, atol=1e-9
        )


@pytest.mark.skipif(
    not os.environ.get("HMM_RAW_V5_PARITY_PACKAGE"),
    reason="set HMM_RAW_V5_PARITY_PACKAGE to a raw-V5 package tarball",
)
def test_rejects_hmm_bundle_the_classifier_was_not_trained_on(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    from hmm_sidecar.classifier_package.serving import PackageClassifier, PackageError

    monkeypatch.setenv("HMM_VERTEX_PROJECT", "stub")
    with tarfile.open(os.environ["HMM_RAW_V5_PARITY_PACKAGE"]) as archive:
        archive.extractall(tmp_path, filter="data")
    manifest = artifacts._verify_manifest(tmp_path)
    bundle = tmp_path / "hmm_bundle" / "bundle.json"
    bundle.write_bytes(bundle.read_bytes() + b"\n")
    with pytest.raises(PackageError, match="not trained on"):
        PackageClassifier(tmp_path, manifest)


@pytest.mark.skipif(
    not os.environ.get("HMM_RAW_V5_PARITY_PACKAGE"),
    reason="set HMM_RAW_V5_PARITY_PACKAGE to a raw-V5 package tarball",
)
def test_overrun_inference_serves_the_sessions_prior_state(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    from hmm_sidecar.classifier_package import agent_flow_sidecar
    from hmm_sidecar.classifier_package.serving import (
        PackageClassifier,
        ServingOptions,
    )

    embed_delay_seconds = {"value": 0.0}

    async def stub_embeddings(texts, *, model, **kwargs):
        await asyncio.sleep(embed_delay_seconds["value"])
        dim = kwargs.get("vertex_output_dimensionality") or 3072
        vectors = {text: _stub_vector(text, dim) for text in texts}
        return (vectors, None) if kwargs.get("return_info") else vectors

    monkeypatch.setattr(agent_flow_sidecar, "embed_texts_uncached", stub_embeddings)
    monkeypatch.setenv("HMM_VERTEX_PROJECT", "stub")
    with tarfile.open(os.environ["HMM_RAW_V5_PARITY_PACKAGE"]) as archive:
        archive.extractall(tmp_path, filter="data")
    manifest = artifacts._verify_manifest(tmp_path)
    classifier = PackageClassifier(
        tmp_path, manifest, ServingOptions(infer_deadline_seconds=0.2)
    )
    cases = json.loads((FIXTURES / "cases.json").read_text())
    prefix_lengths: list[int] = []
    serving_features = classifier.selector.serving_features

    def recording_serving_features(**kwargs):
        prefix_lengths.append(kwargs["prefix_length"])
        return serving_features(**kwargs)

    monkeypatch.setattr(
        classifier.selector, "serving_features", recording_serving_features
    )

    async def scenario() -> None:
        first, _ = await classifier.classify(cases[0], session_id="session-a")
        assert not first.degraded
        embed_delay_seconds["value"] = 1.0
        degraded, timings = await classifier.classify(cases[1], session_id="session-a")
        assert degraded.degraded
        assert timings is None
        assert degraded.state_path == first.state_path
        assert degraded.probabilities == first.probabilities
        # The fallback readout keeps the length it was computed at even when
        # the request trims a different number of older turns.
        trimmed = {**cases[1], "omitted_user_turn_count": 5}
        trimmed_degraded, _ = await classifier.classify(trimmed, session_id="session-a")
        assert trimmed_degraded.degraded
        assert prefix_lengths[-1] == prefix_lengths[0]
        with pytest.raises(TimeoutError):
            await classifier.classify(cases[1], session_id="session-b")

    asyncio.run(scenario())


class _ProbeHMM:
    def __init__(self, result: object) -> None:
        self.result = result
        self.calls: list[str] = []

    async def probe_embeddings(self, texts: list[str]) -> list[object]:
        self.calls.extend(texts)
        if isinstance(self.result, BaseException):
            raise self.result
        if isinstance(self.result, dict):
            return [self.result[text] for text in texts]
        return [self.result for _ in texts]


def _probe_classifier(
    probe_result: object,
    dim: int = 4,
    *,
    provider: EmbeddingProvider = EmbeddingProvider.GEMINI,
    model: str = "gemini-embedding-2",
    reference_probes: tuple[ReferenceProbe, ...] = (),
):
    from hmm_sidecar.classifier_package.serving import PackageClassifier

    classifier = object.__new__(PackageClassifier)
    classifier.profile = SimpleNamespace(  # type: ignore[attr-defined]
        embedding_model=model,
        embedding_dim=dim,
        config=SimpleNamespace(provider=provider),
    )
    classifier.reference_probes = reference_probes  # type: ignore[attr-defined]
    classifier.hmm = _ProbeHMM(probe_result)  # type: ignore[attr-defined]
    return classifier


def test_embedding_probe_accepts_a_vector_of_the_declared_width() -> None:
    classifier = _probe_classifier([0.5, 0.5, 0.5, 0.5])

    asyncio.run(classifier.verify_embedding_config())

    assert classifier.hmm.calls, "the probe makes one live embedding call"


@pytest.mark.parametrize(
    ("probe_result", "expected_error"),
    [
        ([0.5, 0.5, 0.5], "3 dimensions"),
        ([0.0, 0.0, 0.0, 0.0], "zero or non-finite"),
        ([float("nan"), 1.0, 1.0, 1.0], "zero or non-finite"),
        (
            gemini_embeddings.EmbeddingError(
                "GEMINI_API_KEY or GOOGLE_API_KEY is required"
            ),
            "GEMINI_API_KEY",
        ),
    ],
)
def test_embedding_probe_fails_closed_naming_the_package_model(
    monkeypatch, probe_result: object, expected_error: str
) -> None:
    monkeypatch.setenv("HMM_GEMINI_TRANSPORT", "api_key")
    classifier = _probe_classifier(probe_result)

    with pytest.raises(gemini_embeddings.EmbeddingError) as raised:
        asyncio.run(classifier.verify_embedding_config())

    message = str(raised.value)
    assert "gemini-embedding-2" in message
    assert "api_key" in message
    assert expected_error in message


def test_embedding_probe_rejects_an_unknown_transport_before_any_call(
    monkeypatch,
) -> None:
    monkeypatch.setenv("HMM_GEMINI_TRANSPORT", "bedrock")
    classifier = _probe_classifier([0.5, 0.5, 0.5, 0.5])

    with pytest.raises(gemini_embeddings.EmbeddingError, match="HMM_GEMINI_TRANSPORT"):
        asyncio.run(classifier.verify_embedding_config())

    assert classifier.hmm.calls == []


CUSTOMER_MODEL = "acme/embed-small"
_REFERENCE_PROBES = (
    ReferenceProbe(text="first probe", vector=(1.0, 0.0, 0.0, 0.0)),
    ReferenceProbe(text="second probe", vector=(0.0, 1.0, 0.0, 0.0)),
)


def _customer_model_classifier(probe_result: object):
    return _probe_classifier(
        probe_result,
        provider=EmbeddingProvider.OPENAI_COMPATIBLE,
        model=CUSTOMER_MODEL,
        reference_probes=_REFERENCE_PROBES,
    )


def _configure_customer_model(monkeypatch, model: str = CUSTOMER_MODEL) -> None:
    monkeypatch.setenv("HMM_EMBEDDING_PROVIDER", "openai-compatible")
    monkeypatch.setenv("HMM_EMBEDDING_MODEL", model)


def test_customer_model_probe_accepts_vectors_matching_the_references(
    monkeypatch,
) -> None:
    _configure_customer_model(monkeypatch)
    classifier = _customer_model_classifier(
        {
            "first probe": [0.9999, 0.01, 0.0, 0.0],
            "second probe": [0.0, 2.0, 0.0, 0.0],
        }
    )

    asyncio.run(classifier.verify_embedding_config())

    assert classifier.hmm.calls == ["first probe", "second probe"]


def test_customer_model_probe_rejects_vectors_from_a_different_model(
    monkeypatch,
) -> None:
    _configure_customer_model(monkeypatch)
    classifier = _customer_model_classifier(
        {
            "first probe": [1.0, 0.0, 0.0, 0.0],
            "second probe": [0.5, 0.5, 0.5, 0.5],
        }
    )

    with pytest.raises(gemini_embeddings.EmbeddingError, match="reference vectors"):
        asyncio.run(classifier.verify_embedding_config())


@pytest.mark.parametrize(
    ("provider_setting", "model_setting", "expected_error"),
    [
        (None, CUSTOMER_MODEL, "HMM_EMBEDDING_PROVIDER"),
        ("google", CUSTOMER_MODEL, "HMM_EMBEDDING_PROVIDER"),
        ("openai-compatible", None, "HMM_EMBEDDING_MODEL 'unset'"),
        ("openai-compatible", "acme/embed-large", "acme/embed-large"),
    ],
)
def test_customer_model_probe_fails_closed_before_any_call_on_a_config_mismatch(
    monkeypatch,
    provider_setting: str | None,
    model_setting: str | None,
    expected_error: str,
) -> None:
    for name, value in (
        ("HMM_EMBEDDING_PROVIDER", provider_setting),
        ("HMM_EMBEDDING_MODEL", model_setting),
    ):
        if value is None:
            monkeypatch.delenv(name, raising=False)
        else:
            monkeypatch.setenv(name, value)
    classifier = _customer_model_classifier([1.0, 0.0, 0.0, 0.0])

    with pytest.raises(gemini_embeddings.EmbeddingError, match=expected_error):
        asyncio.run(classifier.verify_embedding_config())
    assert classifier.hmm.calls == []


def test_gemini_package_refuses_a_customer_embedding_provider(monkeypatch) -> None:
    monkeypatch.setenv("HMM_EMBEDDING_PROVIDER", "openai-compatible")
    classifier = _probe_classifier([0.5, 0.5, 0.5, 0.5])

    with pytest.raises(gemini_embeddings.EmbeddingError, match="served by Gemini"):
        asyncio.run(classifier.verify_embedding_config())
    assert classifier.hmm.calls == []
