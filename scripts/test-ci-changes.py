#!/usr/bin/env python3
"""Test the CI scope classifier and its agreement with the Go sources."""

import os
from pathlib import Path, PurePosixPath
import re
import subprocess
import sys
import tempfile
import unittest

import ci_changes as changes

ROOT = Path(__file__).resolve().parent.parent
LITERAL = re.compile(r'"((?:[^"\\\n]|\\.)*)"|`([^`]*)`')
EMBED = re.compile(r"^//go:embed (.+)$", re.M)
SKIPPED_DIRECTORIES = {".git", ".worktrees", "node_modules", "dist", "tmp"}
# Literals that name a repository path by chance. Each one reads no
# repository file.
NOT_REPOSITORY_READS = {
    # A key prefix in the in-memory console dist (fstest.MapFS).
    ("internal/console/spa_test.go", "docs/"),
}


def go_files():
    for directory, names, files in os.walk(ROOT):
        names[:] = [n for n in names if n not in SKIPPED_DIRECTORIES]
        for name in files:
            if name.endswith(".go"):
                yield Path(directory) / name


def repository_path(candidate):
    """Return the repository-relative POSIX path of an existing file or directory."""
    try:
        resolved = candidate.resolve()
        relative = resolved.relative_to(ROOT)
    except (OSError, ValueError):
        return None
    if not resolved.exists() or relative == Path("."):
        return None
    return relative.as_posix()


def go_read_paths():
    """Return each repository path that a Go string literal or embed names."""
    found = {}
    for source in go_files():
        text = source.read_text(encoding="utf-8")
        package = source.parent
        # A bare word such as "console" is an identifier more often than a
        # path, so a literal must hold a separator or a file extension.
        values = [v for a, b in LITERAL.findall(text) if ("/" in (v := a or b) or PurePosixPath(v).suffix)]
        for pattern in EMBED.findall(text):
            values.extend(p.removeprefix("all:") for p in pattern.split())
        reader = source.relative_to(ROOT).as_posix()
        for value in values:
            if (reader, value) in NOT_REPOSITORY_READS:
                continue
            value = value.split("#", 1)[0]
            if not value or len(value) > 200 or any(c in value for c in " \t\n%*?\\:"):
                continue
            for candidate in (ROOT / value, package / value):
                path = repository_path(candidate)
                if path:
                    found.setdefault(path, reader)
    return found


class ClassifierTests(unittest.TestCase):
    def test_documentation_and_site_files_are_docs(self):
        for path in ("CHANGELOG.md", "DESIGN.md", "AGENTS.md", "docs/plans/README.md", "docs/plans/launch-readiness-plan.html",
                     "docs/OPERATOR-GUIDE.md", "docs/site/operate-starport/upgrades.md", "website/src/lib/splash-facts.ts",
                     "website/package.json", ".github/ISSUE_TEMPLATE/bug_report.md", ".github/pull_request_template.md",
                     ".github/CODEOWNERS"):
            self.assertEqual(changes.classify_paths([path]), "docs", path)

    def test_console_source_with_docs_is_console(self):
        self.assertEqual(changes.classify_paths(["console/src/app.tsx", "CHANGELOG.md"]), "console")
        self.assertEqual(changes.classify_paths(["console/package.json"]), "console")

    def test_go_read_documentation_is_full(self):
        for path in sorted(changes.GO_READ_DOC_FILES) + ["docs/site/generated/settings.md"]:
            self.assertEqual(changes.classify_paths(["CHANGELOG.md", path]), "full", path)

    def test_code_build_and_unknown_files_are_full(self):
        for path in ("internal/app/app.go", "go.mod", "go.sum", "Makefile", "Dockerfile", "scripts/app_shards.py",
                     ".github/workflows/ci.yml", ".github/dependabot.yml", ".env.example", "skills/starport/SKILL.md",
                     "internal/console/dist/.gitkeep", "config/example.yaml", "LICENSE", "docs", "console",
                     "README.md", "examples/README.md", "unknown"):
            self.assertEqual(changes.classify_paths(["CHANGELOG.md", "console/src/a.ts", path]), "full", path)

    def test_unsafe_or_empty_input_is_full(self):
        for paths in ([], [""], ["/docs/a.md"], ["docs/../internal/app/app.go"]):
            self.assertEqual(changes.classify_paths(paths), "full", paths)

    def test_only_an_unlabeled_pull_request_can_skip(self):
        docs = ["docs/plans/README.md"]
        self.assertEqual(changes.decide("pull_request", "", "false", docs), ("docs", False))
        self.assertEqual(changes.decide("pull_request", "", "true", docs), ("full", False))
        self.assertEqual(changes.decide("pull_request", "", "false", None), ("full", False))
        self.assertEqual(changes.decide("push", "", "false", docs), ("full", False))
        self.assertEqual(changes.decide("push", "false", "false", None), ("full", False))
        self.assertEqual(changes.decide("push", "true", "false", None), ("full", True))
        self.assertEqual(changes.decide("schedule", "", "false", None), ("full", True))
        self.assertEqual(changes.decide("workflow_dispatch", "", "false", None), ("full", True))

    def test_command_reads_nul_separated_paths(self):
        with tempfile.TemporaryDirectory() as temporary:
            listing = Path(temporary) / "changed"
            listing.write_bytes(b"docs/a b.md\0website/x\0")
            script = Path(changes.__file__)
            result = subprocess.run([sys.executable, str(script), "--event", "pull_request", "--paths-file", str(listing)],
                                    capture_output=True, text=True, check=True)
            self.assertEqual(result.stdout, "scope=docs\nrace_all=false\n")
            result = subprocess.run([sys.executable, str(script), "--event", "schedule"], capture_output=True, text=True, check=True)
            self.assertEqual(result.stdout, "scope=full\nrace_all=true\n")


class SourceAgreementTests(unittest.TestCase):
    def test_every_path_that_go_reads_selects_the_full_scope(self):
        paths = go_read_paths()
        # Known reads prove that the scan still finds them.
        for path in ("README.md", "docs/PERFORMANCE.md", "docs/site/generated", "skills/starport/SKILL.md"):
            self.assertIn(path, paths)
        for path, reader in sorted(paths.items()):
            probe = path if (ROOT / path).is_file() else str(PurePosixPath(path) / "probe.md")
            self.assertEqual(changes.classify_paths([probe]), "full", f"{reader} reads {path}")


if __name__ == "__main__":
    unittest.main()
