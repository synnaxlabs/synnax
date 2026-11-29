#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""NI invalid configuration integration tests.

Each test saves a task with an invalid setting and verifies the driver rejects
it with an error status when the task is started.
"""

import platform
from uuid import uuid4

import synnax as sy
from framework import resources
from framework.hardware_case import HardwareCase
from framework.test_case import TestCase
from tests.driver.ni_task import retrieve_present_device
from tests.driver.task import (
    DriverTask,
    assert_start_rejected,
    cleanup_task,
    create_channel,
    create_index,
    run_and_expect_rejection,
)
from x import spatial


class NIInvalidConfig(TestCase):
    """Verify the driver rejects invalid NI task configurations.

    Tests (run sequentially):
        1. Invalid port — port number that doesn't exist on the device.
        2. Incorrect channel type — RTD channel on a voltage-only module.
        3. Out-of-range values — min/max outside hardware capabilities.
        4. Duplicate channel — two tasks using the same channel on the same port.
    """

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.NI}

    def setup(self) -> None:
        if platform.system().lower() != "windows":
            self.skip("Windows NI-DAQmx drivers required")
        self.devices = {"E101Mod4": retrieve_present_device(self.client, "E101Mod4")}

    def run(self) -> None:
        self.test_invalid_port()
        self.test_incorrect_task_type()
        self.test_out_of_range_values()
        self.test_duplicate_channel()

    def test_invalid_port(self) -> None:
        """Configure an analog read task with a nonexistent port (99)."""
        self.log("Testing: Invalid port (port 99 on NI 9205)")
        idx = create_index(self.client, "ni_invalid_port_idx")
        task = sy.ni.AnalogReadTask(
            name="NI Invalid Port Test",
            sample_rate=100 * sy.Rate.HZ,
            stream_rate=25 * sy.Rate.HZ,
            channels=[
                sy.ni.AIVoltageChannel(
                    device=self.devices["E101Mod4"].key,
                    port=99,
                    channel=create_channel(
                        self.client,
                        name="ni_invalid_port_ch",
                        data_type=sy.DataType.FLOAT32,
                        index=idx.key,
                    ),
                    terminal_config="Cfg_Default",
                    range=spatial.ClosedBounds(lower=-10.0, upper=10.0),
                ),
            ],
        )
        self._assert_deploy_fails(task, "invalid port")

    def test_incorrect_task_type(self) -> None:
        """Configure an RTD channel on a voltage-only module (NI 9205)."""
        self.log("Testing: Incorrect channel type (RTD on E101Mod4 / NI 9205)")
        idx = create_index(self.client, "ni_wrong_type_idx")
        task = sy.ni.AnalogReadTask(
            name="NI Wrong Channel Type Test",
            sample_rate=100 * sy.Rate.HZ,
            stream_rate=25 * sy.Rate.HZ,
            channels=[
                sy.ni.AIRTDChannel(
                    device=self.devices["E101Mod4"].key,
                    port=0,
                    channel=create_channel(
                        self.client,
                        name="ni_wrong_type_ch",
                        data_type=sy.DataType.FLOAT32,
                        index=idx.key,
                    ),
                    units="DegC",
                    rtd_type="Pt3851",
                    resistance_config="3Wire",
                    current_excit_source="Internal",
                    current_excit_val=0.001,
                    r0=100.0,
                    range=spatial.ClosedBounds(lower=0.0, upper=100.0),
                ),
            ],
        )
        self._assert_deploy_fails(task, "incorrect channel type")

    def test_out_of_range_values(self) -> None:
        """Configure an analog read task with min/max far outside hardware limits."""
        self.log("Testing: Out-of-range values (±1000V on NI 9205)")
        idx = create_index(self.client, "ni_oor_idx")
        task = sy.ni.AnalogReadTask(
            name="NI Out-of-Range Test",
            sample_rate=100 * sy.Rate.HZ,
            stream_rate=25 * sy.Rate.HZ,
            channels=[
                sy.ni.AIVoltageChannel(
                    device=self.devices["E101Mod4"].key,
                    port=0,
                    channel=create_channel(
                        self.client,
                        name="ni_oor_ch",
                        data_type=sy.DataType.FLOAT32,
                        index=idx.key,
                    ),
                    terminal_config="Cfg_Default",
                    range=spatial.ClosedBounds(lower=-1000.0, upper=1000.0),
                ),
            ],
        )
        self._assert_deploy_fails(task, "out-of-range values")

    def test_duplicate_channel(self) -> None:
        """Configure and run two tasks that use the same channel on the same port."""
        self.log("Testing: Duplicate channel (two tasks on E101Mod4 port 0)")
        idx = create_index(self.client, "ni_dup_ch_idx")
        shared_ch_key = create_channel(
            self.client,
            name="ni_dup_ch",
            data_type=sy.DataType.FLOAT32,
            index=idx.key,
        )

        def _make_task(name: str) -> sy.ni.AnalogReadTask:
            return sy.ni.AnalogReadTask(
                name=name,
                sample_rate=100 * sy.Rate.HZ,
                stream_rate=25 * sy.Rate.HZ,
                channels=[
                    sy.ni.AIVoltageChannel(
                        device=self.devices["E101Mod4"].key,
                        port=0,
                        channel=shared_ch_key,
                        terminal_config="Cfg_Default",
                        range=spatial.ClosedBounds(lower=-10.0, upper=10.0),
                    ),
                ],
            )

        task_a = _make_task("NI Dup Channel Task A")
        task_b = _make_task("NI Dup Channel Task B")
        self.client.tasks.configure(task_a)
        self.log("  Task A configured")

        rejected = False
        try:
            with task_a.run():
                self.log("  Task A running")
                self.client.tasks.configure(task_b)
                self.log("  Task B configured (attempting run)")
                message = run_and_expect_rejection(self.client, task_b)
                if message is not None:
                    self.log(f"  Correctly rejected on run: {message}")
                    rejected = True
        finally:
            cleanup_task(self.client, task_a)
            cleanup_task(self.client, task_b)

        if not rejected:
            self.fail(
                "Driver did not reject second task using the "
                "same channel — both tasks ran simultaneously"
            )

    def _assert_deploy_fails(
        self, task: DriverTask[sy.task.StartConfig], label: str
    ) -> None:
        """Save a task and assert the driver rejects it on start."""
        message = assert_start_rejected(self.client, task, label)
        self.log(f"  Correctly rejected ({label}): {message}")


class NIMissingLibraries(HardwareCase):
    """Verify the driver rejects NI tasks when NI-DAQmx libraries are not installed.

    Only runs on non-Windows platforms where NI-DAQmx is unavailable.
    """

    def setup(self) -> None:
        if platform.system().lower() == "windows":
            self.skip("NI-DAQmx is available on Windows")

    def run(self) -> None:
        self.log("Testing: NI task on machine without NI-DAQmx libraries")
        rack = self.client.racks.retrieve(name=self.options.driver_rack)
        [device] = self.create_test_ni_devices(
            [
                sy.ni.device.Device(
                    identifier="NoLibs",
                    name="NI Missing Libraries Device",
                    model="NI 9205",
                    resource_name=str(uuid4()),
                    rack=rack.key,
                )
            ]
        )
        idx = create_index(self.client, "ni_no_libs_idx")
        ch_key = create_channel(
            self.client,
            name="ni_no_libs_ch",
            data_type=sy.DataType.FLOAT32,
            index=idx.key,
        )
        task = sy.ni.AnalogReadTask(
            name="NI Missing Libraries Test",
            sample_rate=100 * sy.Rate.HZ,
            stream_rate=25 * sy.Rate.HZ,
            channels=[
                sy.ni.AIVoltageChannel(
                    device=device.key,
                    port=0,
                    channel=ch_key,
                    terminal_config="Cfg_Default",
                    range=spatial.ClosedBounds(lower=-10.0, upper=10.0),
                ),
            ],
        )
        message = assert_start_rejected(
            self.client, task, "NI task without NI-DAQmx libraries"
        )
        expected = (
            "Failed to configure task: National Instruments NI-DAQmx shared library "
            "is not installed. Download here: "
            "https://www.ni.com/en/support/downloads/drivers/download.ni-daq-mx.html."
        )
        assert message == expected, f"Rejection should be {expected!r}, got {message!r}"
