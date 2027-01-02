#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Checks and joins the release notes of the next release.

Each pull request adds one note file to `site/docs/src/releases/next/`. Its front
matter names the section of the page: `feature`, `minor`, or `breaking`. A breaking
note also names its `topic`, the `####` heading it goes under. A feature note starts
with its own `###` heading. A minor or breaking note is a Markdown list.
`next/_page.md` is optional: its front matter sets the `title` and the optional
`desktopVersion` of the page, and its body is the opening text.

    python3 scripts/release_notes.py check
    python3 scripts/release_notes.py preview --version 0.63.0
    python3 scripts/release_notes.py join --version 0.63.0

`check` validates each note. `preview` prints the joined page. `join` writes
`site/docs/src/releases/X-Y-Z.mdx` and deletes the note files.
"""

import argparse
import re
import sys
from dataclasses import dataclass, field
from pathlib import Path

RELEASES = Path(__file__).resolve().parents[1] / "site" / "docs" / "src" / "releases"
PAGE = "_page.md"
SECTIONS = ("feature", "minor", "breaking")
_VERSION = re.compile(r"^(\d+)\.(\d+)\.(\d+)$")
# Matches semver.versionZ in x/ts, which the docs schema uses for desktopVersion.
_DESKTOP_VERSION = re.compile(
    r"[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?"
)
_KEY = re.compile(r"^([A-Za-z]+):\s*(.*)$")
_NOTE_KEYS = {"section", "topic"}
_PAGE_KEYS = {"title", "desktopVersion"}
_DIVIDER = "<Divider.Divider x />"
_HEAD = """import { Hero } from "@synnaxlabs/site-common/hero";
import { Video } from "@synnaxlabs/site-common/media/Media";
import { Divider } from "@synnaxlabs/lyra/divider";
import { mdxOverrides } from "@synnaxlabs/site-common/mdxOverrides";

export const components = mdxOverrides;"""


class InvalidNotes(Exception):
    """Raised when one or more note files are not valid. Each error names its file."""

    def __init__(self, errors: list[str]) -> None:
        super().__init__("\n".join(errors))
        self.errors = errors


@dataclass(frozen=True, kw_only=True)
class Note:
    path: Path
    section: str
    topic: str | None
    body: str


@dataclass(kw_only=True)
class Release:
    title: str | None = None
    desktop_version: str | None = None
    intro: str = ""
    notes: list[Note] = field(default_factory=list)
    files: list[Path] = field(default_factory=list)


def _split(text: str) -> tuple[dict[str, str], str]:
    """Returns the front matter and the body of a file. Raises ValueError."""
    lines = text.splitlines()
    if not lines or lines[0] != "---":
        raise ValueError("must start with a --- front matter line")
    try:
        end = lines.index("---", 1)
    except ValueError:
        raise ValueError("front matter has no closing --- line") from None
    meta: dict[str, str] = {}
    for line in lines[1:end]:
        if not line.strip():
            continue
        match = _KEY.match(line)
        if match is None:
            raise ValueError(f"front matter line is not key: value: {line!r}")
        key, value = match.group(1), match.group(2).strip()
        if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
            value = value[1:-1]
        if not value:
            raise ValueError(f"front matter key {key} has no value")
        if key in meta:
            raise ValueError(f"front matter key {key} appears twice")
        meta[key] = value
    return meta, "\n".join(lines[end + 1 :]).strip()


def _note(path: Path) -> Note:
    meta, body = _split(path.read_text(encoding="utf-8"))
    unknown = sorted(meta.keys() - _NOTE_KEYS)
    if unknown:
        raise ValueError(f"unknown front matter keys: {', '.join(unknown)}")
    section = meta.get("section")
    if section not in SECTIONS:
        raise ValueError(f"section must be one of {', '.join(SECTIONS)}")
    topic = meta.get("topic")
    if section == "breaking" and topic is None:
        raise ValueError("a breaking note needs a topic")
    if section != "breaking" and topic is not None:
        raise ValueError("only a breaking note takes a topic")
    if section == "feature":
        if not body.startswith("### ") or "\n" not in body:
            raise ValueError("a feature note starts with a ### heading and its text")
    elif not body.startswith("- "):
        raise ValueError(f"a {section} note is a list that starts with '- '")
    return Note(path=path, section=section, topic=topic, body=body)


def load(directory: Path) -> Release:
    """Reads the notes in directory, sorted by file name. A missing directory holds no
    notes, and hidden files are skipped. Raises InvalidNotes with every error it finds.
    """
    release = Release()
    if not directory.exists():
        return release
    errors: list[str] = []
    for path in sorted(directory.iterdir()):
        if path.name.startswith("."):
            continue
        try:
            if not path.is_file() or path.suffix != ".md":
                raise ValueError("is not a .md note file")
            if path.name == PAGE:
                meta, release.intro = _split(path.read_text(encoding="utf-8"))
                unknown = sorted(meta.keys() - _PAGE_KEYS)
                if unknown:
                    raise ValueError(f"unknown front matter keys: {', '.join(unknown)}")
                desktop_version = meta.get("desktopVersion")
                if desktop_version is not None and (
                    _DESKTOP_VERSION.fullmatch(desktop_version) is None
                ):
                    raise ValueError(
                        f"desktopVersion must be X.Y.Z, not {desktop_version!r}"
                    )
                release.title = meta.get("title")
                release.desktop_version = desktop_version
            elif path.name.startswith("_"):
                raise ValueError(f"only {PAGE} may start with an underscore")
            else:
                release.notes.append(_note(path))
            release.files.append(path)
        except ValueError as e:
            errors.append(f"{path}: {e}")
    topics: dict[str, str] = {}
    for note in release.notes:
        if note.topic is None:
            continue
        first = topics.setdefault(note.topic.casefold(), note.topic)
        if first != note.topic:
            errors.append(f"{note.path}: topic {note.topic!r} must be {first!r}")
    if errors:
        raise InvalidNotes(errors)
    return release


def _parse_version(version: str) -> tuple[str, str]:
    """Returns the X.Y train and the X-Y-Z file stem of a version. Only a minor release,
    X.Y.0, gets a page: a note for a patch goes in the published page of its minor.
    """
    match = _VERSION.match(version)
    if match is None:
        raise ValueError(f"version must be X.Y.Z, not {version!r}")
    major, minor, patch = match.groups()
    if patch != "0":
        raise ValueError(
            f"only a minor release gets a page, not {version}: put a patch note in "
            f"the published page of {major}.{minor}"
        )
    return f"{major}.{minor}", f"{major}-{minor}-{patch}"


def _quote(value: str) -> str:
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"') + '"'


def render(release: Release, version: str) -> str:
    """Returns the page of the release: the front matter, imports, opening text, then
    the features, the minor notes, and the breaking notes grouped by topic.
    """
    train, _ = _parse_version(version)
    breaking = [n for n in release.notes if n.section == "breaking"]
    meta = [
        "---",
        f"title: {_quote(release.title or f'Version {train} release notes')}",
        f"version: {_quote(version)}",
    ]
    if release.desktop_version is not None:
        meta.append(f"desktopVersion: {_quote(release.desktop_version)}")
    if breaking:
        meta.append("breakingChanges: true")
    meta.append("---")
    sections = [n.body for n in release.notes if n.section == "feature"]
    minor = [n.body for n in release.notes if n.section == "minor"]
    if minor:
        sections.append("### Minor improvements and bug fixes\n\n" + "\n".join(minor))
    if breaking:
        topics: dict[str, list[str]] = {}
        for note in breaking:
            assert note.topic is not None
            topics.setdefault(note.topic, []).append(note.body)
        groups = [
            f"#### {topic}\n\n" + "\n".join(topics[topic])
            for topic in sorted(topics, key=str.casefold)
        ]
        sections.append(f"### Breaking changes in {train}\n\n" + "\n\n".join(groups))
    parts = ["\n".join(meta), _HEAD]
    if release.intro:
        parts.append(release.intro)
    body = f"\n\n{_DIVIDER}\n\n".join(sections)
    if body:
        parts.append(f"{_DIVIDER}\n\n{body}" if release.intro else body)
    return "\n\n".join(parts) + "\n"


def join(directory: Path, version: str) -> Path:
    """Writes the page of the release next to directory, deletes the note files, and
    returns the path of the page. Raises FileExistsError when the page exists.
    """
    _, stem = _parse_version(version)
    release = load(directory)
    if not release.notes:
        raise ValueError(f"{directory} holds no notes")
    page = directory.parent / f"{stem}.mdx"
    if page.exists():
        raise FileExistsError(f"{page} already exists")
    page.write_text(render(release, version), encoding="utf-8")
    for path in release.files:
        path.unlink()
    for path in directory.iterdir():
        if path.name.startswith(".") and path.is_file():
            path.unlink()
    directory.rmdir()
    return page


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument(
        "--dir", type=Path, default=RELEASES / "next", help="the folder of the notes"
    )
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("check", help="validate each note")
    for name, text in (("preview", "print the page"), ("join", "write the page")):
        command = commands.add_parser(name, help=text)
        command.add_argument("--version", required=True, help="such as 0.63.0")
    args = parser.parse_args(argv)
    try:
        if args.command == "check":
            release = load(args.dir)
            print(f"{len(release.notes)} release notes are valid")
        elif args.command == "preview":
            sys.stdout.write(render(load(args.dir), args.version))
        else:
            print(f"wrote {join(args.dir, args.version)}")
    except InvalidNotes as e:
        for error in e.errors:
            print(f"::error::{error}", file=sys.stderr)
        return 1
    except (ValueError, FileExistsError) as e:
        print(f"::error::{e}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
