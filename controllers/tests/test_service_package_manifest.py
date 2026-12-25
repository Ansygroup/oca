import base64
import hashlib
import json
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

from scripts.service_package_manifest import (
    MANIFEST_TYPE,
    ManifestError,
    _base64url_encode,
    _canonical_json,
    _sign,
    create_manifest,
    verify_manifest,
)


def decode_base64url(value: str) -> bytes:
    encoded = value.encode("ascii")
    return base64.urlsafe_b64decode(encoded + b"=" * (-len(encoded) % 4))


@unittest.skipUnless(shutil.which("openssl"), "openssl is required")
class ServicePackageManifestTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.directory = Path(self.temporary.name)
        self.artifact = self.directory / "noca-controllers-linux-x86_64-v1.2.3.tar.gz"
        self.artifact.write_bytes(b"synthetic service archive\n")
        self.private_key = self.directory / "private.pem"
        self.public_key = self.directory / "public.pem"
        self.other_private_key = self.directory / "other-private.pem"
        self.other_public_key = self.directory / "other-public.pem"
        self._generate_key_pair(self.private_key, self.public_key)
        self._generate_key_pair(self.other_private_key, self.other_public_key)
        self.manifest = self.directory / f"{self.artifact.name}.manifest.json"

    def tearDown(self):
        self.temporary.cleanup()

    def _generate_key_pair(self, private_key: Path, public_key: Path) -> None:
        generated = subprocess.run(
            [
                "openssl",
                "genpkey",
                "-algorithm",
                "ED25519",
                "-out",
                str(private_key),
            ],
            check=False,
            capture_output=True,
        )
        self.assertEqual(
            generated.returncode, 0,
            f"OpenSSL Ed25519 key generation failed: {generated.stderr.decode('utf-8', 'replace')}",
        )
        subprocess.run(
            [
                "openssl",
                "pkey",
                "-in",
                str(private_key),
                "-pubout",
                "-out",
                str(public_key),
            ],
            check=True,
            capture_output=True,
        )

    def _create(self) -> None:
        create_manifest(
            artifact=self.artifact,
            output=self.manifest,
            private_key=self.private_key,
            version="1.2.3",
            platform="linux",
            architecture="x86_64",
            media_type="application/gzip",
            project_id="188422",
            project_path="NVIDIA/NOCA",
            source_commit="0123456789abcdef0123456789abcdef01234567",
            source_ref="v1.2.3",
            pipeline_id="66257266",
            pipeline_url="https://gitlab.example/pipelines/66257266",
            job_id="425895487",
            job_url="https://gitlab.example/jobs/425895487",
        )

    def _replace_signed_payload(self, payload: object) -> None:
        envelope = json.loads(self.manifest.read_text(encoding="utf-8"))
        envelope["payload"] = _base64url_encode(_canonical_json(payload))
        signing_input = (
            f"{envelope['protected']}.{envelope['payload']}".encode("ascii")
        )
        envelope["signature"] = _base64url_encode(
            _sign(signing_input, self.private_key)
        )
        self.manifest.write_text(json.dumps(envelope), encoding="utf-8")

    def test_create_and_verify_bind_artifact_and_build_identity(self):
        self._create()

        payload = verify_manifest(
            artifact=self.artifact,
            manifest=self.manifest,
            public_key=self.public_key,
        )
        envelope = json.loads(self.manifest.read_text(encoding="utf-8"))
        protected = json.loads(decode_base64url(envelope["protected"]))

        self.assertEqual(payload["schema_version"], 1)
        self.assertEqual(
            payload["artifact"],
            {
                "architecture": "x86_64",
                "media_type": "application/gzip",
                "name": self.artifact.name,
                "platform": "linux",
                "sha256": hashlib.sha256(self.artifact.read_bytes()).hexdigest(),
                "size": self.artifact.stat().st_size,
                "version": "1.2.3",
            },
        )
        self.assertEqual(payload["build"]["system"], "github-actions")
        self.assertEqual(
            payload["build"]["source_commit"],
            "0123456789abcdef0123456789abcdef01234567",
        )
        self.assertEqual(payload["build"]["pipeline_id"], "66257266")
        self.assertEqual(payload["build"]["job_id"], "425895487")
        self.assertEqual(protected["alg"], "EdDSA")
        self.assertEqual(protected["typ"], MANIFEST_TYPE)
        self.assertRegex(protected["kid"], r"^sha256:[0-9a-f]{64}$")

    def test_verify_still_accepts_signed_legacy_provenance(self):
        self._create()
        envelope = json.loads(self.manifest.read_text())
        payload = json.loads(decode_base64url(envelope["payload"]))
        payload["build"]["system"] = "gitlab-ci"
        self._replace_signed_payload(payload)
        verified = verify_manifest(artifact=self.artifact, manifest=self.manifest, public_key=self.public_key)
        self.assertEqual(verified["build"]["system"], "gitlab-ci")

    def test_verify_rejects_same_size_artifact_mutation(self):
        self._create()
        original = self.artifact.read_bytes()
        self.artifact.write_bytes(bytes([original[0] ^ 1]) + original[1:])

        with self.assertRaisesRegex(ManifestError, "SHA-256"):
            verify_manifest(
                artifact=self.artifact,
                manifest=self.manifest,
                public_key=self.public_key,
            )

    def test_verify_rejects_signature_mutation(self):
        self._create()
        envelope = json.loads(self.manifest.read_text(encoding="utf-8"))
        first = envelope["signature"][0]
        envelope["signature"] = ("A" if first != "A" else "B") + envelope[
            "signature"
        ][1:]
        self.manifest.write_text(json.dumps(envelope), encoding="utf-8")

        with self.assertRaisesRegex(ManifestError, "openssl failed"):
            verify_manifest(
                artifact=self.artifact,
                manifest=self.manifest,
                public_key=self.public_key,
            )

    def test_verify_rejects_untrusted_public_key(self):
        self._create()

        with self.assertRaisesRegex(ManifestError, "trusted public key"):
            verify_manifest(
                artifact=self.artifact,
                manifest=self.manifest,
                public_key=self.other_public_key,
            )

    def test_verify_rejects_malformed_signed_build_metadata(self):
        self._create()
        envelope = json.loads(self.manifest.read_text(encoding="utf-8"))
        original_payload = json.loads(decode_base64url(envelope["payload"]))

        malformed_builds = (
            None,
            {"source_commit": "commit-only"},
            {**original_payload["build"], "unexpected": "value"},
            {**original_payload["build"], "source_commit": ""},
            {**original_payload["build"], "pipeline_id": 66257266},
        )
        for build_data in malformed_builds:
            with self.subTest(build_data=build_data):
                payload = {**original_payload, "build": build_data}
                self._replace_signed_payload(payload)
                with self.assertRaisesRegex(ManifestError, "build metadata"):
                    verify_manifest(
                        artifact=self.artifact,
                        manifest=self.manifest,
                        public_key=self.public_key,
                    )

    def test_create_rejects_non_ed25519_private_key(self):
        rsa_key = self.directory / "rsa-private.pem"
        subprocess.run(
            ["openssl", "genpkey", "-algorithm", "RSA", "-out", str(rsa_key)],
            check=True,
            capture_output=True,
        )

        with self.assertRaisesRegex(ManifestError, "Ed25519"):
            create_manifest(
                artifact=self.artifact,
                output=self.manifest,
                private_key=rsa_key,
                version="1.2.3",
                platform="linux",
                architecture="x86_64",
                media_type="application/gzip",
                project_id="188422",
                project_path="NVIDIA/NOCA",
                source_commit="0123456789abcdef0123456789abcdef01234567",
                source_ref="v1.2.3",
                pipeline_id="66257266",
                pipeline_url="https://gitlab.example/pipelines/66257266",
                job_id="425895487",
                job_url="https://gitlab.example/jobs/425895487",
            )


if __name__ == "__main__":
    unittest.main()
