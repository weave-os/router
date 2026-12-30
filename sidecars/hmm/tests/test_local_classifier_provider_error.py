"""Regression tests for embedding provider error handling across HMM endpoints."""

from __future__ import annotations

import hashlib
import json
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

import hmm_sidecar.api as api_module
from hmm_sidecar.classifier_api import (
    ClassifierErrorCode,
    ClassifierVariantID,
    create_classifier_router,
)
from hmm_sidecar.classifier_package import (
    gemini_embeddings,
    openai_compatible_embeddings,
)
from hmm_sidecar.classifier_package.gemini_embeddings import (
    EmbeddingError as PackageEmbeddingError,
)
from hmm_sidecar.embeddings import EmbeddingError as SidecarEmbeddingError
from hmm_sidecar.embeddings import validate_vectors
from hmm_sidecar.local_classifier_resolver import resolve_local_classifier_resolver


def _release_payload(package_sha256: str) -> dict[str, object]:
    return {
        "schema_version": "router_classifier_release_v1",
        "api_major": 5,
        "wire_schema": "policy_router_v5",
        "taxonomy": {
            "class_order": ["fast", "maximum"],
            "sha256": hashlib.sha256(b'["fast","maximum"]').hexdigest(),
        },
        "variants": {
            "primary": {
                "kind": "hmm_package",
                "artifact_id": "hmm-primary",
                "artifact_sha256": package_sha256,
                "package_weavedata_ref": {
                    "data_id": "local-dataset",
                    "data_kind": "model_artifact",
                    "schema_version": "hmm_router_classifier_package_v1",
                    "version": "v1",
                    "storage_uri": "file:///tmp/package.tar.gz",
                    "content_sha256": package_sha256,
                    "row_count": 1,
                    "role": "trained_policy_artifact",
                    "required": True,
                },
                "auxiliary_models": {},
                "semantic_configuration_sha256": "d" * 64,
                "embedding_contract_sha256": "e" * 64,
            }
        },
        "runtime_image_digest": "sha256:" + "f" * 64,
        "provenance": {
            "router_revision": "1" * 40,
            "weave_revision": "2" * 40,
            "build_attestation": {
                "uri": "file:///tmp/build-attestation.json",
                "sha256": "c" * 64,
                "generation": 1,
            },
        },
    }


def _make_resolver_client(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    runtime: object,
) -> tuple[TestClient, str, str]:
    package_sha256 = "b" * 64
    release_path = tmp_path / "release.json"
    release_bytes = json.dumps(_release_payload(package_sha256)).encode("utf-8")
    release_path.write_bytes(release_bytes)
    release_id = hashlib.sha256(release_bytes).hexdigest()

    selection_path = tmp_path / "selection.json"
    selection_bytes = json.dumps(
        {
            "schema_version": "router_classifier_selection_v1",
            "classifier_release_id": release_id,
            "enabled_variants": [ClassifierVariantID.PRIMARY.value],
        }
    ).encode("utf-8")
    selection_path.write_bytes(selection_bytes)

    package_artifact = SimpleNamespace(
        package_manifest={"local": True}, model_id="hmm-primary"
    )
    artifacts = SimpleNamespace(
        by_sha256={package_sha256: package_artifact},
        get=lambda digest: package_artifact if digest == package_sha256 else None,
    )
    policies = {package_sha256: SimpleNamespace(runtime=runtime)}
    monkeypatch.setattr(
        "hmm_sidecar.local_classifier_resolver.embedded_semantic_configuration_sha256",
        lambda _: "d" * 64,
    )
    monkeypatch.setattr(
        "hmm_sidecar.local_classifier_resolver.embedded_embedding_contract_sha256",
        lambda _: "e" * 64,
    )
    monkeypatch.setenv("HMM_CLASSIFIER_RELEASE_MANIFEST_PATH", str(release_path))
    monkeypatch.setenv("HMM_CLASSIFIER_SELECTION_PATH", str(selection_path))
    resolver = resolve_local_classifier_resolver(artifacts, policies)
    assert resolver is not None

    app = FastAPI()
    app.include_router(create_classifier_router(resolver))
    return (
        TestClient(app, raise_server_exceptions=False),
        resolver.selection_id,
        resolver.release_id,
    )


def _failing_runtime(exc: Exception) -> object:
    class FailingPackageRuntime:
        classes = ("fast", "maximum")

        async def classify(
            self,
            payload: dict[str, object],
            *,
            session_id: str | None = None,
        ) -> tuple[Any, Any]:
            raise exc

    return FailingPackageRuntime()


def _classify_payload(selection_id: str, release_id: str) -> dict[str, object]:
    return {
        "schema_version": "policy_router_v5",
        "classifier_selection_id": selection_id,
        "classifier_release_id": release_id,
        "classifier_variant_id": ClassifierVariantID.PRIMARY.value,
        "request_id": "req-provider-err",
        "session_id": "sess-provider-err",
        "harness": "codex",
        "latest_user_text": "fix this",
    }


@pytest.mark.parametrize(
    "exc",
    [
        PackageEmbeddingError("upstream embedding provider 503"),
        SidecarEmbeddingError("sidecar embedding provider unavailable"),
    ],
)
def test_v5_classify_maps_embedding_provider_error_to_503(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    exc: Exception,
    caplog: pytest.LogCaptureFixture,
) -> None:
    client, selection_id, release_id = _make_resolver_client(
        tmp_path, monkeypatch, _failing_runtime(exc)
    )
    with client:
        response = client.post(
            "/v5/classify",
            json=_classify_payload(selection_id, release_id),
        )
    assert response.status_code == 503
    assert response.json() == {"error": ClassifierErrorCode.UNAVAILABLE}
    assert "classifier embedding provider failed" in caplog.text
    assert str(exc) not in caplog.text


def test_v5_classify_preserves_422_for_value_error(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    client, selection_id, release_id = _make_resolver_client(
        tmp_path, monkeypatch, _failing_runtime(ValueError("malformed input"))
    )
    with client:
        response = client.post(
            "/v5/classify",
            json=_classify_payload(selection_id, release_id),
        )
    assert response.status_code == 422


def test_v5_classify_forwards_sanitized_json_payload_and_session_id(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    seen: dict[str, object] = {}

    class RecordingPackageRuntime:
        classes = ("fast", "maximum")

        async def classify(
            self,
            payload: dict[str, object],
            *,
            session_id: str | None = None,
        ) -> tuple[Any, Any]:
            seen["payload"] = payload
            seen["session_id"] = session_id
            return (
                SimpleNamespace(
                    label="fast",
                    probabilities={"fast": 0.7, "maximum": 0.3},
                    confidence=0.7,
                    margin=0.4,
                    state_id=0,
                    state_path=(0,),
                    state_probabilities=(1.0,),
                ),
                None,
            )

    client, selection_id, release_id = _make_resolver_client(
        tmp_path, monkeypatch, RecordingPackageRuntime()
    )
    payload = _classify_payload(selection_id, release_id) | {
        "available_tools": ["read_file"]
    }
    with client:
        response = client.post("/v5/classify", json=payload)

    assert response.status_code == 200
    assert seen["session_id"] == "sess-provider-err"
    forwarded = seen["payload"]
    assert isinstance(forwarded, dict)
    for excluded in (
        "schema_version",
        "classifier_selection_id",
        "classifier_release_id",
        "classifier_variant_id",
        "request_id",
        "session_id",
    ):
        assert excluded not in forwarded
    assert forwarded["route_id"] == "req-provider-err"
    assert forwarded["harness"] == "codex"
    assert forwarded["latest_user_text"] == "fix this"
    assert forwarded["available_tools"] == ["read_file"]
    assert isinstance(forwarded["available_tools"], list)


@pytest.mark.parametrize(
    "bad_vector",
    [
        ["not-a-number", 0.5],
        [True, 0.5],
        [float("nan"), 0.5],
        [float("inf"), 0.5],
        [10**400, 0.5],
    ],
)
def test_openai_compatible_validate_vector_rejects_non_numeric_and_non_finite(
    bad_vector: list[Any],
) -> None:
    with pytest.raises(PackageEmbeddingError, match="non-numeric or non-finite"):
        openai_compatible_embeddings._validate_vector(bad_vector, expected_dim=2)


@pytest.mark.parametrize(
    "bad_values",
    [
        ["not-a-number", 0.5],
        [True, 0.5],
        [float("nan"), 0.5],
        [float("inf"), 0.5],
        [10**400, 0.5],
    ],
)
async def test_gemini_embed_one_rejects_non_numeric_and_non_finite(
    bad_values: list[Any],
) -> None:
    class FakeModels:
        async def embed_content(self, **_: Any) -> Any:
            return SimpleNamespace(embeddings=[SimpleNamespace(values=bad_values)])

    fake_client = SimpleNamespace(aio=SimpleNamespace(models=FakeModels()))
    with pytest.raises(PackageEmbeddingError, match="non-numeric or non-finite"):
        await gemini_embeddings._embed_one(
            fake_client,
            model="gemini-embedding-2-preview",
            text="hello",
            config=None,
            max_retries=0,
            timeout=None,
        )


async def test_gemini_embed_one_returns_valid_float_vector() -> None:
    class FakeModels:
        async def embed_content(self, **_: Any) -> Any:
            return SimpleNamespace(embeddings=[SimpleNamespace(values=[1, 0.5])])

    fake_client = SimpleNamespace(aio=SimpleNamespace(models=FakeModels()))
    result = await gemini_embeddings._embed_one(
        fake_client,
        model="gemini-embedding-2-preview",
        text="hello",
        config=None,
        max_retries=0,
        timeout=None,
    )
    assert result == [1.0, 0.5]


def test_legacy_route_maps_embedding_error_to_503_and_value_error_to_422(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    class FailingPolicy:
        def __init__(self, exc: Exception) -> None:
            self._exc = exc

        async def classify_with_timings(self, payload: dict[str, Any]) -> Any:
            raise self._exc

    monkeypatch.setattr(
        api_module,
        "_policy_for",
        lambda _: FailingPolicy(SidecarEmbeddingError("upstream 503")),
    )
    payload = {"schema_version": api_module.SCHEMA_VERSION, "prompt_text": "hello"}
    with TestClient(api_module.app, raise_server_exceptions=False) as client:
        resp_503 = client.post("/route", json=payload)
    assert resp_503.status_code == 503
    assert resp_503.json() == {"error": "route failed: EmbeddingError"}

    monkeypatch.setattr(
        api_module,
        "_policy_for",
        lambda _: FailingPolicy(ValueError("bad input")),
    )
    with TestClient(api_module.app, raise_server_exceptions=False) as client:
        resp_422 = client.post("/route", json=payload)
    assert resp_422.status_code == 422
    assert resp_422.json() == {"error": "route request rejected"}


@pytest.mark.parametrize("operation", ["route", "preview"])
@pytest.mark.parametrize(
    "bad_value",
    [True, False, "1.5", "invalid", {}, pytest.param(10**400, id="overflow")],
)
def test_legacy_vector_conversion_failures_are_retryable(
    monkeypatch: pytest.MonkeyPatch, operation: str, bad_value: Any
) -> None:
    class MalformedResponsePolicy:
        async def classify_with_timings(self, payload: dict[str, Any]) -> Any:
            return validate_vectors([[bad_value, 0.5]], expected_count=1, dimensions=2)

    monkeypatch.setattr(api_module, "_policy_for", lambda _: MalformedResponsePolicy())
    payload = {"schema_version": api_module.SCHEMA_VERSION, "prompt_text": "hello"}
    if operation == "preview":
        payload["execution_mode"] = "preview"
    with TestClient(api_module.app) as client:
        response = client.post(f"/{operation}", json=payload)
    assert response.status_code == 503
    assert response.json() == {"error": f"{operation} failed: EmbeddingError"}
