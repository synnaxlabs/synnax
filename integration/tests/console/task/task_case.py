#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import TypeVar, Unpack

from playwright.sync_api import expect
from pydantic import JsonValue

import synnax as sy
from console.case import ConsoleCase
from console.task_page import TaskPage
from framework.test_case import Config
from tests.driver.simulator_case import SimulatorCase
from tests.driver.task import (
    assert_sample_rate,
    collect_samples,
    delete_channels,
    send_and_verify_commands,
)
from x import random_name

PageT = TypeVar("PageT", bound=TaskPage)
REJECTED_VARIANTS: tuple[sy.status.Variant, ...] = ("error", "warning")
# Every variant but loading, which the status shows while Start checks the config.
SETTLED_VARIANTS: tuple[sy.status.Variant, ...] = (
    "success",
    "info",
    "warning",
    "error",
    "disabled",
)


def _keys_in(value: JsonValue) -> set[int]:
    """Collect every integer nested in a device property subtree."""
    if isinstance(value, bool):
        return set()
    if isinstance(value, int):
        return {value}
    if isinstance(value, dict):
        return set().union(*(_keys_in(v) for v in value.values()))
    if isinstance(value, list):
        return set().union(*(_keys_in(v) for v in value))
    return set()


class ConsoleTaskCase(SimulatorCase, ConsoleCase):
    """ConsoleCase against a simulated device. Tracks the tasks a test creates
    through the Console and deletes them, plus the channels deploy created, in
    teardown. The steps and assertions shared by the protocol cases take the page
    they act on."""

    STREAM_RATE: sy.Rate = 10 * sy.Rate.HZ
    TASK_DURATION: sy.TimeSpan = 1 * sy.TimeSpan.SECOND
    task_names: list[str]

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self.task_names = []

    def teardown(self) -> None:
        try:
            with self._try_to("delete tasks and their channels"):
                self._delete_tasks_and_channels()
        finally:
            super().teardown()

    def create_page(self, page_class: type[PageT], *, prefix: str) -> PageT:
        """Create a task page with a unique name and track it for teardown."""
        name = f"{prefix} {random_name()}"
        self.task_names.append(name)
        return self.console.pages.create(page_class, name)

    def retrieve_task(self, name: str) -> sy.Task:
        """Retrieve a task created through the Console by its exact name."""
        tasks = [t for t in self.client.tasks.retrieve(names=[name]) if t.name == name]
        assert len(tasks) == 1, f"Expected one task named '{name}', got {len(tasks)}"
        return tasks[0]

    @staticmethod
    def config_channels(task: sy.Task) -> list[dict[str, JsonValue]]:
        """Return the channel objects in a task config.

        :raises TypeError: If the config channels are not a list of objects.
        """
        channels = task.config.get("channels", [])
        if not isinstance(channels, list):
            raise TypeError(f"task config channels is a {type(channels).__name__}")
        objects: list[dict[str, JsonValue]] = []
        for ch in channels:
            if not isinstance(ch, dict):
                raise TypeError(f"task config channel is a {type(ch).__name__}")
            objects.append(ch)
        return objects

    @classmethod
    def channel_keys(cls, task: sy.Task) -> list[int]:
        """Return the Synnax channel keys a read or write task config points at."""
        keys: list[int] = []
        for ch in cls.config_channels(task):
            key = ch.get("channel", ch.get("cmd_channel", ch.get("cmdChannel")))
            if not key:
                continue
            if not isinstance(key, int):
                raise TypeError(f"task config channel key {key!r} is not an int")
            keys.append(key)
        return keys

    def set_rates(self, page: TaskPage) -> None:
        """Set the case's sample and stream rates on the form."""
        page.set_parameters(
            sample_rate=int(self.SAMPLE_RATE), stream_rate=int(self.STREAM_RATE)
        )

    def test_set_rates(self, page: TaskPage) -> None:
        """Set the sample and stream rates and read them back."""
        self.log("Testing: Set sample and stream rate")
        self.set_rates(page)
        layout = self.console.layout
        rates = (("Sample rate", self.SAMPLE_RATE), ("Stream rate", self.STREAM_RATE))
        for label, rate in rates:
            shown = layout.get_input_field(label)
            assert shown == str(int(rate)), (
                f"{label} should be {int(rate)}, got '{shown}'"
            )

    def test_deploy(self, page: TaskPage) -> None:
        """Deploy from the form; the toolbar shows the task running."""
        self.log("Testing: Deploy task")
        page.deploy()
        self.console.tasks.wait_for_state(page.page_name, "running")

    def stop(self, page: TaskPage) -> None:
        """Stop from the form and wait for the toolbar to show the task stopped."""
        page.stop()
        self.console.tasks.wait_for_state(page.page_name, "stopped")

    def test_stop(self, page: TaskPage) -> None:
        self.log("Testing: Stop task")
        self.stop(page)

    def test_reopen_config(self, page: TaskPage, expected: list[str]) -> None:
        """Close every tab, reopen the task from the toolbar, and check its channels."""
        self.log("Testing: Reopen task configuration")
        self.console.close_all_tabs()
        self.console.tasks.open_config(page.page_name)
        page.verify_config(expected)

    def assert_sample_count(self, page: TaskPage, *, keys: list[int]) -> None:
        """Hold the running task, stop it from the form, then count the samples on
        ``keys``, as the driver read task tests do."""
        frame_size = int(self.SAMPLE_RATE / self.STREAM_RATE)
        start = collect_samples(
            self.client, keys, duration=self.TASK_DURATION, frame_size=frame_size
        )
        self.stop(page)
        assert_sample_rate(
            self.client,
            channel_keys=keys,
            start=start,
            sample_rate=float(self.SAMPLE_RATE),
            task_name=page.page_name,
            log=self.log,
        )

    def send_commands(
        self,
        page: TaskPage,
        *,
        task: sy.Task,
        command_values: list[list[float]] | None = None,
    ) -> None:
        """Write two rounds of commands to the task's channels and check they stream
        back without the task reporting an error.

        :param command_values: The values of each round, as send_and_verify_commands
            takes them.
        """
        send_and_verify_commands(
            self.client,
            cmd_keys=self.channel_keys(task),
            writer_name=f"{page.page_name}_test_writer",
            task_name=page.page_name,
            task_key=task.key,
            command_values=command_values,
        )

    def assert_not_deployed(self, page: TaskPage, *, label: str) -> None:
        status = page.wait_for_status_variant(SETTLED_VARIANTS)
        assert status.variant == "disabled", (
            f"Task should not be deployed ({label}), "
            f"but the status is '{status.variant}': '{status.message}'"
        )

    def assert_device_required(self, page: TaskPage, *, label: str) -> None:
        """Deploy without a device; the form blocks it at the ``label`` field and opens
        the device dropdown. Closes the dropdown, so a later click on the field opens
        it."""
        page.deploy(expect=None)
        message = page.field_help_text(label)
        assert message == "Device is required", (
            f"Device field should report it is required, got '{message}'"
        )
        dropdown = page.layout.dialog
        expect(dropdown).to_be_visible(timeout=5000)
        page.layout.press_escape()
        expect(dropdown).to_have_count(0, timeout=5000)
        self.assert_not_deployed(page, label="no device")

    def assert_channel_required(self, page: TaskPage) -> None:
        """Deploy with no enabled channel; the form blocks it at the channel list."""
        page.deploy(expect=None)
        message = page.channel_list_help_text()
        assert message == "At least one enabled channel is required", (
            f"Channel list should report a channel is required, got '{message}'"
        )
        self.assert_not_deployed(page, label="no enabled channel")

    def assert_rates_rejected(self, page: TaskPage) -> None:
        """Deploy with a stream rate above the sample rate; the form blocks it."""
        page.set_parameters(sample_rate=10, stream_rate=100)
        page.deploy(expect=None)
        message = page.field_help_text("Stream rate")
        assert "less than or equal to the sample rate" in message, (
            f"Stream rate field should report the rate conflict, got '{message}'"
        )
        self.assert_not_deployed(page, label="invalid rates")

    def assert_driver_rejects(self, page: TaskPage, *, label: str) -> None:
        """Deploy; the Driver rejects the task with an error or warning status."""
        page.deploy(expect=None)
        status = page.wait_for_status_variant(REJECTED_VARIANTS)
        self.log(f"  Correctly rejected ({label}): {status.message}")

    def _delete_tasks_and_channels(self) -> None:
        keys: set[int] = set()
        for name in self.task_names:
            try:
                tasks = self.client.tasks.retrieve(names=[name])
            except sy.NotFoundError:
                continue
            for task in tasks:
                keys.update(self.channel_keys(task))
                self.client.tasks.delete(task.key)
        keys.update(self.recorded_channel_keys())
        name = self.sim_classes[0].device_name
        for server in self.client.opcua.servers.retrieve(name=[name]):
            bindings = [*server.reads, *server.writes, *server.unresolved]
            keys.update(b.channel for b in bindings)
            keys.update(
                b.index for b in bindings if isinstance(b, sy.opcua.server.Read)
            )
        for modbus_server in self.client.modbus.servers.retrieve(name=[name]):
            keys.update(r.channel for r in modbus_server.reads)
            keys.update(r.index for r in modbus_server.reads)
            keys.update(w.channel for w in modbus_server.writes)
        self.delete_test_servers()
        for server in self.client.tcp.servers.retrieve(
            name=[self.sim_classes[0].device_name]
        ):
            for read in server.reads.values():
                keys.add(read.index)
                keys.update(read.channels.values())
            keys.update(w.channel for w in server.writes.values())
        keys.discard(0)
        delete_channels(self.client, list(keys))

    def recorded_channel_keys(self) -> set[int]:
        """Return every channel that deploy recorded on the device, including ones a
        later config edit no longer references."""
        try:
            device = self.client.devices.retrieve(name=self.sim_classes[0].device_name)
        except sy.NotFoundError:
            return set()
        keys: set[int] = set()
        for group in ("read", "write"):
            keys.update(_keys_in(device.properties.get(group, {})))
        return keys
