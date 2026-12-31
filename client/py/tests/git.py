#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path


def git(at: Path, *args: str) -> str:
    """Runs git in the folder at and returns what it prints."""
    who = ["-c", "user.name=Ada", "-c", "user.email=ada@example.com"]
    return subprocess.run(
        ["git", *who, *args], cwd=at, check=True, capture_output=True, text=True
    ).stdout.strip()


def init(at: Path) -> Path:
    """Makes an empty repository at the folder at and returns its path."""
    at.mkdir(parents=True)
    git(at, "init", "--initial-branch=main")
    return at.resolve()


def write(root: Path, files: dict[str, str]) -> None:
    """Writes the text of files, by their paths from root."""
    for path, content in files.items():
        file = root / path
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(content, encoding="utf-8", newline="")


def commit(root: Path) -> str:
    """Commits every change in the repository of root and returns the hash."""
    git(root, "add", "--all")
    git(root, "commit", "--message", "Change the tree")
    return git(root, "rev-parse", "HEAD")
