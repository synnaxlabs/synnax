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
from collections.abc import Callable, Iterator
from pathlib import Path
from types import SimpleNamespace

import pytest

import synnax as sy
from synnax.cli import tree
from synnax.cli.synnax import synnax
from tests.cli.scripted import Scripted
from tests.git import commit, init, write
from tests.http_core import HTTPCore

UNIT = "projects/stand 3"
PROJECT = "7d3c5a0e-54a5-4c43-9a4e-6f7a0d2f1b11"
OVERVIEW = "schematic:0b9f6a52-7c58-4b0a-8d5e-2f1f5c0f9a77"
COOLDOWN = "task:281479271677953"
MODULE = "5c1f0a7e-2b0d-4f5a-9d43-0c8b6e1a2f31"
SPARE = "9e2d4b6c-7f18-4c3e-8a55-3d1f0b9c7a42"


def line(path: object = "logs/events.json", **fields: object) -> dict[str, object]:
    """Returns a line of a plan as the Core sends it, with fields set."""
    return {
        "path": path,
        "type": "log",
        "change": "update",
        "side": "files",
        "choice": "apply",
        "running": False,
        "shortened": 0,
        **fields,
    }


class Core(HTTPCore):
    """Answers the sy command, whose files are at root."""

    def __init__(self, root: Path) -> None:
        super().__init__()
        self.root = root

    def reply(self, body: object, status: int = 200) -> None:
        self.replies.append((status, json.dumps(body)))

    def reply_plan(
        self, *lines: dict[str, object], holders: tuple[object, ...] = ()
    ) -> None:
        """Answers the find and the plan of the project Stand 3, and the name of the
        project.
        """
        self.reply({"project": PROJECT, "candidates": []})
        self.reply(self.plan(*lines, holders=holders))
        self.reply({"projects": [{"key": PROJECT, "name": "Stand 3"}]})

    def plan(
        self, *lines: dict[str, object], holders: tuple[object, ...] = ()
    ) -> dict[str, object]:
        """Returns a plan of the project Stand 3."""
        return {
            "project": PROJECT,
            "lines": lines,
            "holders": {"entries": holders, "kept": 0, "token": "", "records": []},
            "token": "5e",
        }

    def params(self, path: str) -> dict[str, object]:
        """Returns the params of the one request to path."""
        (body,) = (body for at, body in self.sent if at == path)
        with zipfile.ZipFile(io.BytesIO(body)) as archive:
            params: dict[str, object] = json.loads(archive.read("params.json"))
        return params


@pytest.fixture
def core(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> Iterator[Core]:
    root = init(tmp_path / "rig")
    write(
        root,
        {
            "synnax.json": '{"format": 1}',
            f"{UNIT}/project.json": '{"name": "Stand 3"}',
        },
    )
    commit(root)
    c = Core(root)
    projects = sy.project.Client(client=c.http, files=c.http)
    client = SimpleNamespace(
        projects=projects,
        racks=sy.rack.Client(client=c.http),
        resources=sy.resource.Client(c.http),
        tree=sy.tree.Client(client=c.http, files=c.http, projects=projects),
        close=lambda: None,
    )
    monkeypatch.setattr(tree, "Synnax", lambda: client)
    yield c
    c.close()


type Command = Callable[..., tuple[object, str, str]]


@pytest.fixture
def command(core: Core, monkeypatch: pytest.MonkeyPatch) -> Command:
    """Runs a sy command on the project, and returns its exit code, output, and
    errors.
    """

    def run(name: str, *options: str, unit: str = UNIT) -> tuple[object, str, str]:
        scripted = Scripted()
        monkeypatch.setattr(tree, "Prompt", lambda: scripted.prompt)
        code: object = 0
        try:
            synnax([name, str(core.root / unit), *options])
        except SystemExit as e:
            code = e.code
        return code, scripted.out.getvalue(), scripted.err.getvalue()

    return run


@pytest.mark.cli
@pytest.mark.tree
class TestTreeOutput:
    @pytest.mark.parametrize(
        ("fields", "expected"),
        [
            ({"change": "update"}, "  update  logs/events.json\n"),
            (
                {"change": "rename", "from": "logs/old.json"},
                "  rename  logs/events.json  from logs/old.json\n",
            ),
            (
                {"side": "core", "choice": "keep"},
                "  keep    logs/events.json  changed only in the Core. To take the "
                "file: --take PATH\n",
            ),
            (
                {"change": "create", "side": "both", "choice": "keep"},
                "  keep    logs/events.json  the Core no longer has it. To make it "
                "again: --take PATH\n",
            ),
            (
                {"change": "create", "side": "core", "choice": "keep"},
                "  keep    logs/events.json  the Core no longer has it. To make it "
                "again: --take PATH\n",
            ),
            (
                {"change": "create", "side": "both"},
                "  create  logs/events.json  the Core does not have it now. To leave "
                "it out: --keep PATH\n",
            ),
            (
                {"change": "delete", "side": "both"},
                "  delete  logs/events.json  CONFLICT: also changed in the Core. To "
                "leave it: --keep PATH\n",
            ),
            (
                {"type": "task", "running": True},
                "  update  logs/events.json  changed, not deployed: the task runs with "
                "its old config\n",
            ),
            (
                {"type": "task", "change": "delete", "running": True},
                "  delete  logs/events.json  it runs now, and the apply stops it "
                "first\n",
            ),
            (
                {"type": "channel", "change": "delete", "choice": None},
                "  pick    logs/events.json  it holds recorded data, which a delete "
                "drops. To delete it: --take PATH. To leave it: --keep PATH\n",
            ),
            (
                {"type": "retention_rule", "shortened": 1, "choice": None},
                "  pick    logs/events.json  the Core would keep the recorded data of "
                "1 channel for less time. To do it: --take PATH. To leave it: --keep "
                "PATH\n",
            ),
            (
                {
                    "type": "retention_rule",
                    "change": "delete",
                    "shortened": 2,
                    "choice": None,
                },
                "  pick    logs/events.json  the Core would keep the recorded data of "
                "2 channels for less time. To do it: --take PATH. To leave it: --keep "
                "PATH\n",
            ),
            (
                {
                    "type": "group",
                    "change": "rename",
                    "from": "channels/site",
                    "shortened": 2,
                    "choice": None,
                },
                "  pick    logs/events.json  from channels/site; the Core would keep "
                "the recorded data of 2 channels for less time. To do it: --take "
                "PATH\n",
            ),
            (
                {"type": "retention_rule", "shortened": 2},
                "  update  logs/events.json  the Core would keep the recorded data of "
                "2 channels for less time\n",
            ),
            (
                {"change": "create", "fits": ["logs/a.json", "logs/b.json"]},
                "  create  logs/events.json  new, or a new name of logs/a.json or "
                "logs/b.json. To pair them: --rename OLD NEW\n",
            ),
        ],
    )
    def test_line(
        self, core: Core, command: Command, fields: dict[str, object], expected: str
    ) -> None:
        """Should print what the apply does with a line, and what to know of it."""
        core.reply_plan(line(**fields))
        code, out, err = command("plan")
        assert (code, err) == (3, "")
        assert out.endswith(f' onto "Stand 3" (never applied)\n{expected}')

    @pytest.mark.parametrize("change", ["update", "rename"])
    def test_conflict(self, core: Core, command: Command, change: str) -> None:
        """Should print both versions of a record that changed on both sides."""
        core.reply_plan(line(change=change, side="both", before="a\n", after="b\n"))
        _, out, _ = command("plan")
        assert out.endswith("      @@ -1 +1 @@\n      -a\n      +b\n")

    def test_racks(self, core: Core, command: Command) -> None:
        """Should print the racks of a new record, by key where a name repeats, and
        take a rack by name or by key.
        """
        core.reply({"racks": [{"key": 1, "name": "Rig"}]})
        core.reply_plan(line(change="create", racks=[1, 2, 3], choice=None))
        racks = [
            {"key": 1, "name": "Rig"},
            {"key": 2, "name": "Bench"},
            {"key": 3, "name": "Bench"},
        ]
        core.reply({"racks": racks})
        options = ["--rack", "arc/a.json", "Rig", "--rack", "arc/b.json", "3"]
        code, out, _ = command("plan", *options)
        assert code == 3
        assert (
            "  pick    logs/events.json  needs a rack: --rack PATH RACK, with "
            '"Rig" or 2 ("Bench") or 3 ("Bench")\n'
        ) in out
        assert core.params("/impact/unit/plan")["picks"] == [
            {"path": "arc/a.json", "rack": 1},
            {"path": "arc/b.json", "rack": 3},
        ]

    def test_devices(self, core: Core, command: Command) -> None:
        """Should print the devices that the file of a found one can be, the records
        that wait for it, and take a device by name or by ID.
        """
        ids = [{"type": "ni_device", "key": key} for key in (MODULE, SPARE)]
        found = [
            {"id": ids[0], "name": "Mod 1"},
            {"id": ids[1], "name": "Mod 10"},
        ]
        core.reply({"resources": found})
        core.reply_plan(
            line(
                "devices/mod 1.json",
                type="ni_device",
                change="create",
                choice=None,
                devices=ids,
            ),
            line(
                "tasks/read.json",
                type="task",
                change="create",
                choice="keep",
                waits_for=["devices/mod 1.json"],
            ),
        )
        core.reply({"resources": found})
        options = ["--device", "devices/a.json", "Mod 1"]
        options += ["--device", "devices/b.json", f"ni_device:{SPARE}"]
        code, out, err = command("plan", *options)
        assert (code, err) == (3, "")
        assert (
            "  pick    devices/mod 1.json  needs a device that a scan found: --device "
            f'PATH DEVICE, with "Mod 1" (ni_device:{MODULE}) or "Mod 10" '
            f"(ni_device:{SPARE}). To leave it out: --keep PATH\n"
            "  keep    tasks/read.json     uses the device of devices/mod 1.json, "
            "which the apply leaves out\n"
        ) in out
        assert core.params("/impact/unit/plan")["picks"] == [
            {"path": "devices/a.json", "device": ids[0]},
            {"path": "devices/b.json", "device": ids[1]},
        ]

    def test_no_devices(self, core: Core, command: Command) -> None:
        """Should say when no scan found a device that the file can be."""
        core.reply_plan(
            line("devices/a.json", type="ni_device", change="create", choice=None),
            line("devices/b.json", type="ni_device", change="create", choice="keep"),
        )
        _, out, _ = command("plan")
        assert (
            "  pick    devices/a.json  no scan found a device that it can be. To leave "
            "it out: --keep PATH\n"
            "  keep    devices/b.json  no scan found a device that it can be\n"
        ) in out

    @pytest.mark.parametrize(
        ("names", "message"),
        [
            (["Mod 10"], 'No scan found a device with the name "Mod 1".\n'),
            (
                ["Mod 1", "Mod 1"],
                'More than one device has the name "Mod 1". Give the ID of one: '
                f"ni_device:{MODULE} or ni_device:{SPARE}\n",
            ),
        ],
    )
    def test_wrong_device(
        self, core: Core, command: Command, names: list[str], message: str
    ) -> None:
        """Should refuse a name that does not name one device."""
        found = [
            {"id": {"type": "ni_device", "key": key}, "name": name}
            for name, key in zip(names, (MODULE, SPARE), strict=False)
        ]
        core.reply({"resources": found})
        assert command("plan", "--device", "devices/a.json", "Mod 1") == (
            1,
            "",
            message,
        )

    def test_unmatched(self, core: Core, command: Command) -> None:
        """Should name each secret and certificate that the Core does not have."""
        link = {"field": "auth.password", "type": "secret", "name": "API password"}
        core.reply_plan(line("devices/api.json", change="create", unmatched=[link]))
        _, out, _ = command("plan")
        assert (
            'the Core has no secret "API password", so the apply does not set '
            "auth.password. Once the Core has it: --take PATH" in out
        )

    def test_holders(self, core: Core, command: Command) -> None:
        """Should name each record that holds a deleted one, and take the pick for
        it.
        """
        entries = (
            {
                "record": {"type": "schematic", "key": OVERVIEW.partition(":")[2]},
                "effect": "restrict",
                "choices": ["cancel", "delete"],
                "default": "cancel",
            },
            {
                "record": {"type": "task", "key": COOLDOWN.partition(":")[2]},
                "effect": "detach",
            },
        )
        core.reply_plan(line(change="delete", record=None), holders=entries)
        overview = {"id": entries[0]["record"], "name": "Overview"}
        core.reply({"resources": [overview]})
        code, out, err = command("plan", "--holder", OVERVIEW, "delete")
        assert (code, err) == (3, "")
        assert out.endswith(
            "  The deletes also touch these records:\n"
            f'    restrict  "Overview"  {OVERVIEW}  To change it: --holder ID EFFECT, '
            "with cancel or delete\n"
            f'    detach  ""  {COOLDOWN}\n'
        )
        picks = core.params("/impact/unit/plan")["holder_picks"]
        assert picks == {OVERVIEW: "delete"}

    def test_kept_links(self, core: Core, command: Command) -> None:
        """Should print how many records keep a link to a deleted one."""
        plan = core.plan(line(change="delete"))
        core.reply({"project": PROJECT, "candidates": []})
        core.reply(
            {
                **plan,
                "holders": {"entries": [], "kept": 4, "token": "", "records": []},
            }
        )
        core.reply({"projects": [{"key": PROJECT, "name": "Stand 3"}]})
        _, out, _ = command("plan")
        assert out.endswith(
            "  Records that keep a link to a deleted one, which then shows nothing: 4\n"
        )

    @pytest.mark.parametrize(
        ("record", "effect"),
        [(OVERVIEW, "explode"), ("sheet:1", "delete"), ("Overview", "delete")],
    )
    def test_wrong_holder(
        self, core: Core, command: Command, record: str, effect: str
    ) -> None:
        """Should refuse a pick for a holder that is not an ID and an effect."""
        assert command("plan", "--holder", record, effect) == (
            1,
            "",
            f"--holder {record} {effect} is no pick. Give an ID and an effect that "
            "the plan prints.\n",
        )
        assert core.sent == []

    def test_unsure_from_script(self, core: Core, command: Command) -> None:
        """Should apply nothing with --yes when a new file can be a new name of a
        record.
        """
        core.reply_plan(
            line("logs/old.json", change="delete"),
            line("logs/new.json", change="create", fits=["logs/old.json"]),
        )
        code, _, err = command("apply", "--yes")
        assert code == 1
        assert err.endswith("  logs/new.json, or a new name of logs/old.json\n")
        assert "/impact/unit/apply" not in [path for path, _ in core.sent]

    def test_recorded_from_script(self, core: Core, command: Command) -> None:
        """Should apply nothing while a delete of recorded data needs a pick."""
        core.reply_plan(line(type="channel", change="delete", choice=None))
        code, _, err = command("apply", "--yes")
        assert code == 1
        assert err == "Pick for each line that needs it, then apply again.\n"

    def test_sure_from_script(self, core: Core, command: Command) -> None:
        """Should apply a new file that --take names, with --yes."""
        lines = [line("logs/new.json", change="create", fits=["logs/old.json"])]
        core.reply_plan(*lines)
        core.reply(core.plan(*lines))
        code, out, err = command("apply", "--yes", "--take", "logs/new.json")
        assert (code, err) == (0, "")
        assert "Applied the commit " in out
        assert core.params("/impact/unit/apply")["token"] == "5e"

    def test_changed_plan(self, core: Core, command: Command) -> None:
        """Should say that nothing was applied when the Core changed since the plan."""
        core.reply_plan(line())
        data = json.dumps(core.plan()["holders"])
        core.reply({"type": sy.impact.PlanChangedError.TYPE, "data": data}, status=409)
        code, _, err = command("apply", "--yes")
        assert (code, err) == (
            1,
            "The Core changed since the plan, so nothing was applied. Run the command "
            "again to see the new plan.\n",
        )

    def test_unnamed(self, core: Core, command: Command) -> None:
        """Should warn about each link that the files of an export leave out."""
        link = {
            "path": f"{UNIT}/panels/operations.json",
            "record": {"type": "panel", "key": PROJECT},
            "field": "root.tabs.0.resource",
            "target": {"type": "range", "key": PROJECT},
        }
        files = {"synnax.json": '{"format": 1}'}
        core.reply({"files": files, "unnamed": [{**link, "name": "Fill 1"}, link]})
        code, out, err = command("export", unit="")
        assert (code, out) == (0, f"Wrote the records to {core.root}.\n")
        at = f"  {UNIT}/panels/operations.json  root.tabs.0.resource  range "
        assert f'{at}"Fill 1"\n' in err
        assert f"{at}a record that you cannot read, or that is gone\n" in err

    def test_global(self, core: Core, command: Command) -> None:
        """Should say that a plan of the root leaves the projects out."""
        core.reply({"candidates": []})
        core.reply({**core.plan(), "project": None})
        code, out, _ = command("plan", unit="")
        assert code == 0
        assert out.endswith(
            "  The Core matches the files.\n"
            f"  Each project applies alone: sy apply {core.root}/projects/PROJECT\n"
        )

    def test_unknown_project(self, core: Core, command: Command) -> None:
        """Should tell a project that the Core does not have from one that it cannot
        tell.
        """
        core.reply({"candidates": []})
        code, _, err = command("plan")
        assert code == 1
        assert err.startswith("The Core has no project that projects/stand 3 belongs")
        core.reply({"candidates": [PROJECT]})
        core.reply({"projects": [{"key": PROJECT, "name": "Stand 4"}]})
        _, _, err = command("plan")
        assert err.startswith("The Core cannot tell which project projects/stand 3")
        assert '\n  --project "Stand 4"\n' in err
