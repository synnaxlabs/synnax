#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from pathlib import Path

import pytest

import synnax as sy
from synnax import schematic
from synnax.cli import tree
from synnax.cli.synnax import synnax
from synnax.exceptions import ConfigurationError
from synnax.schematic import symbol
from tests.cli.scripted import Scripted
from tests.conftest import HOST, PASSWORD, PORT, USERNAME
from tests.git import commit, git
from tests.rig import Rig
from x import spatial
from x.strings import random_name


@pytest.fixture
def rig(client: sy.Synnax, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Rig:
    """A project whose files are in Git, with a saved login for the sy command."""

    def saved() -> sy.Synnax:
        return sy.Synnax(
            host=HOST, port=PORT, username=USERNAME, password=PASSWORD, insecure=True
        )

    monkeypatch.setattr(tree, "Synnax", saved)
    return Rig.create(client, tmp_path / "rig")


def sy_command(
    monkeypatch: pytest.MonkeyPatch, *argv: object, answers: tuple[str, ...] = ()
) -> tuple[object, str, str]:
    """Runs the sy command with argv, and returns its exit code, output, and errors."""
    scripted = Scripted(*answers)
    monkeypatch.setattr(tree, "Prompt", lambda: scripted.prompt)
    code: object = 0
    try:
        synnax([str(arg) for arg in argv])
    except SystemExit as e:
        code = e.code
    return code, scripted.out.getvalue(), scripted.err.getvalue()


@pytest.mark.cli
@pytest.mark.tree
class TestTree:
    def test_export(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should keep and list a file that it did not write, and delete it with
        --prune."""
        argv = ["export", rig.root, "--project", rig.project.name]
        code, out, _ = sy_command(monkeypatch, *argv)
        assert (code, out) == (0, f"Wrote the records to {rig.root}.\n")
        rig.client.logs.delete(rig.log.key)
        file = f"projects/{rig.folder.name}/logs/events.json"
        code, out, _ = sy_command(monkeypatch, *argv)
        assert code == 0
        kept = "Kept these files, which the export did not write:"
        assert f"{kept}\n  {file}\n" in out
        assert (rig.root / file).is_file()
        code, out, _ = sy_command(monkeypatch, *argv, "--prune")
        assert code == 0
        assert f"  {file}\n" in out
        assert not (rig.root / file).exists()

    def test_schema(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should write the schema of the files to a file in a new folder."""
        file = rig.root / ".vscode" / "synnax.schema.json"
        assert sy_command(monkeypatch, "schema", file) == (
            0,
            f"Wrote the schema to {file}.\n",
            "",
        )
        assert file.read_text(encoding="utf-8") == rig.client.tree.schema()

    def test_export_unknown_project(
        self, rig: Rig, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        """Should fail for a project that does not exist."""
        code, _, err = sy_command(
            monkeypatch, "export", rig.root, "--project", "No such stand"
        )
        assert code == 1
        assert "No such stand" in err

    def test_plan(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should exit with 0 for no change, and with 3 for a change."""
        code, out, _ = sy_command(monkeypatch, "plan", rig.folder)
        assert code == 0
        assert "(never applied)" in out
        assert "The Core matches the files." in out
        rig.apply()
        rig.edit("events.json", timestamp_precision=1)
        code, out, _ = sy_command(monkeypatch, "plan", rig.folder)
        assert code == 3
        assert "  update  logs/events.json\n" in out
        assert "timestamp_precision" not in out
        code, out, _ = sy_command(monkeypatch, "plan", rig.folder, "--diff")
        assert code == 3
        assert '      +  "timestamp_precision": 1' in out
        assert rig.timestamp_precision == 3

    def test_apply(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should ask before it applies a plan."""
        rig.edit("events.json", timestamp_precision=1)
        argv = ["apply", rig.folder, "--take", "logs/events.json"]
        code, out, _ = sy_command(monkeypatch, *argv, answers=("n",))
        assert code == 1
        assert out.endswith("Applied nothing.\n")
        assert rig.timestamp_precision == 3
        code, out, _ = sy_command(monkeypatch, *argv, answers=("y",))
        assert code == 0
        assert out.endswith(
            f"Applied the commit {git(rig.root, 'rev-parse', 'HEAD')[:7]}.\n"
        )
        assert rig.timestamp_precision == 1

    def test_apply_from_script(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should need --yes when nobody can answer."""
        rig.edit("events.json", timestamp_precision=1)
        code, _, err = sy_command(monkeypatch, "apply", rig.folder)
        assert (code, err) == (1, "No answer. To apply from a script, give --yes.\n")
        assert rig.timestamp_precision == 3
        code, _, _ = sy_command(monkeypatch, "apply", rig.folder, "--yes")
        assert code == 0
        assert rig.timestamp_precision == 1

    def test_conflict(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should show the edit in the Core that the file overwrites, and keep it when
        asked.
        """
        rig.apply()
        rig.edit_in_core(timestamp_precision=2)
        rig.edit("events.json", timestamp_precision=1)
        code, out, _ = sy_command(monkeypatch, "plan", rig.folder)
        assert code == 3
        assert "CONFLICT" in out
        assert '-  "timestamp_precision": 2' in out
        code, out, _ = sy_command(
            monkeypatch, "apply", rig.folder, "--yes", "--keep", "logs/events.json"
        )
        assert code == 0
        assert "  keep    logs/events.json" in out
        assert rig.timestamp_precision == 2

    def test_take_and_keep(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should refuse to take and keep one path."""
        path = "logs/events.json"
        code, _, err = sy_command(
            monkeypatch, "plan", rig.folder, "--take", path, "--keep", path
        )
        assert (code, err) == (1, f"--take and --keep both name {path}\n")

    def test_rename(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should name the records that a new file can be, and take the pick."""
        rig.client.logs.create(sy.Log(name="Alarms", project=rig.project.key))
        rig.client.tree.export(rig.root, projects=[rig.project.key])
        commit(rig.root)
        rig.apply()
        (rig.folder / "logs" / "alarms.json").unlink()
        git(rig.folder, "mv", "logs/events.json", "logs/notes.json")
        rig.edit("notes.json", name="Notes")
        code, out, _ = sy_command(monkeypatch, "plan", rig.folder)
        assert code == 3
        assert "logs/events.json" in out
        code, _, _ = sy_command(
            monkeypatch,
            *["apply", rig.folder, "--yes"],
            *["--rename", "logs/events.json", "logs/notes.json"],
        )
        assert code == 0
        assert rig.client.logs.retrieve(key=rig.log.key).name == "Notes"

    def test_holder(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should name the schematic that draws a deleted symbol, and take the pick for
        it.
        """
        symbols = rig.client.groups.create(
            "Valves",
            parent=sy.project.resource_id(rig.project.key),
            scope="schematic_symbol",
        )
        valve = rig.client.schematics.symbols.create(
            symbol.Symbol(
                name="Ball valve",
                data=symbol.Spec(drawing=symbol.SVGDrawing(markup="<svg></svg>")),
                group=symbols.key,
            )
        )
        rig.client.tree.export(rig.root, projects=[rig.project.key])
        commit(rig.root)
        rig.apply()
        view = rig.client.schematics.create(
            sy.Schematic(
                project=rig.project.key,
                name="Overview",
                nodes=[
                    schematic.Node(
                        key="valve",
                        position=spatial.XY(x=0, y=0),
                        config=schematic.SymbolNodeConfig(
                            spec=symbol.CustomRef(key=valve.key)
                        ),
                    )
                ],
            )
        )
        (rig.folder / "symbols" / "valves" / "ball valve.json").unlink()
        commit(rig.root)
        record = str(schematic.resource_id(view.key))
        code, out, _ = sy_command(monkeypatch, "plan", rig.folder)
        assert code == 3
        assert f'    restrict  "Overview"  {record}  To change it: --holder ID' in out
        argv = ["apply", rig.folder, "--yes", "--holder", record, "delete"]
        code, _, err = sy_command(monkeypatch, *argv)
        assert (code, err) == (0, "")
        with pytest.raises(sy.NotFoundError):
            rig.client.schematics.retrieve(key=view.key)

    def test_unknown_project(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should name the options when the Core cannot tell the project."""
        rig.apply()
        name = f"Stand {random_name()}"
        folder = rig.folder.with_name(name.lower())
        git(rig.root, "mv", str(rig.folder), str(folder))
        project = json.loads((folder / "project.json").read_text(encoding="utf-8"))
        (folder / "project.json").write_text(
            json.dumps({**project, "name": name}), encoding="utf-8"
        )
        commit(rig.root)
        code, _, err = sy_command(monkeypatch, "plan", folder)
        assert code == 1
        assert f'\n  --project "{rig.project.name}"\n' in err
        assert err.endswith("\n  --new-project\n")
        code, _, _ = sy_command(
            monkeypatch, "apply", folder, "--yes", "--project", rig.project.name
        )
        assert code == 0
        assert rig.client.projects.retrieve(key=rig.project.key).name == name

    def test_not_a_unit(self, rig: Rig, monkeypatch: pytest.MonkeyPatch) -> None:
        """Should say why a folder is no unit of a tree."""
        code, _, err = sy_command(monkeypatch, "plan", rig.folder / "logs")
        assert code == 1
        assert "is not the root of a tree" in err

    def test_no_login(self, monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
        """Should print why there is no client."""

        def fail() -> sy.Synnax:
            raise ConfigurationError("No Core is saved.")

        monkeypatch.setattr(tree, "Synnax", fail)
        assert sy_command(monkeypatch, "plan", tmp_path) == (
            1,
            "",
            "No Core is saved.\n",
        )
