from __future__ import annotations

from pathlib import Path

import numpy as np
import pytest

from hmm_sidecar.hmm import FrozenHMM, _logsumexp


def write_hmm(path: Path) -> None:
    np.savez_compressed(
        path,
        pca_mean=np.asarray([0.0, 0.0]),
        pca_components=np.eye(2),
        pca_whiten=np.asarray(False),
        pca_explained_variance=np.asarray([1.0, 1.0]),
        startprob=np.asarray([0.9, 0.1]),
        transmat=np.asarray([[0.95, 0.05], [0.05, 0.95]]),
        means=np.asarray([[0.0, 0.0], [5.0, 5.0]]),
        variances=np.ones((2, 2)),
    )


def test_hmm_posterior_tracks_the_emission_state(tmp_path: Path) -> None:
    path = tmp_path / "hmm.npz"
    write_hmm(path)
    hmm = FrozenHMM(path)

    readout = hmm.posterior(np.asarray([[0.1, -0.1], [5.1, 4.9]]))

    np.testing.assert_allclose(readout.gamma.sum(axis=1), 1.0)
    assert readout.state_path == (0, 1)
    assert readout.previous_state == 0
    assert readout.state == 1
    assert readout.confidence > 0.99


def test_pca_whitening_matches_the_exported_contract(tmp_path: Path) -> None:
    path = tmp_path / "hmm.npz"
    np.savez_compressed(
        path,
        pca_mean=np.asarray([1.0, 2.0]),
        pca_components=np.eye(2),
        pca_whiten=np.asarray(True),
        pca_explained_variance=np.asarray([4.0, 9.0]),
        startprob=np.asarray([0.5, 0.5]),
        transmat=np.asarray([[0.5, 0.5], [0.5, 0.5]]),
        means=np.asarray([[0.0, 0.0], [1.0, 1.0]]),
        variances=np.ones((2, 2)),
    )

    projected = FrozenHMM(path).project(np.asarray([[3.0, 5.0]]))

    np.testing.assert_allclose(projected, [[1.0, 1.0]])


def test_hmm_clamped_parameters_and_whitening_match_reference(tmp_path: Path) -> None:
    path = tmp_path / "hmm_clamped.npz"
    pca_mean = np.asarray([0.5, -0.5])
    pca_components = np.asarray([[1.0, 0.0], [0.0, 1.0]])
    pca_var = np.asarray([4.0, 1.0])
    startprob = np.asarray([1.0, 0.0])
    transmat = np.asarray([[0.8, 0.2], [0.0, 1.0]])
    means = np.asarray([[0.0, 0.0], [2.0, -1.0]])
    variances = np.asarray([[1e-15, 0.5], [0.25, 0.0]])
    np.savez_compressed(
        path,
        pca_mean=pca_mean,
        pca_components=pca_components,
        pca_whiten=np.asarray(True),
        pca_explained_variance=pca_var,
        startprob=startprob,
        transmat=transmat,
        means=means,
        variances=variances,
    )
    raw = np.asarray([[0.5, -0.5], [4.5, -1.5], [4.5, -1.5]])

    obs = ((raw - pca_mean) @ pca_components.T) / np.sqrt(pca_var)
    clamped_var = np.maximum(variances, 1e-12)
    delta = obs[:, None, :] - means[None, :, :]
    log_emit = -0.5 * (
        np.sum(np.log(2.0 * np.pi * clamped_var), axis=1)[None, :]
        + np.sum((delta * delta) / clamped_var[None, :, :], axis=2)
    )
    log_start = np.log(np.maximum(startprob, 1e-300))
    log_trans = np.log(np.maximum(transmat, 1e-300))
    alpha = np.empty_like(log_emit)
    alpha[0] = log_start + log_emit[0]
    for i in range(1, len(obs)):
        alpha[i] = log_emit[i] + _logsumexp(alpha[i - 1][:, None] + log_trans, axis=0)
    beta = np.zeros_like(log_emit)
    for i in range(len(obs) - 2, -1, -1):
        beta[i] = _logsumexp(
            log_trans + log_emit[i + 1][None, :] + beta[i + 1][None, :], axis=1
        )
    log_gamma = alpha + beta
    log_gamma -= _logsumexp(log_gamma, axis=1)[:, None]
    expected_gamma = np.exp(log_gamma)

    readout = FrozenHMM(path).posterior(raw)

    np.testing.assert_array_equal(readout.gamma, expected_gamma)
    assert readout.state_path == (0, 1, 1)


def test_frozen_hmm_is_immutable(tmp_path: Path) -> None:
    path = tmp_path / "hmm.npz"
    write_hmm(path)
    hmm = FrozenHMM(path)

    with pytest.raises(ValueError, match="read-only"):
        hmm.transmat[0, 0] = 0.0
    with pytest.raises(AttributeError, match="immutable"):
        hmm.transmat = np.eye(2)
