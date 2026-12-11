"""Contract checks for .github/workflows/release.yml (no CI execution)."""

import unittest
from pathlib import Path

WORKFLOW = Path(__file__).resolve().parents[1] / ".github/workflows/release.yml"
TEXT = WORKFLOW.read_text()


class ReleaseWorkflowTest(unittest.TestCase):
    def test_tag_triggered_only(self):
        self.assertIn("tags:", TEXT)
        self.assertIn("v[0-9]+.[0-9]+.[0-9]+*", TEXT)
        self.assertNotIn("pull_request", TEXT)

    def test_verify_gates_and_preflight_builds(self):
        self.assertIn("make verify", TEXT)
        self.assertIn("release_preflight.py", TEXT)
        # Preflight must run before any push/release step.
        self.assertLess(TEXT.index("release_preflight.py"), TEXT.index("docker push"))

    def test_image_is_stamped_with_the_tag(self):
        self.assertIn("MANTIK_VERSION: ${{ steps.tag.outputs.tag }}", TEXT)
        root = Path(__file__).resolve().parents[1]
        preflight = (root / "scripts/release_preflight.py").read_text()
        dockerfile = (root / "Dockerfile").read_text()
        for name, symbol in (("VERSION", "cli.Version"), ("REVISION", "cli.Revision")):
            self.assertIn('"%s=" +' % name, preflight)
            self.assertIn("%s=$%s" % (symbol, name), dockerfile)

    def test_permissions_scoped(self):
        self.assertIn("packages: write", TEXT)
        self.assertIn("contents: write", TEXT)
        self.assertIn("persist-credentials: false", TEXT)

    def test_digest_pinned_image_and_assets(self):
        self.assertIn("ghcr.io/", TEXT)
        self.assertIn("RepoDigests", TEXT)
        self.assertIn("docker save", TEXT)
        self.assertIn("SHA256SUMS", TEXT)
        self.assertIn("gh release create", TEXT)
        self.assertIn("receipt.json", TEXT)

    def test_release_upload_is_files_only(self):
        # Regression guard (v0.1.0): the CLI was extracted into assets/bin,
        # so the upload glob contained a directory and gh aborted.
        self.assertNotIn('"$assets/bin"', TEXT)
        self.assertIn("-type f", TEXT)
        self.assertNotIn('"$assets"/*', TEXT)

    def test_repo_guard_and_no_cancellation(self):
        self.assertIn("github.repository == 'subculture-collective/mantik'", TEXT)
        self.assertIn("cancel-in-progress: false", TEXT)


if __name__ == "__main__":
    unittest.main()
