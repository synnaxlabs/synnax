#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
import json
import os
import shutil
from pathlib import Path
from uuid import uuid4

import pytest

import synnax as sy
from synnax.exceptions import TooLargeError
from tests.git import commit, git, write
from tests.rig import Rig
from x.strings import random_name


@pytest.fixture
def rig(client: sy.Synnax, tmp_path: Path) -> Rig:
    return Rig.create(client, tmp_path / "rig")


@pytest.mark.tree
class TestSchema:
    def test_schema(self, client: sy.Synnax) -> None:
        """Should return one JSON Schema that knows the types of the files."""
        text = client.tree.schema()
        schema = json.loads(text)
        assert schema["$schema"] == "https://json-schema.org/draft/2020-12/schema"
        assert {"log", "modbus_read", "project"} <= set(
            schema["properties"]["type"]["enum"]
        )
        assert text.endswith("}\n")


@pytest.mark.tree
class TestExport:
    def test_one_project(self, rig: Rig) -> None:
        """Should write the files of only the project that the call names."""
        files = {
            f.relative_to(rig.root).as_posix()
            for f in rig.root.rglob("*")
            if f.is_file() and ".git" not in f.parts
        }
        folder = f"projects/{rig.folder.name}"
        assert files == {
            "synnax.json",
            f"{folder}/project.json",
            f"{folder}/logs/events.json",
        }
        log = json.loads((rig.folder / "logs" / "events.json").read_bytes())
        assert (log["type"], log["name"]) == ("log", "Events")

    def test_by_key(self, rig: Rig, tmp_path: Path) -> None:
        """Should write the same files for a project by its key."""
        root = tmp_path / "other"
        rig.client.tree.export(root, projects=[rig.project.key])
        file = f"projects/{rig.folder.name}/logs/events.json"
        assert (root / file).read_bytes() == (rig.root / file).read_bytes()

    def test_global(self, client: sy.Synnax, rig: Rig, tmp_path: Path) -> None:
        """Should write the records in no project, and no project."""
        name = f"color {random_name()}"
        client.colors.create(name=name, light="#ff0000")
        root = tmp_path / "global"
        client.tree.export(root, global_=True)
        assert (root / "synnax.json").is_file()
        assert name in (root / "colors" / "colors.json").read_text(encoding="utf-8")
        assert not (root / "projects").exists()

    def test_every_unit(self, rig: Rig, tmp_path: Path) -> None:
        """Should write every record when the call names no unit."""
        root = tmp_path / "all"
        rig.client.tree.export(root)
        assert (root / "projects" / rig.folder.name / "project.json").is_file()
        assert (root / "colors" / "colors.json").is_file()

    def test_unknown_project(self, client: sy.Synnax, tmp_path: Path) -> None:
        """Should refuse a project that does not exist, and write nothing."""
        with pytest.raises(sy.NotFoundError):
            client.tree.export(tmp_path / "rig", projects="No such stand")
        with pytest.raises(sy.NotFoundError):
            client.tree.export(tmp_path / "rig", projects=uuid4())
        assert not (tmp_path / "rig").exists()

    def test_files_without_record(self, rig: Rig) -> None:
        """Should list each file with no record, and delete it only when asked."""
        folder = f"projects/{rig.folder.name}"
        rig.client.logs.delete(rig.log.key)
        write(
            rig.root,
            {
                "logs/old.json": '{"type": "log", "version": 1}',
                "projects/other/logs/old.json": '{"type": "log", "version": 1}',
                f"{folder}/arc/pumps/old.json": '{"type": "arc", "version": 1}',
                f"{folder}/arc/pumps/old.arc": "",
                f"{folder}/README.md": "# Stand 3",
                f"{folder}/package.json": '{"version": "1.0.0"}',
            },
        )
        gone = [
            f"{folder}/arc/pumps/old.arc",
            f"{folder}/arc/pumps/old.json",
            f"{folder}/logs/events.json",
        ]
        key = rig.project.key
        assert rig.client.tree.export(rig.root, projects=key).not_written == gone
        assert all((rig.root / path).is_file() for path in gone)
        assert (
            rig.client.tree.export(rig.root, projects=key, prune=True).not_written
            == gone
        )
        assert sorted(f.name for f in rig.folder.iterdir()) == [
            "README.md",
            "package.json",
            "project.json",
        ]
        assert (rig.root / "logs" / "old.json").is_file()
        assert (rig.root / "projects" / "other" / "logs" / "old.json").is_file()

    def test_renamed_project(self, rig: Rig) -> None:
        """Should delete the old folder of a project with a new name, and then plan the
        new one.
        """
        rig.apply()
        key, old = rig.project.key, rig.folder.name
        rig.project.name = f"Stand {random_name()}"
        rig.client.projects.rename(key, rig.project.name)
        assert rig.client.tree.export(
            rig.root, projects=key, prune=True
        ).not_written == [
            f"projects/{old}/logs/events.json",
            f"projects/{old}/project.json",
        ]
        commit(rig.root)
        plan = rig.client.tree.plan(rig.folder)
        assert (plan.project, plan.lines) == (key, [])


@pytest.mark.tree
class TestPlan:
    def test_no_change(self, rig: Rig) -> None:
        """Should have no line when the files match the Core, and keep the commit."""
        plan = rig.client.tree.plan(rig.folder)
        assert (plan.project, plan.base_commit) == (rig.project.key, None)
        assert (plan.lines, plan.warnings) == ([], [])
        assert rig.client.tree.apply(plan).commit == git(rig.root, "rev-parse", "HEAD")
        assert rig.client.tree.plan(rig.folder).base_commit == plan.commit

    def test_update(self, rig: Rig) -> None:
        """Should write what changed in a file since the last apply."""
        rig.apply()
        rig.edit("events.json", timestamp_precision=3)
        plan = rig.client.tree.plan(rig.folder)
        line = plan.lines[0]
        assert (line.path, line.change, line.side, line.choice) == (
            "logs/events.json",
            "update",
            "files",
            "apply",
        )
        assert rig.timestamp_precision == 0
        assert rig.client.tree.apply(plan).lines == plan.lines
        assert rig.timestamp_precision == 3

    def test_rename(self, rig: Rig) -> None:
        """Should rename the record of a file with a new name."""
        rig.apply()
        rig.edit("events.json", name="Alarms")
        assert [line.change for line in rig.apply().lines] == ["rename"]
        assert rig.client.logs.retrieve(key=rig.log.key).name == "Alarms"

    def test_moved_file(self, rig: Rig) -> None:
        """Should rename the record of a file at a new path only with a pick."""
        rig.apply()
        git(rig.folder, "mv", "logs/events.json", "logs/alarms.json")
        rig.edit("alarms.json", name="Alarms")
        plan = rig.client.tree.plan(rig.folder)
        assert [(line.path, line.change) for line in plan.lines] == [
            ("logs/alarms.json", "create"),
            ("logs/events.json", "delete"),
        ]
        pair = sy.tree.Pick(path="logs/alarms.json", from_="logs/events.json")
        plan = rig.client.tree.plan(rig.folder, picks=[pair])
        rig.client.tree.apply(plan)
        assert [(line.path, line.from_) for line in plan.lines] == [
            ("logs/alarms.json", "logs/events.json")
        ]
        assert rig.client.logs.retrieve(key=rig.log.key).name == "Alarms"

    def test_delete(self, rig: Rig) -> None:
        """Should delete the record of a file that is gone since the last apply."""
        rig.apply()
        (rig.folder / "logs" / "events.json").unlink()
        commit(rig.root)
        assert [line.change for line in rig.apply().lines] == ["delete"]
        with pytest.raises(sy.NotFoundError):
            rig.client.logs.retrieve(key=rig.log.key)

    def test_conflict(self, rig: Rig) -> None:
        """Should take the file of a record that changed on both sides, unless a pick
        keeps the Core.
        """
        rig.apply()
        rig.edit_in_core(timestamp_precision=2)
        rig.edit("events.json", timestamp_precision=3)
        assert [
            (line.side, line.choice) for line in rig.client.tree.plan(rig.folder).lines
        ] == [("both", "apply")]
        keep = sy.tree.Pick(path="logs/events.json", choice="keep")
        plan = rig.client.tree.plan(rig.folder, picks=[keep])
        assert [line.choice for line in plan.lines] == ["keep"]
        rig.client.tree.apply(plan)
        assert rig.timestamp_precision == 2

    def test_no_base(self, rig: Rig) -> None:
        """Should show each difference as a conflict, and delete nothing."""
        rig.apply()
        rig.client.logs.create(sy.Log(name="Alarms", project=rig.project.key))
        rig.edit("events.json", timestamp_precision=3)
        plan = rig.client.tree.plan(rig.folder, no_base=True)
        assert plan.base_commit is None
        assert [(line.path, line.side) for line in plan.lines] == [
            ("logs/events.json", "both")
        ]

    def test_changed_plan(self, rig: Rig) -> None:
        """Should refuse to apply a plan that is no longer the same."""
        rig.apply()
        rig.edit("events.json", timestamp_precision=3)
        plan = rig.client.tree.plan(rig.folder)
        rig.edit_in_core(timestamp_precision=2)
        with pytest.raises(sy.impact.PlanChangedError):
            rig.client.tree.apply(plan)
        assert rig.timestamp_precision == 2

    def test_new_project(self, rig: Rig) -> None:
        """Should make a project for a folder that the Core does not know, only when
        asked.
        """
        name = f"Stand {random_name()}"
        folder = rig.root / "projects" / name.lower()
        shutil.copytree(rig.folder, folder)
        (folder / "project.json").write_text(
            (folder / "project.json")
            .read_text(encoding="utf-8")
            .replace(rig.project.name, name),
            encoding="utf-8",
        )
        commit(rig.root)
        with pytest.raises(sy.tree.UnknownProjectError):
            rig.client.tree.plan(folder)
        plan = rig.client.tree.plan(folder, new_project=True)
        assert plan.project is None
        rig.client.tree.apply(plan)
        made = rig.client.projects.retrieve(name=name)
        assert rig.client.tree.plan(folder).project == made.key

    def test_moved_project(self, rig: Rig) -> None:
        """Should offer the project whose folder left the tree, and take a pick."""
        rig.apply()
        name = f"Stand {random_name()}"
        folder = rig.folder.with_name(name.lower())
        git(rig.root, "mv", str(rig.folder), str(folder))
        write(
            folder,
            {
                "project.json": (folder / "project.json")
                .read_text(encoding="utf-8")
                .replace(rig.project.name, name)
            },
        )
        commit(rig.root)
        with pytest.raises(sy.tree.UnknownProjectError) as exc:
            rig.client.tree.plan(folder)
        assert rig.project.key in [p.key for p in exc.value.candidates]
        rig.client.tree.apply(rig.client.tree.plan(folder, project=rig.project.key))
        assert rig.client.projects.retrieve(key=rig.project.key).name == name

    def test_global(self, rig: Rig, tmp_path: Path) -> None:
        """Should apply the records in no project from the root of the tree."""
        client, name = rig.client, f"Alarms {random_name()}"
        text = (rig.folder / "logs" / "events.json").read_text(encoding="utf-8")
        body = json.dumps({**json.loads(text), "name": name})
        write(rig.root, {f"logs/{name.lower()}.json": body})
        commit(rig.root)
        plan = client.tree.plan(rig.root, no_base=True)
        assert [(line.path, line.change) for line in plan.lines] == [
            (f"logs/{name.lower()}.json", "create")
        ]
        client.tree.apply(plan)
        client.tree.export(tmp_path / "again", global_=True)
        assert (tmp_path / "again" / "logs" / f"{name.lower()}.json").is_file()

    def test_uncommitted(self, rig: Rig) -> None:
        """Should refuse files with changes that are in no commit."""
        write(rig.folder, {"logs/events.json": "{}"})
        with pytest.raises(sy.tree.GitError, match=r"logs/events\.json"):
            rig.client.tree.plan(rig.folder)

    def test_missing_base(self, rig: Rig, tmp_path: Path) -> None:
        """Should name the commit of the last apply when the checkout lacks it."""
        rig.apply()
        applied = git(rig.root, "rev-parse", "HEAD")
        rig.edit("events.json", timestamp_precision=3)
        git(tmp_path, "clone", "--depth=1", rig.root.as_uri(), "shallow")
        folder = tmp_path / "shallow" / "projects" / rig.folder.name
        with pytest.raises(sy.tree.GitError, match=f"{applied}.*--unshallow"):
            rig.client.tree.plan(folder)
        assert len(rig.client.tree.plan(folder, no_base=True).lines) == 1

    def test_no_project_file(self, rig: Rig) -> None:
        """Should refuse the folder of a project with no project.json."""
        (rig.folder / "project.json").unlink()
        commit(rig.root)
        with pytest.raises(sy.ValidationError, match=r"has no project\.json"):
            rig.client.tree.plan(rig.folder)

    def test_project_of_global(self, rig: Rig) -> None:
        """Should refuse a project for the records in no project."""
        with pytest.raises(sy.ValidationError, match="in no project"):
            rig.client.tree.plan(rig.root, project=rig.project.key)

    def test_duplicate_pick(self, rig: Rig) -> None:
        """Should refuse two picks for one path."""
        pick = sy.tree.Pick(path="logs/events.json", choice="keep")
        with pytest.raises(sy.ValidationError, match="two picks for the path logs/"):
            rig.client.tree.plan(rig.folder, picks=[pick, pick])

    def test_invalid_file(self, rig: Rig) -> None:
        """Should name the file that the Core cannot read."""
        rig.edit("events.json", timestamp_precision="many")
        with pytest.raises(sy.ValidationError, match=r"logs/events\.json"):
            rig.client.tree.plan(rig.folder)

    def test_too_large(self, rig: Rig) -> None:
        """Should refuse files that are too large for one request."""
        noise = base64.b64encode(os.urandom(6 << 20)).decode()
        rig.edit("events.json", noise=noise)
        with pytest.raises(TooLargeError):
            rig.client.tree.plan(rig.folder)

    def test_unpublished(self, rig: Rig, tmp_path: Path) -> None:
        """Should warn of a commit that the default branch of the remote lacks."""
        git(tmp_path, "clone", str(rig.root), "clone")
        folder = tmp_path / "clone" / "projects" / rig.folder.name
        assert rig.client.tree.plan(folder).warnings == []
        write(folder, {"logs/events.json": "{}"})
        git(tmp_path / "clone", "checkout", "--", ".")
        write(tmp_path / "clone", {"README.md": "# Rig"})
        commit(tmp_path / "clone")
        warnings = rig.client.tree.plan(folder).warnings
        assert len(warnings) == 1
        assert "not on the default branch" in warnings[0]
