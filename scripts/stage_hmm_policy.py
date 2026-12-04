#!/usr/bin/env python3
"""Stage one trusted policy-registry release locally without giving the router GCS credentials."""

from __future__ import annotations

import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Callable
from urllib.parse import urlsplit


ENVIRONMENTS = {"staging-01", "prod-01"}
LANE = "stable"
RELEASE_PREFIX = "router_policy/v1/releases/sha256/"
POLICY_PREFIX = "router_policy/v1/policies/sha256/"
MAX_POLICY_OBJECT_BYTES = 8 * 1024 * 1024


class StageError(RuntimeError):
    pass


def digest(payload: bytes) -> str:
    return hashlib.sha256(payload).hexdigest()


def parse_registry_root(value: str) -> str:
    try:
        parsed = urlsplit(value.strip())
    except ValueError as exc:
        raise StageError("WEAVE_REGISTRY_URI must be gs://<bucket>/<owned-prefix>") from exc
    prefix = parsed.path.strip("/")
    if parsed.scheme != "gs" or not parsed.netloc or not prefix or parsed.query or parsed.fragment:
        raise StageError("WEAVE_REGISTRY_URI must be gs://<bucket>/<owned-prefix>")
    return f"gs://{parsed.netloc}/{prefix}"


def decode_object(payload: bytes, name: str) -> dict:
    try:
        value = json.loads(payload)
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise StageError(f"{name} is not valid JSON: {exc}") from exc
    if not isinstance(value, dict):
        raise StageError(f"{name} must be a JSON object")
    return value


def require_digest(value: object, label: str) -> str:
    if not isinstance(value, str) or len(value) != 64 or any(ch not in "0123456789abcdef" for ch in value):
        raise StageError(f"{label} must be a lowercase SHA-256 digest")
    return value


def require_owned_object_uri(uri: object, root: str, prefix: str, sha256: str, label: str) -> str:
    expected = f"{root}/{prefix}{sha256}.json"
    if uri != expected:
        raise StageError(f"{label} URI is not the expected content-addressed object under WEAVE_REGISTRY_URI")
    return expected


def fetch_policy_bundle(
    root: str,
    environment: str,
    fetch_object: Callable[[str], bytes],
) -> dict[str, bytes]:
    if environment not in ENVIRONMENTS:
        raise StageError("ROUTER_POLICY_ENVIRONMENT must be staging-01 or prod-01")

    head_uri = (
        f"{root}/runtime_state/router_policy/v1/environments/"
        f"{environment}/lanes/{LANE}/head.json"
    )
    head_payload = fetch_object(head_uri)
    head = decode_object(head_payload, "stable lane head")
    if head.get("environment") != environment or head.get("lane") != LANE:
        raise StageError("stable lane head environment/lane does not match the requested selection")
    generation = head.get("release_generation")
    if type(generation) is not int or not 0 < generation <= 2**63 - 1:
        raise StageError("stable lane head has an invalid release generation")

    release_sha = require_digest(head.get("release_sha256"), "head.release_sha256")
    release_uri = require_owned_object_uri(
        head.get("release_uri"), root, RELEASE_PREFIX, release_sha, "release"
    )
    release_payload = fetch_object(release_uri)
    if digest(release_payload) != release_sha:
        raise StageError("release bytes do not match head.release_sha256")
    release = decode_object(release_payload, "policy release")

    selection = release.get("selection_policy")
    if not isinstance(selection, dict):
        raise StageError("policy release has no selection_policy object")
    policy_sha = require_digest(selection.get("sha256"), "selection_policy.sha256")
    policy_uri = require_owned_object_uri(
        selection.get("uri"), root, POLICY_PREFIX, policy_sha, "policy"
    )
    policy_payload = fetch_object(policy_uri)
    if digest(policy_payload) != policy_sha:
        raise StageError("policy bytes do not match selection_policy.sha256")

    return {
        "head.json": head_payload,
        f"{RELEASE_PREFIX}{release_sha}.json": release_payload,
        f"{POLICY_PREFIX}{policy_sha}.json": policy_payload,
    }


def gcloud_fetcher(service_account: str) -> Callable[[str], bytes]:
    def fetch(uri: str) -> bytes:
        command = [
            "gcloud", "storage", "cat", uri,
            f"--impersonate-service-account={service_account}",
        ]
        try:
            with tempfile.TemporaryFile() as stderr_file:
                try:
                    process = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=stderr_file)
                except FileNotFoundError as exc:
                    raise StageError("gcloud CLI was not found; install the Google Cloud CLI on the host") from exc

                assert process.stdout is not None
                chunks: list[bytes] = []
                total_bytes = 0
                oversized = False
                try:
                    while True:
                        read_size = min(64 * 1024, MAX_POLICY_OBJECT_BYTES + 1 - total_bytes)
                        chunk = process.stdout.read(read_size)
                        if not chunk:
                            break
                        total_bytes += len(chunk)
                        if total_bytes > MAX_POLICY_OBJECT_BYTES:
                            oversized = True
                            process.kill()
                            break
                        chunks.append(chunk)
                finally:
                    process.stdout.close()

                return_code = process.wait()
                if oversized:
                    raise StageError(
                        f"policy object {uri} exceeds the {MAX_POLICY_OBJECT_BYTES}-byte staging limit"
                    )
                if return_code != 0:
                    stderr_file.seek(0, os.SEEK_END)
                    stderr_size = stderr_file.tell()
                    stderr_file.seek(max(0, stderr_size - 64 * 1024))
                    detail = stderr_file.read(64 * 1024).decode("utf-8", errors="replace").strip()
                    raise StageError(f"gcloud could not read {uri}: {detail}")
                return b"".join(chunks)
        except OSError as exc:
            raise StageError(f"could not stage policy object {uri}: {exc}") from exc

    return fetch


def write_staged_bundle(output_dir: Path, objects: dict[str, bytes]) -> None:
    output_dir = output_dir.expanduser()
    if output_dir.is_symlink():
        raise StageError("refusing to replace a symlink as the staged policy directory")
    parent = output_dir.parent
    parent.mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix=f".{output_dir.name}.stage-", dir=parent))
    backup = parent / f".{output_dir.name}.previous"
    moved_old = False
    try:
        for relative, payload in objects.items():
            target = staging / relative
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(payload)
        if backup.exists():
            shutil.rmtree(backup)
        if output_dir.exists():
            os.replace(output_dir, backup)
            moved_old = True
        os.replace(staging, output_dir)
        if moved_old:
            shutil.rmtree(backup)
    except Exception:
        if staging.exists():
            shutil.rmtree(staging)
        if moved_old and backup.exists() and not output_dir.exists():
            os.replace(backup, output_dir)
        raise


def main() -> int:
    try:
        root = parse_registry_root(os.environ.get("WEAVE_REGISTRY_URI", ""))
        environment = os.environ.get("ROUTER_POLICY_ENVIRONMENT", "")
        service_account = os.environ.get("HMM_READONLY_SERVICE_ACCOUNT", "").strip()
        if not service_account:
            raise StageError("set HMM_READONLY_SERVICE_ACCOUNT to a dedicated read-only service account")
        output_dir = Path(os.environ.get("HMM_POLICY_STAGE_DIR", ".local/hmm-policy"))
        objects = fetch_policy_bundle(root, environment, gcloud_fetcher(service_account))
        write_staged_bundle(output_dir, objects)
        print(
            f"Staged verified {environment}/{LANE} policy release to {output_dir}. "
            "No Google Cloud Storage credential is mounted into the router container.",
            file=sys.stderr,
        )
        # Return the digest of the exact head bytes fetched from GCS, not a
        # re-read of the local staged file. Make passes this pin to the router.
        print(digest(objects["head.json"]))
        return 0
    except StageError as exc:
        print(f"HMM policy staging failed: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
