"""Offline release checks for D-35, using copies of the four Applications."""

from contextlib import redirect_stdout
from io import StringIO
from pathlib import Path
import re
import shutil
import tempfile
import unittest

from release import ROOT, bump_gitops, release_version


class ReleaseVersionTests(unittest.TestCase):
    def test_exact_tags(self):
        for version in ("0.6.0", "0.6.0-rc.1", "1.2.3-1alpha.0"):
            with self.subTest(version=version):
                self.assertEqual(release_version(f"v{version}"), version)

    def test_rejects_non_release_tags(self):
        for tag in (
            "0.6.0", "v0.6", "v00.6.0", "v0.6.0-rc.01", "v0.6.0+build.1",
            "v0.6.0-*", "v0.6.0\n", "v0.6.0/x", "v0.6.0-" + "a" * 123,
            "v18446744073709551616.1.1",
        ):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release_version(tag)


class GitOpsBumpTests(unittest.TestCase):
    version = "0.6.0-rc.1"
    gitops = Path("infra/gitops")

    def setUp(self):
        scratch = tempfile.TemporaryDirectory(prefix="agentpay-release-test-")
        self.addCleanup(scratch.cleanup)
        self.root = Path(scratch.name)
        shutil.copytree(ROOT / self.gitops, self.root / self.gitops)
        # Use a known starting pin after later releases change the checked-in pins.
        for manifest in (self.root / self.gitops).glob("*/apps/*.yaml"):
            content = re.sub(r'(?m)^( +(?:targetRevision|tag): )"[^"]+"', r'\g<1>"0.6.0"', manifest.read_text())
            manifest.write_text(content)

    def snapshot(self):
        return {path: path.read_bytes() for path in (self.root / self.gitops).rglob("*") if path.is_file()}

    def test_preview_and_write_touch_only_six_version_scalars(self):
        before = self.snapshot()
        preview = StringIO()
        with redirect_stdout(preview):
            bump_gitops(self.root, self.version)
        self.assertEqual(before, self.snapshot())
        self.assertEqual(sum(line.startswith("--- ") for line in preview.getvalue().splitlines()), 4)
        self.assertEqual(sum(line.startswith("+") and not line.startswith("+++")
                             for line in preview.getvalue().splitlines()), 6)
        bump_gitops(self.root, self.version, write=True)
        expected = before.copy()
        for path, content in before.items():
            if path.parent.name != "apps":
                continue
            # Independent byte-level assertion against the four checked-in fixtures.
            expected[path] = content.replace(b'targetRevision: "0.6.0"', b'targetRevision: "0.6.0-rc.1"')
            if path.name == "agentpay.yaml":
                expected[path] = expected[path].replace(b'tag: "0.6.0"', b'tag: "0.6.0-rc.1"')
        self.assertEqual(expected, self.snapshot())
        preview = StringIO()
        with redirect_stdout(preview):
            bump_gitops(self.root, self.version)
        self.assertEqual(preview.getvalue(), "")

    def test_rejects_bad_manifest_before_any_writes(self):
        path = self.root / self.gitops / "eks/apps/agentpay.yaml"
        original = path.read_text()
        for old, new, error in (
            ('targetRevision: "0.6.0"', 'targetRevision: "*"', "exact inline SemVer"),
            ('targetRevision: "0.6.0"', 'targetRevision: "0.6.0"\n      targetRevision: "0.7.0"', "unique scalar"),
            ('tag: "0.6.0"', 'anotherKey: "0.6.0"', "tag"),
            ('repoURL: ghcr.io/bibekgupta3333/charts', 'repoURL: other.example/charts', "exactly one"),
            ('tag: "0.6.0"', 'tag: *version', "YAML aliases"),
        ):
            with self.subTest(new=new):
                self.assertIn(old, original)
                path.write_text(original.replace(old, new))
                before = self.snapshot()
                with self.assertRaisesRegex(ValueError, error):
                    bump_gitops(self.root, self.version, write=True)
                self.assertEqual(before, self.snapshot())


if __name__ == "__main__":
    unittest.main()
