#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import zipfile
from collections.abc import Iterator
from pathlib import Path

import pytest

import synnax as sy
from freighter import UnaryClient
from synnax.exceptions import TooLargeError
from tests.git import commit, git, init, write
from tests.http_core import HTTPCore

UNIT = "projects/stand 3"
PROJECT = "7d3c5a0e-54a5-4c43-9a4e-6f7a0d2f1b11"
LOG = '{"type": "log", "version": 6, "name": "Events"}'
FILES = {
    "synnax.json": '{"format": 1}',
    f"{UNIT}/project.json": '{"type": "project", "version": 4, "name": "Stand 3"}',
    f"{UNIT}/logs/events.json": LOG,
}


class Core(HTTPCore):
    """Answers the calls of the client of trees."""

    @property
    def tree(self) -> sy.tree.Client:
        return sy.tree.Client(
            client=self.http,
            files=self.http,
            projects=sy.project.Client(client=self.http, files=self.http),
        )

    def reply_export(self, files: dict[str, str], *unnamed: dict[str, object]) -> None:
        """Answers an export with files and the links that they leave out."""
        body = {"files": files, "unnamed": unnamed}
        self.replies.append((200, json.dumps(body)))

    def reply_find(self, **fields: object) -> None:
        """Answers the find of a project with fields."""
        found = {"project": PROJECT, "candidates": [], **fields}
        self.replies.append((200, json.dumps(found)))

    def reply_plan(self) -> None:
        """Answers a plan or an apply with a plan that has no lines."""
        holders = {"entries": [], "kept": 0, "token": "", "records": []}
        plan = {"project": PROJECT, "lines": [], "holders": holders, "token": "5e"}
        self.replies.append((200, json.dumps(plan)))

    def reply_copy_plan(self, *lines: dict[str, object]) -> None:
        """Answers a plan of a copy with lines."""
        self.replies.append((200, json.dumps({"lines": lines, "token": "5e"})))

    def params(self) -> dict[str, object]:
        """The params that the last request uploaded."""
        with zipfile.ZipFile(io.BytesIO(self.sent[-1][1])) as archive:
            params = json.loads(archive.read("params.json"))
        assert isinstance(params, dict)
        return params

    @property
    def uploaded(self) -> set[str]:
        """The paths of the files that the last request uploaded."""
        with zipfile.ZipFile(io.BytesIO(self.sent[-1][1])) as archive:
            return set(archive.namelist())


@pytest.fixture
def core() -> Iterator[Core]:
    c = Core()
    yield c
    c.close()


@pytest.fixture
def root(tmp_path: Path) -> Path:
    """A committed tree with one project."""
    root = init(tmp_path / "rig")
    write(root, FILES)
    commit(root)
    return root


@pytest.mark.tree
def test_slow_core(core: Core, root: Path) -> None:
    """Should wait longer than the read timeout for an export, a plan, and an apply, and
    send each one once.
    """
    slow = core.slow()

    def tree(client: UnaryClient) -> sy.tree.Client:
        return sy.tree.Client(
            client=client,
            files=slow.no_read_timeout,
            projects=sy.project.Client(client=core.http, files=core.http),
        )

    core.reply_export(FILES)
    assert tree(slow.unary).export(root).not_written == []
    core.reply_find()
    core.reply_plan()
    core.reply_plan()
    # The find before a plan is no slow call, so it must not have the short limit here.
    patient = tree(core.http)
    patient.apply(patient.plan(root / UNIT))
    assert [path.removeprefix("/api/v1") for path, _ in core.sent] == [
        "/impact/tree/export",
        "/impact/unit/find",
        "/impact/unit/plan",
        "/impact/unit/apply",
    ]


def files_of(root: Path) -> set[str]:
    return {f.relative_to(root).as_posix() for f in root.rglob("*") if f.is_file()}


@pytest.mark.tree
class TestExport:
    def test_prune_other_folder(self, core: Core, tmp_path: Path) -> None:
        """Should refuse to prune a folder with records that is no root of a tree, and
        write nothing.
        """
        write(tmp_path, {"logs/events.json": LOG})
        with pytest.raises(sy.ValidationError, match=r"such as logs/events\.json"):
            core.tree.export(tmp_path, prune=True)
        assert core.sent == []
        assert files_of(tmp_path) == {"logs/events.json"}

    def test_text(self, core: Core, tmp_path: Path) -> None:
        """Should write the exact text of each file, in place of the old one."""
        text = '{"type": "log", "version": 6, "name": "Café"}\n'
        write(tmp_path, {"synnax.json": "{}", "logs/events.json": "old " * 100})
        core.reply_export({**FILES, "logs/events.json": text})
        core.tree.export(tmp_path)
        assert (tmp_path / "logs" / "events.json").read_bytes() == text.encode()

    def test_unnamed(self, core: Core, tmp_path: Path) -> None:
        """Should return each link that the files leave out."""
        link: dict[str, object] = {
            "path": f"{UNIT}/panels/operations.json",
            "record": {"type": "panel", "key": PROJECT},
            "field": "root.tabs.0.resource",
            "target": {"type": "range", "key": PROJECT},
        }
        core.reply_export(FILES, {**link, "name": "Fill 1"}, link)
        first, second = core.tree.export(tmp_path).unnamed
        assert (first.path, first.field) == (link["path"], link["field"])
        assert str(first.record) == f"panel:{PROJECT}"
        assert str(first.target) == f"range:{PROJECT}"
        assert (first.name, second.name) == ("Fill 1", None)

    @pytest.mark.parametrize("path", ["../events.json", "logs/../../events.json"])
    def test_outside_path(self, core: Core, tmp_path: Path, path: str) -> None:
        """Should refuse a file outside the tree, and write nothing."""
        core.reply_export({**FILES, path: LOG})
        with pytest.raises(sy.ValidationError, match="outside the tree"):
            core.tree.export(tmp_path / "rig")
        assert files_of(tmp_path) == set()

    def test_prune_new_folder(self, core: Core, tmp_path: Path) -> None:
        """Should export with prune to a folder with no records."""
        write(tmp_path, {"README.md": "# Rig"})
        core.reply_export(FILES)
        assert core.tree.export(tmp_path, prune=True).not_written == []
        assert files_of(tmp_path) == {"README.md", *FILES}

    def test_prune_tree_in_folder(self, core: Core, tmp_path: Path) -> None:
        """Should leave a tree in a folder of the root alone."""
        write(tmp_path, {"synnax.json": "{}", "logs/old.json": LOG})
        write(tmp_path / "bench", FILES)
        core.reply_export(FILES)
        assert core.tree.export(tmp_path, prune=True).not_written == ["logs/old.json"]
        assert files_of(tmp_path / "bench") == set(FILES)

    def test_prune_other_path_of_file(self, core: Core, tmp_path: Path) -> None:
        """Should keep a written file that the disk holds by another path, such as one
        in another letter case.
        """
        write(tmp_path, {"synnax.json": "{}", f"{UNIT}/logs/EVENTS.json": LOG})
        if not (tmp_path / UNIT / "logs" / "events.json").exists():
            (tmp_path / UNIT / "logs" / "EVENTS.json").unlink()
            (tmp_path / UNIT / "logs" / "EVENTS.json").symlink_to("events.json")
        core.reply_export(FILES)
        assert core.tree.export(tmp_path, prune=True).not_written == []
        assert (tmp_path / UNIT / "logs" / "events.json").read_text("utf-8") == LOG

    def test_prune_old_folder_of_project(self, core: Core, tmp_path: Path) -> None:
        """Should delete the folder that an exported project was applied from under its
        old name, and keep the folder of another project.
        """
        old = {
            "projects/stand 2/project.json": FILES[f"{UNIT}/project.json"].replace(
                "Stand 3", "Stand 2"
            ),
            "projects/stand 2/logs/events.json": LOG,
        }
        other = {
            "projects/stand 4/project.json": FILES[f"{UNIT}/project.json"].replace(
                "Stand 3", "Stand 4"
            ),
            "projects/stand 4/logs/events.json": LOG,
        }
        write(tmp_path, {"synnax.json": "{}", **old, **other})
        found = {"Stand 2": PROJECT, "Stand 4": None}

        core.reply_export(FILES)
        for file in tmp_path.glob("*/*/project.json"):
            core.reply_find(project=found[json.loads(file.read_bytes())["name"]])
        assert core.tree.export(
            tmp_path, projects=PROJECT, prune=True
        ).not_written == sorted(old)
        assert files_of(tmp_path) == {*FILES, *other}
        assert [path for path, _ in core.sent[1:]] == ["/impact/unit/find"] * 2


@pytest.mark.tree
class TestPlan:
    def test_files(self, core: Core, root: Path) -> None:
        """Should send the format of the tree with the files, and with those of the
        last apply.
        """
        first = git(root, "rev-parse", "HEAD")
        git(root, "mv", UNIT, "projects/stand 4")
        commit(root)
        core.reply_find(commit=first, commit_path=UNIT)
        core.reply_plan()
        core.tree.plan(root / "projects" / "stand 4")
        assert core.uploaded == {
            "params.json",
            "files/synnax.json",
            "files/projects/stand 4/project.json",
            "files/projects/stand 4/logs/events.json",
            *(f"base/{path}" for path in FILES),
        }

    def test_apply_again(self, core: Core, root: Path) -> None:
        """Should apply the plan that an apply returns."""
        core.reply_find()
        for _ in range(3):
            core.reply_plan()
        core.tree.apply(core.tree.apply(core.tree.plan(root / UNIT)))
        assert [path for path, _ in core.sent][1:] == [
            "/impact/unit/plan",
            "/impact/unit/apply",
            "/impact/unit/apply",
        ]

    @pytest.mark.parametrize(
        ("options", "fetch"),
        [([], "`git fetch`"), (["--depth=1"], "`git fetch --unshallow`")],
    )
    def test_missing_base(
        self, core: Core, root: Path, tmp_path: Path, options: list[str], fetch: str
    ) -> None:
        """Should say how to get the commit of the last apply that a checkout lacks."""
        write(root, {"README.md": "# Rig"})
        commit(root)
        git(tmp_path, "clone", *options, root.as_uri(), "clone")
        core.reply_find(commit="1" * 40, commit_path=UNIT)
        with pytest.raises(sy.tree.GitError, match=f"Get it with {fetch}"):
            core.tree.plan(tmp_path / "clone" / UNIT)

    def test_older_checkout(self, core: Core, root: Path) -> None:
        """Should warn when the last applied commit is not in the history."""
        first = git(root, "rev-parse", "HEAD")
        write(root, {f"{UNIT}/logs/alarms.json": LOG})
        applied = commit(root)
        git(root, "switch", "--detach", first)
        core.reply_find(commit=applied, commit_path=UNIT)
        core.reply_plan()
        (warning,) = core.tree.plan(root / UNIT).warnings
        assert f"{applied[:7]}, which is not in the history of {first[:7]}" in warning

    def test_ignored(self, core: Core, root: Path) -> None:
        """Should warn of a record that Git ignores, and of no other file."""
        write(root, {".gitignore": "tables/\n.cache/\nnode_modules/\n"})
        commit(root)
        core.reply_find()
        core.reply_plan()
        write(
            root / UNIT,
            {
                ".cache/a.json": LOG,
                "node_modules/zod/package.json": '{"type": "module", "version": "4"}',
            },
        )
        assert core.tree.plan(root / UNIT).warnings == []
        write(root / UNIT, {"tables/pumps/a.json": LOG})
        core.reply_find()
        core.reply_plan()
        (warning,) = core.tree.plan(root / UNIT).warnings
        assert warning.startswith(f"Git ignores {UNIT}/tables/, so")

    @pytest.mark.parametrize(
        ("text", "what"),
        [
            (None, r"no project\.json"),
            ("{", "not JSON with a name"),
            ("{}", "not JSON with a name"),
        ],
    )
    def test_project_file(
        self, core: Core, root: Path, text: str | None, what: str
    ) -> None:
        """Should refuse a project whose file is missing or holds no name."""
        file = root / UNIT / "project.json"
        file.unlink()
        if text is not None:
            file.write_text(text, encoding="utf-8")
        commit(root)
        with pytest.raises(sy.ValidationError, match=f"^At the commit .*{what}"):
            core.tree.plan(root / UNIT)

    def test_too_large(self, core: Core, root: Path) -> None:
        """Should say that the files of the unit are too large."""
        core.reply_find()
        core.replies.append((413, ""))
        with pytest.raises(TooLargeError, match="refused the unit as too large"):
            core.tree.plan(root / UNIT)


class TestCopy:
    PLC = f"{UNIT}/devices/plc.json"

    @pytest.fixture
    def archive(self, tmp_path: Path) -> Path:
        """An export of a project. The fake Core does not read it."""
        path = tmp_path / "Stand 3.zip"
        path.write_bytes(b"archive")
        return path

    def test_plan_and_apply(self, core: Core, archive: Path) -> None:
        """Should apply the archive with the picks and the token of the plan."""
        pick = sy.tree.CopyPick(path=self.PLC, choice="apply", file="{}")
        core.reply_copy_plan()
        plan = core.tree.plan_copy(archive, picks=[pick], rename_if_taken=True)
        assert plan.lines == []
        params = {
            "filename": "Stand 3.zip",
            "rename_if_taken": True,
            "picks": [{"path": self.PLC, "choice": "apply", "file": "{}"}],
        }
        assert core.params() == params
        core.replies.append(
            (200, json.dumps({"project": {"key": PROJECT, "name": "Stand 3 (1)"}}))
        )
        assert core.tree.apply_copy(plan).name == "Stand 3 (1)"
        assert core.params() == {**params, "token": "5e"}
        assert core.uploaded == {"params.json", "import.zip"}
        assert [path for path, _ in core.sent] == [
            "/impact/copy/plan",
            "/impact/copy/apply",
        ]

    def test_two_picks(self, core: Core, archive: Path) -> None:
        """Should refuse two picks for one path before it sends the archive."""
        pick = sy.tree.CopyPick(path=self.PLC, choice="keep")
        with pytest.raises(sy.ValidationError, match=f"two picks .* {self.PLC}"):
            core.tree.plan_copy(archive, picks=[pick, pick])
        assert core.sent == []

    def test_too_large(self, core: Core, archive: Path) -> None:
        """Should say that the archive is too large."""
        core.replies.append((413, ""))
        with pytest.raises(TooLargeError, match="refused the file as too large"):
            core.tree.plan_copy(archive)
