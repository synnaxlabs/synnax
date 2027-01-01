#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import subprocess
import sys
from contextlib import ExitStack
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import override

import synnax as sy
from framework.hardware_case import HardwareCase
from synnax import panel
from x import net, random_name


def _files(root: Path) -> dict[str, bytes]:
    """Returns the content of each file of the tree at root, by its path."""
    return {
        p.relative_to(root).as_posix(): p.read_bytes()
        for p in root.rglob("*")
        if p.is_file() and ".git" not in p.relative_to(root).parts
    }


def _edit(file: Path, old: str, new: str) -> None:
    """Replaces old, which file holds once."""
    text = file.read_text(encoding="utf-8")
    assert text.count(old) == 1, f"{file} should hold {old!r} once, got:\n{text}"
    file.write_text(text.replace(old, new), encoding="utf-8", newline="")


def _indented_lines(text: str) -> list[str]:
    """Returns the indented lines of text, with one space between their columns."""
    lines = text.splitlines()
    return [" ".join(line.split()) for line in lines if line.startswith("  ")]


class ConfigAsCode(HardwareCase):
    """Moves a project from the Core to files and back, with the sy command and Git, as
    a person does.
    """

    @override
    def setup(self) -> None:
        self.cleanup = ExitStack()
        client = self.client
        # A project cannot use the path of a global channel, which other tests make. The
        # paths of a tree are in lower case.
        suffix = random_name().lower()
        # The sy command takes no password from the environment.
        self.api_key, key = client.auth.api_keys.create(f"Config as code {suffix}")
        self.cleanup.callback(client.auth.api_keys.delete, key.key)
        # No Driver has this rack, so nothing connects to the server.
        rack = self.create_test_rack(f"Rack {suffix}")
        self.server = client.modbus.servers.create(
            sy.modbus.server.Server(
                rack=rack.key,
                name=f"PLC {suffix}",
                connection=sy.modbus.server.TCPConnection(
                    address=net.Address(host="127.0.0.1", port=502)
                ),
            )
        )
        self.track_test_modbus_servers([self.server.key])
        now = sy.Timestamp.now()
        self.fill = client.ranges.create(
            name=f"Fill {suffix}",
            time_range=sy.TimeRange(now, now + sy.TimeSpan.SECOND),
        )
        self.cleanup.callback(client.ranges.delete, self.fill.key)
        project = client.projects.create(name=f"Stand {suffix}")
        self.cleanup.callback(client.projects.delete, project.key)
        self.project = project

        self.feed = f"feed_{suffix}"
        feed = client.groups.create(
            self.feed, scope="channel", parent=sy.project.resource_id(project.key)
        )
        pressure = client.channels.create(
            name="pressure", data_type=sy.DataType.FLOAT32, group=feed.key
        )
        self.spare = client.channels.create(
            name=f"spare_{suffix}", data_type=sy.DataType.FLOAT32, project=project.key
        )
        self.task = client.tasks.create(
            name="DAQ read",
            type=sy.modbus.ReadTask.TYPE,
            rack=rack.key,
            project=project.key,
            config=sy.modbus.ReadConfig(
                device=self.server.key,
                sample_rate=sy.Rate(10),
                stream_rate=sy.Rate(5),
                channels=[sy.modbus.InputRegisterReadChannel(channel=pressure.key)],
            ),
        )
        self.events = client.logs.create(
            sy.Log(
                name="Events",
                project=project.key,
                channels=[sy.log.ChannelEntry(channel=pressure.key)],
            )
        )
        tab = panel.ResourceTab(resource=self.fill.resource_id)
        self.panel = client.panels.create(
            sy.Panel(
                name="Operations",
                project=project.key,
                root=panel.LeafNode(tabs=[tab]),
            )
        )

        self.temp = Path(self.cleanup.enter_context(TemporaryDirectory()))
        self.root = self.temp / "tree"
        self.unit = f"projects/{project.name.lower()}"
        self.folder = self.root / self.unit
        super().setup()

    @override
    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            self.cleanup.close()

    @override
    def run(self) -> None:
        self._export_to_git()
        self._apply_with_no_change()
        self._apply_changes()
        self._export_again()
        self._refuse_missing_channel()

    def _export_to_git(self) -> None:
        self.log("Exporting the project")
        done = self._export(self.root)
        want = {
            "synnax.json",
            f"{self.unit}/project.json",
            f"{self.unit}/channels/channels.json",
            f"{self.unit}/channels/{self.feed}/channels.json",
            f"{self.unit}/logs/events.json",
            f"{self.unit}/panels/operations.json",
            f"{self.unit}/tasks/daq read.json",
        }
        got = set(_files(self.root))
        assert got == want, f"The export should write {want}, got {got}"
        left_out = _indented_lines(done.stderr)
        # A tree has no ranges, so no file can name one.
        fill = (
            f"{self.unit}/panels/operations.json root.tabs.0.resource range "
            f'"{self.fill.name}"'
        )
        assert left_out == [fill], (
            f"The export should list only {fill!r} as left out, got {left_out}"
        )
        self._git("init", "--quiet")
        self._commit()

    def _apply_with_no_change(self) -> None:
        self.log("Applying the files that the Core just wrote")
        self._expect_plan([])
        self._sy("apply", self.folder, "--yes")

    def _apply_changes(self) -> None:
        self.log("Applying a new channel name and a new sample rate")
        before = self._task_config()
        assert before.device == self.server.key, f"The apply lost the server: {before}"
        name = f"new_{self.spare.name}"
        channels = "channels/channels.json"
        _edit(self.folder / channels, f'"{self.spare.name}"', f'"{name}"')
        _edit(self._task_file, '"sample_rate": 10,', '"sample_rate": 20,')
        self._commit()
        self._expect_plan(
            [
                f"rename {channels}#{name} from {channels}#{self.spare.name}",
                "update tasks/daq read.json",
            ]
        )
        self._sy("apply", self.folder, "--yes")

        got = self.client.channels.retrieve(self.spare.key).name
        assert got == name, f"The channel should have the name {name}, got {got}"
        want = before.model_copy(update={"sample_rate": sy.Rate(20)})
        config = self._task_config()
        assert config == want, f"The config should be {want}, got {config}"
        root = self.client.panels.retrieve(key=self.panel.key).root
        assert root == self.panel.root, f"The apply should keep the tab, got {root}"
        self._expect_plan([])

    def _export_again(self) -> None:
        self.log("Exporting two more times")
        want = _files(self.root)
        for name in ("first", "second"):
            self._export(self.temp / name)
            got = _files(self.temp / name)
            wrong = [p for p in want | got if want.get(p) != got.get(p)]
            assert wrong == [], f"The {name} export differs from the commit in {wrong}"

    def _refuse_missing_channel(self) -> None:
        self.log("Applying a task that names a missing channel")
        before = self._task_config()
        missing = f"{self.feed}.missing"
        _edit(self._task_file, f'"{self.feed}.pressure"', f'"{missing}"')
        # A good change in the same commit.
        precision = self.events.timestamp_precision
        _edit(
            self.folder / "logs" / "events.json",
            f'"timestamp_precision": {precision},',
            f'"timestamp_precision": {precision + 1},',
        )
        self._commit()
        refusal = self._sy("apply", self.folder, "--yes", code=1).stderr
        want = (
            f"{self.unit}/tasks/daq read.json: channels.0.channel: "
            f'no channel is at "{missing}"'
        )
        assert want in refusal, f"The refusal should hold {want!r}, got:\n{refusal}"
        config = self._task_config()
        assert config == before, f"The config should stay {before}, got {config}"
        got = self.client.logs.retrieve(key=self.events.key).timestamp_precision
        assert got == precision, f"The log should stay as it was, got {got}"

    @property
    def _task_file(self) -> Path:
        return self.folder / "tasks" / "daq read.json"

    def _task_config(self) -> sy.modbus.ReadConfig:
        """Returns the config of the task in the Core."""
        return sy.modbus.ReadConfig.model_validate(
            self.client.tasks.retrieve(self.task.key).config
        )

    def _export(self, root: Path) -> subprocess.CompletedProcess[str]:
        return self._sy("export", root, "--project", self.project.name)

    def _expect_plan(self, want: list[str]) -> None:
        """Fails unless sy plan shows the lines want and no other."""
        out = self._sy("plan", self.folder, code=3 if want else 0).stdout
        got = _indented_lines(out)
        want = want or ["The Core matches the files."]
        assert got == want, f"The plan should hold {want}, got:\n{out}"

    def _sy(self, *args: str | Path, code: int = 0) -> subprocess.CompletedProcess[str]:
        """Runs the sy command, and fails unless it exits with code."""
        conn = self.synnax_connection
        env = {
            **os.environ,
            "SYNNAX_CLIENT_HOST": conn.server_address,
            "SYNNAX_CLIENT_PORT": str(conn.port),
            "SYNNAX_CLIENT_API_KEY": self.api_key,
            "SYNNAX_CLIENT_INSECURE": "false" if conn.secure else "true",
            "SYNNAX_CLIENT_CA_CERT": conn.ca_cert or "",
        }
        # The parent can hold the CA of another Core under the old name.
        env.pop("SYNNAX_CA_CERT", None)
        done = subprocess.run(
            [sys.executable, "-m", "synnax", *args],
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            timeout=60,
        )
        shown = f"sy {' '.join(map(str, args))}\n{done.stdout}{done.stderr}"
        self.log(shown)
        assert done.returncode == code, (
            f"The command should exit with {code}, not {done.returncode}: {shown}"
        )
        return done

    def _git(self, *args: str) -> None:
        config = ["user.name=Ada", "user.email=ada@example.com", "commit.gpgsign=false"]
        options = [part for entry in config for part in ("-c", entry)]
        done = subprocess.run(
            ["git", *options, *args], cwd=self.root, capture_output=True, text=True
        )
        assert done.returncode == 0, f"git {args[0]} failed: {done.stderr}"

    def _commit(self) -> None:
        self._git("add", "--all")
        self._git("commit", "--quiet", "--message", "Change the project")
