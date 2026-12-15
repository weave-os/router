#!/usr/bin/env python3
"""Regression tests for the repository documentation checker."""

from __future__ import annotations

import tempfile
import unittest
from unittest.mock import patch
from pathlib import Path

from scripts import check_docs


class CheckDocsTests(unittest.TestCase):
    def test_parser_preserves_live_links_after_fenced_examples(self) -> None:
        examples = {
            "thematic break": "- - -\n  ~~~\n[sample](example.md)\n  ~~~",
            "paragraph number": "Paragraph\n2. continuation\n  ~~~\n[sample](example.md)\n  ~~~",
            "tab indentation": "- item\n  ~~~\n\t[sample](example.md)\n  ~~~",
            "wrapped list paragraph": "- item\nwrapped\n\n  ~~~\n  [sample](example.md)",
        }
        for case, example in examples.items():
            with self.subTest(case=case):
                text = f"{example}\n\n[real](missing.md)\n"
                self.assertEqual(
                    list(check_docs.markdown_targets(text)), [(text.index("[real]"), "missing.md")]
                )

    def test_dedent_ends_list_fence_before_unrelated_marker(self) -> None:
        text = "- List\n\n  ~~~\n  [sample](example.md)\n\n[real](missing.md)\n\n    ~~~\n"
        self.assertEqual(list(check_docs.markdown_targets(text)), [(text.index("[real]"), "missing.md")])

    def test_bullet_inside_example_cannot_indent_the_next_fence(self) -> None:
        text = "  ~~~\n- sample\n  ~~~\n\n  ~~~\n    ~~~\n[sample](example.md)\n  ~~~\n[real](missing.md)\n"
        self.assertEqual(list(check_docs.markdown_targets(text)), [(text.index("[real]"), "missing.md")])

    def test_top_level_fence_keeps_deeply_indented_marker_in_example(self) -> None:
        text = "  ~~~\n    ~~~\n[sample](example.md)\n  ~~~\n[real](missing.md)\n"
        self.assertEqual(list(check_docs.markdown_targets(text)), [(text.index("[real]"), "missing.md")])

    def test_list_fence_with_indented_closer_preserves_later_links(self) -> None:
        for item in ("1. Example", "- Example\n  continuation"):
            with self.subTest(item=item):
                text = f"{item}\n\n   ~~~\n   [sample](example.md)\n    ~~~\n\n[real](missing.md)\n"
                self.assertEqual(
                    list(check_docs.markdown_targets(text)), [(text.index("[real]"), "missing.md")]
                )

    def test_inline_backticks_do_not_hide_paths_before_a_fence(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            skill = Path(".agents/skills/example/SKILL.md")
            (root / skill).parent.mkdir(parents=True)
            (root / skill).write_text(
                "````inline `example````\n\n"
                "`internal/missing`\n\n"
                "````\n`internal/fenced`\n````\n"
            )
            with patch.object(check_docs, "tracked", return_value=[]):
                errors = check_docs.check_skill_paths(root, [skill])
            self.assertEqual(errors, [f"{skill}:3: missing internal path 'internal/missing'"])

    @patch("subprocess.check_output", return_value=b"internal/router/router.go\0internal/router/widget/main.go\0")
    def test_skill_paths_detect_deleted_package_even_when_directory_remains(self, _ls_files) -> None:
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            skill = Path(".agents/skills/example/SKILL.md")
            (root / skill).parent.mkdir(parents=True)
            (root / skill).write_text(
                "````md\n```\n`internal/fenced`\n````\n"
                "~~~md\n`internal/example`\n~~~~\n"
                "`internal/<adapter>/` `internal/router/...` `internal/translate/responses*.go`\n"
                "`go test ./internal/example` `internal/router/{a,b}`\n"
                "`internal/router` `./internal/router/widget/` `internal/router/widget/main.go`\n"
            )
            (root / "doc.md").write_text("`internal/example`\n")
            source = root / "internal/router/widget/main.go"
            source.parent.mkdir(parents=True)
            source.write_text("package widget\n")
            (source.parent.parent / "router.go").write_text("package router\n")
            markdown = [skill, Path("doc.md")]
            self.assertEqual(check_docs.check_skill_paths(root, markdown), [])
            source.unlink()
            (source.parent / "untracked.go").write_text("package widget\n")
            self.assertEqual(
                check_docs.check_skill_paths(root, markdown),
                [
                    f"{skill}:10: missing internal path './internal/router/widget/'",
                    f"{skill}:10: missing internal path 'internal/router/widget/main.go'",
                ],
            )

    def test_tracked_scan_skips_deleted_sources_without_hiding_broken_links(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "current.go").write_text("package current\n")
            with patch("subprocess.check_output", return_value=b"removed.go\0current.go\0"):
                self.assertEqual(check_docs.tracked(root, "*.go"), [Path("current.go")])
            (root / "doc.md").write_text("[removed](removed.go)\n")
            errors, _ = check_docs.check_links(root, [Path("doc.md")])
            self.assertEqual(errors, ["doc.md:1: missing local link target 'removed.go'"])

    def test_link_diagnostic_uses_original_line_after_fenced_block(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "doc.md").write_text(
                "before\n"
                "```\n"
                "[ignored](missing-in-fence.md)\n"
                "```\n"
                "after\n"
                "[broken](missing.md)\n"
            )

            errors, _ = check_docs.check_links(root, [Path("doc.md")])

        self.assertEqual(
            errors,
            ["doc.md:6: missing local link target 'missing.md'"],
        )

    def test_symbol_must_be_declared_not_only_mentioned_in_a_comment(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "widget.go").write_text(
                "package widget\n"
                "\n"
                "// Retired used to live here.\n"
                "type Gadget struct{ Size int }\n"
                "\n"
                "func (Gadget) Spin() {}\n"
                "\n"
                "const label = \"Phantom\"\n"
            )
            (root / "doc.md").write_text(
                "`widget.Gadget`, `widget.Size`, `widget.Spin`, `widget.Retired`, `widget.Phantom`\n"
                "`widget.Gad*`, `widget.Zip*`\n"
            )
            with patch.object(check_docs, "tracked", return_value=[Path("widget.go")]):
                errors = check_docs.check_symbols(root, [Path("doc.md")])

        self.assertEqual(
            errors,
            [
                "doc.md:1: missing repository symbol widget.Retired",
                "doc.md:1: missing repository symbol widget.Phantom",
                "doc.md:2: missing repository symbol widget.Zip*",
            ],
        )


if __name__ == "__main__":
    unittest.main()
