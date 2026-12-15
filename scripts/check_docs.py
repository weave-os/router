#!/usr/bin/env python3
"""Check repository-local documentation links, skill paths, symbols, and index drift."""

from __future__ import annotations

import html
import json
import re
import subprocess
import sys
from collections import defaultdict
from pathlib import Path
from urllib.parse import unquote, urlsplit


INLINE_LINK_RE = re.compile(r"!?\[[^\]]*\]\((<[^>]+>|[^)\s]+)")
REFERENCE_LINK_RE = re.compile(r"^\s*\[(?!\^)[^\]]+\]:\s*(<[^>]+>|\S+)", re.MULTILINE)
HEADING_RE = re.compile(r"^ {0,3}#{1,6}\s+(.+?)\s*#*\s*$", re.MULTILINE)
CODE_SPAN_RE = re.compile(r"(?<!`)`([^`\n]+)`(?!`)")
INTERNAL_PATH_RE = re.compile(r"(?:\./)?internal/(?:[\w-]+/)*[\w-]+(?:\.[\w-]+)*/?")
QUALIFIED_SYMBOL_RE = re.compile(r"\b([a-z][a-z0-9_]*)\.([A-Z][A-Za-z0-9_]*)\b(\*)?")
FENCE_RE = re.compile(r"^(?P<indent> *)(?P<marker>`{3,}|~{3,})(?P<info>.*)", re.MULTILINE)
LIST_ITEM_RE = re.compile(r" *(?:[-+*]|[0-9]{1,9}[.)]) +")

MODULE_ROOT = Path(__file__).resolve().parent.parent

# These public governance documents are maintained by a separate workstream.
# Keeping the exceptions exact prevents them from masking any other broken link.
KNOWN_MISSING_LINKS = {
    (Path("CONTRIBUTING.md"), "CODE_OF_CONDUCT.md"),
    (Path("CONTRIBUTING.md"), "SECURITY.md"),
}


def repo_root() -> Path:
    output = subprocess.check_output(["git", "rev-parse", "--show-toplevel"], text=True)
    return Path(output.strip()).resolve()


def tracked(root: Path, pattern: str) -> list[Path]:
    output = subprocess.check_output(["git", "ls-files", "-z", "--", pattern], cwd=root)
    return [Path(name.decode()) for name in output.split(b"\0") if name and (root / Path(name.decode())).is_file()]


def fence_list_indent(text: str, opening: re.Match[str]) -> int:
    """Find the list item owning an indented fence, across blank and continuation lines."""
    indent = len(opening["indent"])
    for line in reversed(text[:opening.start()].splitlines()):
        if not line.strip():
            continue
        item = LIST_ITEM_RE.match(line)
        if item and item.end() <= indent:
            return item.end()
        indent = min(indent, len(line) - len(line.lstrip(" ")))
        if not indent:
            break
    return 0


def without_fences(text: str) -> str:
    """Mask fenced blocks while preserving every source character offset."""
    masked = list(text)
    opening = None
    for match in FENCE_RE.finditer(text):
        if opening is None:
            if len(match["indent"]) > 3:
                continue
            # Markdown forbids backticks in a backtick fence's info string.
            if match["marker"].startswith("`") and "`" in match["info"]:
                continue
            opening = match
        elif (
            match["marker"].startswith(opening["marker"])
            and not match["info"].strip()
            and (
                len(match["indent"]) <= 3
                or len(match["indent"]) <= 3 + fence_list_indent(text, opening)
            )
        ):
            start, end = opening.start(), match.end()
            masked[start:end] = re.sub(r"[^\n]", " ", text[start:end])
            opening = None
    return "".join(masked)


def line_number(text: str, offset: int) -> int:
    return text.count("\n", 0, offset) + 1


def markdown_targets(text: str):
    for pattern in (INLINE_LINK_RE, REFERENCE_LINK_RE):
        for match in pattern.finditer(without_fences(text)):
            yield match.start(), match.group(1).strip("<>")


def github_slug(value: str) -> str:
    value = re.sub(r"!\[([^\]]*)\]\([^)]*\)", r"\1", value)
    value = re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", value)
    value = re.sub(r"<[^>]+>", "", value)
    value = html.unescape(value).lower().replace("`", "")
    value = "".join(char for char in value if char.isalnum() or char in {" ", "-", "_"})
    return re.sub(r"\s", "-", value)


def anchors(path: Path) -> set[str]:
    seen: defaultdict[str, int] = defaultdict(int)
    result = set()
    text = without_fences(path.read_text())
    for match in HEADING_RE.finditer(text):
        base = github_slug(match.group(1))
        count = seen[base]
        seen[base] += 1
        result.add(base if count == 0 else f"{base}-{count}")
    result.update(re.findall(r"\bid=[\"']([^\"']+)[\"']", text))
    return result


def check_links(
    root: Path, markdown: list[Path]
) -> tuple[list[str], dict[Path, set[Path]]]:
    errors = []
    linked: dict[Path, set[Path]] = defaultdict(set)
    anchor_cache: dict[Path, set[str]] = {}

    for relative in markdown:
        path = root / relative
        text = path.read_text()
        for offset, raw_target in markdown_targets(text):
            parsed = urlsplit(raw_target)
            if parsed.scheme or parsed.netloc or parsed.path.startswith("/"):
                continue
            target_text = unquote(parsed.path)
            target = path if not target_text else (path.parent / target_text).resolve()
            try:
                target_relative = target.relative_to(root)
            except ValueError:
                target_relative = Path("..") / target.name

            if not target.exists():
                if (relative, target_text) not in KNOWN_MISSING_LINKS:
                    errors.append(
                        f"{relative}:{line_number(text, offset)}: "
                        f"missing local link target {raw_target!r}"
                    )
                continue

            linked[relative].add(target_relative)
            if parsed.fragment and target.suffix.lower() == ".md":
                expected = unquote(parsed.fragment)
                available = anchor_cache.setdefault(target, anchors(target))
                if expected not in available:
                    errors.append(
                        f"{relative}:{line_number(text, offset)}: "
                        f"missing Markdown anchor #{expected} in {target_relative}"
                    )

    return errors, linked


def check_skill_paths(root: Path, markdown: list[Path]) -> list[str]:
    """Check standalone literal paths against the files a clean checkout contains."""
    files = set(tracked(root, "internal/*"))
    directories = {parent for path in files for parent in path.parents}
    errors = []
    for relative in markdown:
        if not relative.is_relative_to(".agents/skills"):
            continue
        text = without_fences((root / relative).read_text())
        for span in CODE_SPAN_RE.finditer(text):
            literal = span.group(1).strip()
            if not INTERNAL_PATH_RE.fullmatch(literal):
                continue
            path = Path(literal)
            if path in directories or (not literal.endswith("/") and path in files):
                continue
            errors.append(
                f"{relative}:{line_number(text, span.start())}: missing internal path {literal!r}"
            )
    return errors


def repository_packages(root: Path) -> dict[str, set[str]]:
    """Map each Go package name to the identifiers its non-test sources declare."""
    sources = [
        str((root / relative).resolve())
        for relative in tracked(root, "*.go")
        if not relative.name.endswith("_test.go")
    ]
    output = subprocess.run(
        ["go", "run", "./scripts/docsymbols"],
        cwd=MODULE_ROOT,
        input="\n".join(sources),
        capture_output=True,
        text=True,
        check=True,
    ).stdout
    return {name: set(symbols) for name, symbols in json.loads(output).items()}


def check_symbols(root: Path, markdown: list[Path]) -> list[str]:
    errors = []
    packages = repository_packages(root)
    for relative in markdown:
        text = (root / relative).read_text()
        scan_text = without_fences(text)
        for span in CODE_SPAN_RE.finditer(scan_text):
            for match in QUALIFIED_SYMBOL_RE.finditer(span.group(1)):
                package, symbol, wildcard = match.groups()
                if package not in packages:
                    continue
                declared = packages[package]
                if wildcard:
                    found = any(name.startswith(symbol) for name in declared)
                else:
                    found = symbol in declared
                if not found:
                    errors.append(
                        f"{relative}:{line_number(scan_text, span.start())}: "
                        f"missing repository symbol {package}.{symbol}{wildcard or ''}"
                    )
    return errors


def check_docs_index(markdown: list[Path], linked: dict[Path, set[Path]]) -> list[str]:
    index = Path("docs/README.md")
    expected = {
        path for path in markdown if path.parent == Path("docs") and path != index
    }
    missing = sorted(expected - linked[index])
    return [f"{index}: missing index entry for {path}" for path in missing]


def main() -> int:
    try:
        root = repo_root()
        markdown = tracked(root, "*.md")
        link_errors, linked = check_links(root, markdown)
        errors = (
            link_errors
            + check_skill_paths(root, markdown)
            + check_symbols(root, markdown)
            + check_docs_index(markdown, linked)
        )
    except (OSError, subprocess.CalledProcessError, UnicodeError, ValueError) as error:
        print(f"documentation check failed: {error}", file=sys.stderr)
        if isinstance(error, subprocess.CalledProcessError) and error.stderr:
            print(error.stderr.rstrip(), file=sys.stderr)
        return 1

    if errors:
        print("\n".join(errors), file=sys.stderr)
        print(f"documentation check found {len(errors)} error(s)", file=sys.stderr)
        return 1
    print(f"Checked {len(markdown)} tracked Markdown files.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
