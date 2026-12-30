import asyncio
from dataclasses import replace
from pathlib import Path
from types import SimpleNamespace

import numpy as np
import pytest
import xgboost

from hmm_sidecar.artifacts import FrozenArtifacts
from hmm_sidecar.classifier_api import (
    ClassifierAPIVersion,
    ClassifierRequestV5,
    ClassifierVariantID,
)
from hmm_sidecar.classifier_package.agent_flow_sidecar import (
    AgentFlowHMMReadout,
    InferTimings,
)
from hmm_sidecar.classifier_package.complexity_classifier import (
    ComplexityClassifier,
    no_tool_context_feature_dim,
    no_tool_context_feature_layout,
)
from hmm_sidecar.classifier_package.complexity_labels import COMPLEXITY_CLASSES
from hmm_sidecar.classifier_package.route_selector import ComplexityRouteSelector
from hmm_sidecar.classifier_package.schemas import HMMStateSummary
from hmm_sidecar.classifier_package.serving import (
    PackageClassifier,
    Readout,
    ServingOptions,
)
from hmm_sidecar.classifier_package.serving_profile import EmbeddingProvider
from hmm_sidecar.inference_deadline import LastReadoutStore
from hmm_sidecar.local_classifier_resolver import LocalPackageClassifierRuntime
from hmm_sidecar.package_policy import PackagePolicy

EMBEDDING_DIM = 8
N_STATES = 3
FEATURE_DIM = no_tool_context_feature_dim(N_STATES, embedding_dim=EMBEDDING_DIM)
SYNTHETIC_TURN = {"latest_user_text": "synthetic prompt"}


class _FixedReadoutHMM:
    def __init__(self) -> None:
        self.embedding = tuple(
            float(value)
            for value in np.random.default_rng(7).normal(size=EMBEDDING_DIM)
        )

    async def ainfer_turns_with_timings(self, turns, *, rolling_concurrency=None):
        readout = AgentFlowHMMReadout(
            summary=HMMStateSummary(
                state_id=1,
                state_label="state_1",
                state_description="",
                posterior=0.7,
                posterior_margin=0.5,
                state_path=(1,),
                transition_key=None,
            ),
            bundle_version="synthetic",
            model_path=None,
            embedding_model="synthetic",
            sequence_contract={},
            latest_embedding=self.embedding,
            embedding_prefix=(self.embedding,),
            gamma_row=(0.2, 0.7, 0.1),
            prev_state=1,
            prefix_length=1,
            completed_rounds=0,
            belief_dynamics=None,
        )
        return readout, InferTimings(
            documents_ms=0.0,
            embed_ms=0.0,
            posterior_ms=0.0,
            total_ms=0.0,
            documents=1,
            embed_cache_hits=1,
            embed_cache_misses=0,
            embed_inflight_joins=0,
            embed_cache_evictions=0,
        )


@pytest.fixture
def package_classifier(monkeypatch: pytest.MonkeyPatch) -> PackageClassifier:
    rng = np.random.default_rng(13)
    features = rng.normal(size=(200, FEATURE_DIM)).astype(np.float32)
    labels = np.arange(200) % len(COMPLEXITY_CLASSES)
    booster = xgboost.XGBClassifier(
        objective="multi:softprob", n_estimators=5, max_depth=3, n_jobs=1
    ).fit(features, labels)
    classifier = ComplexityClassifier(
        booster=booster,
        metadata={
            "feature_dim": FEATURE_DIM,
            "classes": list(COMPLEXITY_CLASSES),
            "feature_layout": no_tool_context_feature_layout(
                N_STATES, embedding_dim=EMBEDDING_DIM
            ),
        },
        weave_model=None,
        artifact_dir=None,
    )
    monkeypatch.setattr(
        "hmm_sidecar.classifier_package.serving.live_sequence_turns",
        lambda *_args, **_kwargs: ([object()], {}),
    )
    package = object.__new__(PackageClassifier)
    package.profile = SimpleNamespace(
        config=SimpleNamespace(provider=EmbeddingProvider.GEMINI)
    )
    package.options = ServingOptions()
    package.interaction_state = None
    package.classifier = classifier
    package.hmm = _FixedReadoutHMM()
    package.infer_deadline_seconds = None
    package.last_readouts = LastReadoutStore()
    package.selector = ComplexityRouteSelector(
        classifier=classifier, confidence_threshold=0.0
    )
    return package


@pytest.fixture
def explained_features(
    package_classifier: PackageClassifier, monkeypatch: pytest.MonkeyPatch
) -> list[np.ndarray]:
    explained: list[np.ndarray] = []
    contributions = package_classifier.classifier.contributions

    def recording_contributions(features: np.ndarray) -> np.ndarray:
        explained.append(features)
        return contributions(features)

    monkeypatch.setattr(
        package_classifier.classifier, "contributions", recording_contributions
    )
    return explained


def _classify(package: PackageClassifier, **options: bool) -> Readout:
    readout, _ = asyncio.run(package.classify(SYNTHETIC_TURN, **options))
    return readout


def _package_policy(
    package: PackageClassifier, monkeypatch: pytest.MonkeyPatch
) -> PackagePolicy:
    monkeypatch.setattr(
        "hmm_sidecar.package_policy.PackageClassifier", lambda *_args: package
    )
    return PackagePolicy(
        FrozenArtifacts(
            root=Path("synthetic"),
            manifest=None,
            package_sha256="a" * 64,
            probe_vector=None,
            package_manifest={"schema_version": "synthetic"},
        )
    )


def test_direct_callers_receive_attribution_by_default(
    package_classifier: PackageClassifier, explained_features: list[np.ndarray]
) -> None:
    readout = _classify(package_classifier)

    assert len(explained_features) == 1
    assert readout.debug["attribution"]["chosen_label"] == readout.label
    assert len(readout.debug["attribution"]["top_factors"]) == 5


def test_opting_out_skips_only_the_attribution(
    package_classifier: PackageClassifier, explained_features: list[np.ndarray]
) -> None:
    unexplained = _classify(package_classifier, include_attribution=False)
    assert explained_features == []

    explained = _classify(package_classifier)
    assert unexplained == replace(
        explained, debug={**explained.debug, "attribution": None}
    )


def test_failed_attribution_does_not_break_classification(
    package_classifier: PackageClassifier, monkeypatch: pytest.MonkeyPatch
) -> None:
    explained = _classify(package_classifier)

    def failing_contributions(_features: np.ndarray) -> np.ndarray:
        raise RuntimeError("synthetic explanation failure")

    monkeypatch.setattr(
        package_classifier.classifier, "contributions", failing_contributions
    )

    assert _classify(package_classifier) == replace(
        explained, debug={**explained.debug, "attribution": None}
    )


def test_v5_runtime_does_not_compute_attribution(
    package_classifier: PackageClassifier, explained_features: list[np.ndarray]
) -> None:
    facts = asyncio.run(
        LocalPackageClassifierRuntime(package_classifier).classify(
            ClassifierRequestV5(
                schema_version=ClassifierAPIVersion.V5,
                classifier_selection_id="a" * 64,
                classifier_release_id="b" * 64,
                classifier_variant_id=ClassifierVariantID.PRIMARY,
                request_id="synthetic-request",
                harness="claude_code",
                latest_user_text=SYNTHETIC_TURN["latest_user_text"],
            ),
            session_id=None,
        )
    )

    assert explained_features == []
    assert facts.class_probabilities == _classify(package_classifier).probabilities


@pytest.mark.parametrize(
    "debug_grant", [{}, {"debug_enabled": False}, {"debug_enabled": "true"}]
)
def test_package_policy_does_not_compute_attribution_without_a_debug_grant(
    package_classifier: PackageClassifier,
    explained_features: list[np.ndarray],
    monkeypatch: pytest.MonkeyPatch,
    debug_grant: dict[str, object],
) -> None:
    classification, _ = asyncio.run(
        _package_policy(package_classifier, monkeypatch).classify_with_timings(
            SYNTHETIC_TURN | debug_grant
        )
    )

    assert explained_features == []
    assert classification.debug is None


def test_package_policy_returns_attribution_with_a_debug_grant(
    package_classifier: PackageClassifier, monkeypatch: pytest.MonkeyPatch
) -> None:
    classification, _ = asyncio.run(
        _package_policy(package_classifier, monkeypatch).classify_with_timings(
            SYNTHETIC_TURN | {"debug_enabled": True}
        )
    )

    assert (
        classification.debug["attribution"]["chosen_label"]
        == classification.predicted_label
    )
