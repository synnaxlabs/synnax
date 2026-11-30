#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reports tracked files that name a Claude-specific file or folder.

Agent rules live in `AGENTS.md`, `docs/agents/`, and `.agents/skills/`, which every
agent reads. Only `.gitignore` may name the Claude folder, to keep its skills link.

    python3 scripts/check_agent_paths.py
"""

import argparse
import subprocess
import sys
from pathlib import Path

# Brackets keep this file from matching its own pattern.
PATTERN = r"CLAUDE[.]md|[.]claude[/]|docs[/]claude"


def check(*, root: Path) -> list[str]:
    """Returns each `path:line:text` match in the tracked files under root."""
    result = subprocess.run(
        ["git", "grep", "-n", "-I", "-E", PATTERN, "--", ".", ":(exclude).gitignore"],
        cwd=root,
        capture_output=True,
        text=True,
    )
    if result.returncode > 1:
        raise RuntimeError(result.stderr)
    return result.stdout.splitlines()


def main() -> int:
    argparse.ArgumentParser(description=__doc__.splitlines()[0]).parse_args()
    matches = check(root=Path())
    for m in matches:
        print(m)
    if matches:
        print("Name AGENTS.md, docs/agents/, or .agents/skills/ instead.")
    return 1 if matches else 0


if __name__ == "__main__":
    sys.exit(main())
