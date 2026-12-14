#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import subprocess
import sys
from pathlib import Path

import pytest

from agent import fleet
from agent.fleet import Fleet

SCRIPT = Path(__file__).resolve().parents[1] / "agent" / "fleet.py"


@pytest.fixture
def root(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    monkeypatch.setenv("SYNNAX_AGENT_CACHE", str(tmp_path))
    return tmp_path


class TestFleet:
    """Tests for the state a session keeps outside /tmp."""

    def test_a_missing_fleet_is_empty(self, root: Path) -> None:
        f = Fleet("s1").read()
        assert f == {"name": "s1", "prs": [], "agents": [], "decisions": []}

    def test_it_adds_and_removes_prs_without_duplicates(self, root: Path) -> None:
        f = Fleet("s1", clock=lambda: 0)
        f.add_prs([3, 1])
        f.add_prs([1, 2])
        f.remove_prs([3])
        state = json.loads((root / "fleet" / "s1.json").read_text())
        assert state["prs"] == [1, 2]
        assert state["updated_at"] == "1970-01-01T00:00:00Z"

    def test_it_replaces_an_agent_with_the_same_id(self, root: Path) -> None:
        f = Fleet("s1")
        f.add_agent("a1", "fix CI", worktree="/w", branch="b")
        f.add_agent("a1", "fix CI again", worktree=None, branch=None)
        f.add_agent("a2", "docs", worktree=None, branch=None)
        f.remove_agent("a2")
        [agent] = f.read()["agents"]
        assert agent["task"] == "fix CI again"

    def test_it_numbers_and_resolves_decisions(self, root: Path) -> None:
        f = Fleet("s1")
        assert f.add_decision("Ship it?") == 1
        assert f.add_decision("Rename it?") == 2
        f.resolve_decision(1, "yes")
        decisions = f.read()["decisions"]
        assert decisions[0]["note"] == "yes"
        assert decisions[0]["resolved_at"] is not None
        assert decisions[1]["resolved_at"] is None

    def test_resolving_an_unknown_decision_raises(self, root: Path) -> None:
        with pytest.raises(KeyError):
            Fleet("s1").resolve_decision(9, None)

    def test_a_pr_number_below_1_is_refused(self, root: Path) -> None:
        with pytest.raises(ValueError, match="1 or more"):
            Fleet("s1").add_prs([0, -5])
        assert Fleet("s1").read()["prs"] == []

    def test_a_name_that_could_leave_the_folder_is_refused(self, root: Path) -> None:
        with pytest.raises(ValueError, match="bad fleet name"):
            Fleet("../x")

    def test_fleets_lists_every_fleet_by_name(self, root: Path) -> None:
        Fleet("b").add_prs([2])
        Fleet("a").add_prs([1])
        assert [f["name"] for f in fleet.fleets()] == ["a", "b"]

    def test_render_shows_open_decisions_and_the_watch_command(
        self, root: Path
    ) -> None:
        f = Fleet("s1")
        f.add_prs([7])
        f.add_agent("a1", "fix CI", worktree="/w", branch="b")
        f.resolve_decision(f.add_decision("Old?"), None)
        f.add_decision("Ship it?")
        text = fleet.render(f.read())
        assert "PRs: #7" in text
        assert "- a1: fix CI (b) in /w" in text
        assert "- 2: Ship it?" in text
        assert "Old?" not in text
        assert f"tail -n 0 -F {root / 'events' / 's1.jsonl'}" in text


class TestMain:
    """Tests for the command line."""

    def test_it_runs_as_a_script(self, root: Path) -> None:
        def run(*args: str) -> str:
            return subprocess.run(
                [sys.executable, str(SCRIPT), *args],
                check=True,
                capture_output=True,
                text=True,
            ).stdout

        run("s1", "add-pr", "5", "4")
        assert run("s1", "decision", "add", "Ship it?") == "1\n"
        assert "PRs: #4 #5" in run("s1", "show")
        assert "s1: 2 PRs, 0 agents" in run("list")

    def test_each_command_changes_the_fleet(
        self, root: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        fleet.main(["s1", "add-pr", "1", "2"])
        fleet.main(["s1", "remove-pr", "1"])
        fleet.main(["s1", "add-agent", "a1", "--task", "t", "--branch", "b"])
        fleet.main(["s1", "add-agent", "a2", "--task", "t"])
        fleet.main(["s1", "remove-agent", "a2"])
        fleet.main(["s1", "decision", "add", "Q?"])
        fleet.main(["s1", "decision", "resolve", "1", "--note", "n"])
        capsys.readouterr()
        fleet.main(["s1", "show", "--json"])
        state = json.loads(capsys.readouterr().out)
        assert state["prs"] == [2]
        assert [a["id"] for a in state["agents"]] == ["a1"]
        assert state["decisions"][0]["note"] == "n"

    def test_resolving_an_unknown_decision_fails(self, root: Path) -> None:
        assert fleet.main(["s1", "decision", "resolve", "3"]) == 1

    def test_add_pr_refuses_a_number_below_1(self, root: Path) -> None:
        with pytest.raises(SystemExit):
            fleet.main(["s1", "add-pr", "--", "-5"])
        assert Fleet("s1").read()["prs"] == []

    def test_a_bad_name_fails(self, root: Path) -> None:
        with pytest.raises(SystemExit):
            fleet.main(["../x", "show"])
