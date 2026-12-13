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

import classify
import pick_surfaces
from pick_surfaces import SURFACES, pick

ROOT = Path(__file__).resolve().parents[3]
ALL = [e["surface"] for e in SURFACES]


def git(path: Path, *args: str) -> str:
    return subprocess.run(
        ["git", *args], cwd=path, check=True, capture_output=True, text=True
    ).stdout.strip()


def commit(path: Path, *files: str) -> str:
    for name in files:
        (path / name).parent.mkdir(parents=True, exist_ok=True)
        (path / name).write_text(f"{name} {git(path, 'rev-list', '--count', '--all')}")
        git(path, "add", name)
    git(path, "commit", "-q", "--allow-empty", "-m", "change")
    return git(path, "rev-parse", "HEAD")


@pytest.fixture
def repo(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Path:
    """A repository with one root commit, as the working directory."""
    git(tmp_path, "init", "-q", "-b", "main")
    git(tmp_path, "config", "user.email", "ci@synnaxlabs.com")
    git(tmp_path, "config", "user.name", "ci")
    commit(tmp_path, "README.md")
    monkeypatch.chdir(tmp_path)
    return tmp_path


def names(entries: list[dict[str, object]]) -> list[object]:
    return [e["surface"] for e in entries]


class TestPick:
    """Tests for the surfaces that a pull request's changes select."""

    def test_should_pick_no_surface_when_no_input_changed(self, repo: Path) -> None:
        base = git(repo, "rev-parse", "HEAD")
        head = commit(repo, "docs/page.md")
        assert pick(base, head) == ([], ALL)

    def test_should_pick_each_surface_whose_input_changed(self, repo: Path) -> None:
        base = git(repo, "rev-parse", "HEAD")
        head = commit(repo, "core/cmd/main.go")
        touched, same = pick(base, head)
        assert names(touched) == ["core", "core-windows"]
        assert same == [s for s in ALL if s not in ("core", "core-windows")]

    def test_should_pick_every_surface_when_the_report_script_changed(
        self, repo: Path
    ) -> None:
        base = git(repo, "rev-parse", "HEAD")
        head = commit(repo, ".github/scripts/surface.sh")
        assert pick(base, head) == (SURFACES, [])

    def test_should_pick_a_surface_whose_input_was_removed(self, repo: Path) -> None:
        commit(repo, "driver/main.cpp")
        base = git(repo, "rev-parse", "HEAD")
        git(repo, "rm", "-q", "driver/main.cpp")
        head = commit(repo)
        assert names(pick(base, head)[0]) == ["driver"]

    def test_should_fail_on_an_unknown_commit(self, repo: Path) -> None:
        head = git(repo, "rev-parse", "HEAD")
        with pytest.raises(subprocess.CalledProcessError):
            pick("0" * 40, head)


class TestMain:
    """Tests for the outputs that the compare jobs read."""

    def test_should_write_the_matrix_and_the_other_surfaces(
        self, repo: Path, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        base = git(repo, "rev-parse", "HEAD")
        head = commit(repo, "client/cpp/client.h")
        output = tmp_path / "output"
        monkeypatch.setenv("GITHUB_OUTPUT", str(output))
        monkeypatch.setattr(sys, "argv", ["pick_surfaces.py", base, head])
        pick_surfaces.main()
        lines = dict(line.split("=", 1) for line in output.read_text().splitlines())
        assert names(json.loads(lines["matrix"])) == ["driver", "client-cpp"]
        assert lines["same"].split() == [
            s for s in ALL if s not in ("driver", "client-cpp")
        ]


class TestSurfaces:
    """Tests that the surface list agrees with the classifier and the repository."""

    def test_should_title_each_compare_job_as_its_surface(self) -> None:
        """The classifier finds a compare job by its title, so the lists must agree."""
        assert {e["surface"]: e["title"] for e in SURFACES} == classify.SURFACES

    def test_should_watch_every_local_module_a_compared_module_builds(self) -> None:
        """A surface that watches a whole Go module also watches each module that the
        module replaces."""
        for entry in SURFACES:
            if "go" not in entry:
                continue
            module = Path(entry["go"]).parent
            paths = set(entry["paths"])
            if str(module) not in paths:
                continue
            mod = (ROOT / entry["go"]).read_text()
            local = {
                str(
                    ((ROOT / module) / line.split("=>")[1].strip())
                    .resolve()
                    .relative_to(ROOT)
                )
                for line in mod.splitlines()
                if "=> ../" in line
            }
            assert local <= paths, f"{entry['surface']}: {sorted(local - paths)}"
