"""Check that every place that names the web build's Node and pnpm versions agrees."""

import json
import re
import tomllib
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MISE = tomllib.loads((ROOT / "mise.toml").read_text())["tools"]
PACKAGE = json.loads((ROOT / "web/package.json").read_text())
DOCKERFILE = (ROOT / "Dockerfile").read_text()
WORKFLOWS = {
    name: (ROOT / name).read_text()
    for name in (
        ".github/workflows/mirror-ci.yml",
        ".github/workflows/release.yml",
        # Gitea verifies main after each merge.
        ".gitea/workflows/template-check.yml",
    )
}


class WebBuildTest(unittest.TestCase):
    def test_pnpm_version_agrees(self):
        self.assertEqual(PACKAGE["packageManager"], "pnpm@" + MISE["pnpm"])
        self.assertIn("pnpm@%s" % MISE["pnpm"], DOCKERFILE)

    def test_node_version_agrees(self):
        self.assertRegex(MISE["node"], r"^\d+\.\d+\.\d+$")
        self.assertIn("FROM node:%s-alpine" % MISE["node"], DOCKERFILE)
        for name, text in WORKFLOWS.items():
            versions = re.findall(r"node-version: (\S+)", text)
            self.assertEqual(versions, [MISE["node"]], name)

    def test_workflows_install_pnpm_before_verify(self):
        for name, text in WORKFLOWS.items():
            self.assertIn("pnpm/action-setup@", text, name)
            self.assertIn("package_json_file: web/package.json", text, name)
            self.assertLess(text.index("pnpm/action-setup@"), text.index("run: make verify"), name)
            self.assertLess(text.index("actions/setup-node@"), text.index("run: make verify"), name)

    def test_image_builds_the_frontend_before_go(self):
        self.assertLess(DOCKERFILE.index("pnpm build"), DOCKERFILE.index("go build"))
        self.assertIn("pnpm install --frozen-lockfile", DOCKERFILE)
        self.assertIn("COPY --from=web /src/internal/web/dist ./internal/web/dist", DOCKERFILE)

    def test_lockfile_is_committed(self):
        self.assertTrue((ROOT / "web/pnpm-lock.yaml").is_file())


if __name__ == "__main__":
    unittest.main()
