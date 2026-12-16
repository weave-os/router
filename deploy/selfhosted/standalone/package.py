#!/usr/bin/env python3
"""Render the digest-locked public standalone release and its checksum."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[2]
SEMVER_TAG = r"selfhosted-v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)"
IMAGE_REF = r"[a-z0-9][a-z0-9./_:-]*@sha256:[0-9a-f]{64}"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--router", required=True)
    parser.add_argument("--migrate", required=True)
    parser.add_argument("--classifier", required=True)
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if not re.fullmatch(SEMVER_TAG, args.tag):
        parser.error("tag must be selfhosted-vMAJOR.MINOR.PATCH")
    if not re.fullmatch(r"[0-9a-f]{40}", args.revision):
        parser.error("revision must be a full git commit SHA")

    compose = (HERE / "docker-compose.yml").read_text()
    for key in ("router", "migrate", "classifier"):
        ref = getattr(args, key)
        if not re.fullmatch(IMAGE_REF, ref):
            parser.error(f"{key} image must be pinned by SHA-256 digest")
        token = f"@{key.upper()}_IMAGE@"
        if compose.count(token) != 1:
            parser.error(f"expected a single Compose placeholder: {token}")
        compose = compose.replace(token, ref)

    images = {}
    for service, ref in re.findall(r'^  ([\w-]+):\n    image: "?([^"\s]+)"?$', compose, re.M):
        if not re.fullmatch(IMAGE_REF, ref):
            parser.error(f"unpinned Compose image: {service}")
        images[service] = ref
    if set(images) != {"router", "migrate", "classifier", "postgres", "pubsub-emulator"}:
        parser.error("Compose image list does not match bundle services")

    schema_version = subprocess.check_output(
        ["sh", str(HERE / "schema-version.sh"), str(ROOT / "db" / "migrations")], text=True
    )
    manifest = {
        "bundle_schema_version": 1,
        "tag": args.tag,
        "source_revision": args.revision,
        "router_schema_version": int(schema_version),
        "images": images,
    }
    name = f"router-standalone-{args.tag}"
    args.output.mkdir(parents=True, exist_ok=True)
    archive = args.output / f"{name}.tar.gz"
    with tempfile.TemporaryDirectory() as staging:
        bundle = Path(staging) / name
        bundle.mkdir()
        (bundle / "docker-compose.yml").write_text(compose)
        (bundle / "manifest.json").write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
        for file in (".env.example", "pubsub.sh"):
            (bundle / file).write_bytes((HERE / file).read_bytes())
        subprocess.run(
            ["go", "run", "./deploy/selfhosted/standalone/hmm-stub", "registry", str(bundle / "registry")],
            cwd=ROOT,
            check=True,
        )
        with tarfile.open(archive, "w:gz") as output:
            output.add(bundle, arcname=name)
    digest = hashlib.sha256(archive.read_bytes()).hexdigest()
    (args.output / f"{archive.name}.sha256").write_text(f"{digest}  {archive.name}\n")


if __name__ == "__main__":
    main()
