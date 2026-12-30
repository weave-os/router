from array import array
from pathlib import Path
from types import SimpleNamespace

import numpy as np
import pytest

from hmm_sidecar.classifier_package import agent_flow_sidecar as flow
from hmm_sidecar.classifier_package.serving_features import _raw_prefix_matrix


class FixtureSidecar(flow.AgentFlowHMMSidecar):
    state_cards = {}
    bundle_version = "synthetic"
    latent_model_path = Path("unused")
    sequence_contract = {
        "state_dimension": 4,
        "feature_schema": {"categorical_dim": 13},
    }
    latent_model = SimpleNamespace(
        projector=SimpleNamespace(transform=lambda x: x[:, :2]),
        model=SimpleNamespace(
            posterior=lambda x: SimpleNamespace(gamma=np.tile([0.7, 0.3], (len(x), 1)))
        ),
    )


@pytest.mark.parametrize("packed", [False, True])
def test_readout_retains_immutable_packed_rows(packed):
    sidecar = FixtureSidecar(workweave_dir=Path("."), bundle_dir=Path("unused"))
    values = [[-0.0, 5e-324, 0.1, 1 / 3], [0.0, 1.0, np.nextafter(1.0, 2.0), 2.0]]
    inputs = [array("d", row) if packed else list(row) for row in values]
    readout = sidecar.infer_state_vectors(
        [flow.LiveFlowTurn("one"), flow.LiveFlowTurn("two")],
        inputs,
        state_encoder_model="synthetic",
    )
    inputs[0][0] = 7
    assert readout.latest_embedding is readout.embedding_prefix[-1]
    for row, expected in zip(readout.embedding_prefix, values, strict=True):
        view = memoryview(row)
        assert view.readonly
        assert view.nbytes == len(expected) * 8
        assert view.tobytes() == np.asarray(expected, dtype=float).tobytes()


@pytest.mark.parametrize("legacy", [0, 1])
def test_packed_prefix_preserves_role_and_position_columns(legacy):
    rows = [[-0.0, 0.25], [1.0, 0.5], [0.0, 0.75]]
    kinds = [flow.USER_ELEMENT, flow.AGENT_ELEMENT, flow.USER_ELEMENT]
    expected = []
    for index, (row, kind) in enumerate(zip(rows, kinds, strict=True)):
        categorical = [0.0] * 13
        categorical[flow.ELEMENT_KIND_SLOTS[kind]] = 1.0
        expected.append(row + categorical + ([index / 2] if legacy else []))
    prefix = flow._snapshot_embeddings(np.asarray(rows))
    for source in (prefix, rows):
        actual = _raw_prefix_matrix(source, kinds, relative_position_dim=legacy)
        assert actual.tobytes() == np.asarray(expected).tobytes()
