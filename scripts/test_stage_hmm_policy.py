import hashlib
import io
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from stage_hmm_policy import (
    MAX_POLICY_OBJECT_BYTES,
    POLICY_PREFIX,
    RELEASE_PREFIX,
    StageError,
    fetch_policy_bundle,
    gcloud_fetcher,
    parse_registry_root,
    write_staged_bundle,
)


class StagePolicyTests(unittest.TestCase):
    def _bundle(self):
        root = "gs://example-bucket/router-policy"
        policy_payload = b'{"schema_version":"synthetic-policy"}'
        policy_sha = hashlib.sha256(policy_payload).hexdigest()
        release_payload = json.dumps(
            {"schema_version": "synthetic-release", "selection_policy": {
                "uri": f"{root}/router_policy/v1/policies/sha256/{policy_sha}.json",
                "sha256": policy_sha,
            }},
            separators=(",", ":"),
        ).encode()
        release_sha = hashlib.sha256(release_payload).hexdigest()
        head_payload = json.dumps(
            {"schema_version": "synthetic-head", "environment": "staging-01", "lane": "stable",
             "release_uri": f"{root}/router_policy/v1/releases/sha256/{release_sha}.json",
             "release_sha256": release_sha, "release_generation": 17},
            separators=(",", ":"),
        ).encode()
        return root, head_payload, release_payload, policy_payload

    def test_parse_registry_root_requires_bucket_and_prefix(self):
        self.assertEqual("gs://example-bucket/prefix", parse_registry_root("gs://example-bucket/prefix/"))
        for bad in ("", "https://example-bucket/prefix", "gs://example-bucket", "gs://bucket/prefix?x=1", "gs://[broken/prefix"):
            with self.subTest(bad=bad):
                with self.assertRaises(StageError):
                    parse_registry_root(bad)

    def test_fetch_policy_bundle_checks_identity_and_content_digests(self):
        root, head, release, policy = self._bundle()
        objects = {
            f"{root}/runtime_state/router_policy/v1/environments/staging-01/lanes/stable/head.json": head,
        }
        head_data = json.loads(head)
        objects[head_data["release_uri"]] = release
        release_data = json.loads(release)
        objects[release_data["selection_policy"]["uri"]] = policy

        bundle = fetch_policy_bundle(root, "staging-01", lambda uri: objects[uri])
        release_key = f"{RELEASE_PREFIX}{hashlib.sha256(release).hexdigest()}.json"
        policy_key = f"{POLICY_PREFIX}{hashlib.sha256(policy).hexdigest()}.json"
        self.assertEqual({"head.json", release_key, policy_key}, set(bundle))
        self.assertEqual(head, bundle["head.json"])
        self.assertEqual(release, bundle[release_key])
        self.assertEqual(policy, bundle[policy_key])

    def test_rejects_wrong_environment(self):
        root, head, _, _ = self._bundle()
        with self.assertRaisesRegex(StageError, "staging-01 or prod-01"):
            fetch_policy_bundle(root, "development", lambda _: head)

    def test_rejects_invalid_release_generation_values(self):
        root, head, _, _ = self._bundle()
        for generation in (True, 0, 2**63):
            with self.subTest(generation=generation):
                head_data = json.loads(head)
                head_data["release_generation"] = generation
                invalid_head = json.dumps(head_data).encode()
                with self.assertRaisesRegex(StageError, "invalid release generation"):
                    fetch_policy_bundle(root, "staging-01", lambda _: invalid_head)

    def test_gcloud_fetcher_rejects_oversized_objects(self):
        class FakeProcess:
            def __init__(self):
                self.stdout = io.BytesIO(b"x" * (MAX_POLICY_OBJECT_BYTES + 1))
                self.killed = False

            def kill(self):
                self.killed = True

            def wait(self):
                return -9 if self.killed else 0

        process = FakeProcess()
        with patch("stage_hmm_policy.subprocess.Popen", return_value=process):
            with self.assertRaisesRegex(StageError, "exceeds the .* staging limit"):
                gcloud_fetcher("reader@example.iam.gserviceaccount.com")("gs://example-bucket/prefix/object")
        self.assertTrue(process.killed)

    def test_rejects_release_digest_mismatch(self):
        root, head, _, _ = self._bundle()
        head_data = json.loads(head)
        head_data["release_sha256"] = "0" * 64
        head_data["release_uri"] = f"{root}/router_policy/v1/releases/sha256/{head_data['release_sha256']}.json"
        forged_head = json.dumps(head_data).encode()
        head_uri = f"{root}/runtime_state/router_policy/v1/environments/staging-01/lanes/stable/head.json"
        calls = {head_uri: forged_head, head_data["release_uri"]: b"not-the-release"}
        with self.assertRaisesRegex(StageError, "release bytes do not match"):
            fetch_policy_bundle(root, "staging-01", lambda uri: calls[uri])

    def test_rejects_policy_digest_mismatch(self):
        root, head, release, _ = self._bundle()
        head_uri = f"{root}/runtime_state/router_policy/v1/environments/staging-01/lanes/stable/head.json"
        release_data = json.loads(release)
        calls = {
            head_uri: head,
            json.loads(head)["release_uri"]: release,
            release_data["selection_policy"]["uri"]: b"tampered-policy",
        }
        with self.assertRaisesRegex(StageError, "policy bytes do not match"):
            fetch_policy_bundle(root, "staging-01", lambda uri: calls[uri])

    def test_write_staged_bundle_replaces_previous_snapshot(self):
        root, head, release, policy = self._bundle()
        with tempfile.TemporaryDirectory() as temp:
            output = Path(temp) / "hmm-policy"
            output.mkdir()
            (output / "stale.txt").write_text("old")
            release_key = f"{RELEASE_PREFIX}{hashlib.sha256(release).hexdigest()}.json"
            policy_key = f"{POLICY_PREFIX}{hashlib.sha256(policy).hexdigest()}.json"
            write_staged_bundle(output, {
                "head.json": head,
                release_key: release,
                policy_key: policy,
            })
            self.assertFalse((output / "stale.txt").exists())
            self.assertEqual(head, (output / "head.json").read_bytes())
            self.assertEqual(release, (output / release_key).read_bytes())
            self.assertEqual(policy, (output / policy_key).read_bytes())


if __name__ == "__main__":
    unittest.main()
