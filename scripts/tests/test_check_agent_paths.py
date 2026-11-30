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

from check_agent_paths import check

FOLDER = "." + "claude"


def _repo(root: Path, files: dict[str, str]) -> None:
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    for name, text in files.items():
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)
    subprocess.run(["git", "add", "-A"], cwd=root, check=True)


class TestCheck:
    def test_should_report_each_claude_path(self, tmp_path: Path) -> None:
        _repo(
            tmp_path,
            {
                "a.md": "Read `" + "CLAUDE" + ".md`.\nfine\n",
                "b.py": f'SKILLS = "{FOLDER}/skills"\n',
                "c/d.md": "See `docs/" + "claude/testing.md`.\n",
            },
        )
        assert [m.split(":")[:2] for m in check(root=tmp_path)] == [
            ["a.md", "1"],
            ["b.py", "1"],
            ["c/d.md", "1"],
        ]

    def test_should_allow_gitignore_and_agent_paths(self, tmp_path: Path) -> None:
        _repo(
            tmp_path,
            {
                ".gitignore": f"{FOLDER}/*\n!{FOLDER}/skills\n",
                "a.md": "Read `AGENTS.md`, `docs/agents/`, and `.agents/skills/`.\n",
                "b.py": "from claude import x\n",
            },
        )
        assert check(root=tmp_path) == []

    def test_should_skip_untracked_files(self, tmp_path: Path) -> None:
        _repo(tmp_path, {})
        (tmp_path / "a.md").write_text("CLAUDE" + ".md\n")
        assert check(root=tmp_path) == []
