import hashlib
import json
import tempfile
import unittest
from pathlib import Path

from stage_hmm_policy import StageError, fetch_policy_bundle, parse_registry_root, write_staged_bundle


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
        for bad in ("", "https://example-bucket/prefix", "gs://example-bucket", "gs://bucket/prefix?x=1"):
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
        self.assertEqual(head, bundle["head.json"])
        self.assertIn("router_policy/v1/releases/sha256/", next(k for k in bundle if "releases/" in k))
        self.assertIn("router_policy/v1/policies/sha256/", next(k for k in bundle if "policies/" in k))

    def test_rejects_wrong_environment(self):
        root, head, _, _ = self._bundle()
        with self.assertRaisesRegex(StageError, "staging-01 or prod-01"):
            fetch_policy_bundle(root, "development", lambda _: head)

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
            release_data and json.loads(head)["release_uri"]: release,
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
            write_staged_bundle(output, {
                "head.json": head,
                "router_policy/v1/releases/sha256/release.json": release,
                "router_policy/v1/policies/sha256/policy.json": policy,
            })
            self.assertFalse((output / "stale.txt").exists())
            self.assertEqual(head, (output / "head.json").read_bytes())
            self.assertEqual(release, (output / "router_policy/v1/releases/sha256/release.json").read_bytes())


if __name__ == "__main__":
    unittest.main()
