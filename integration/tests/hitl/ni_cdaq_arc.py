#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The thermostat Arc of the cDAQ blog post, on the cDAQ-9185 (SY2) of the HITL station.

The test reads the program from the post, so the post never shows a program that does
not work. The program holds the heater on DO0 between 48 °C and 52 °C, lights the lamps
on DO1 to DO3 from the same state, and sets a status when TC0 passes 60 °C.
"""

import re
from pathlib import Path
from typing import Unpack

import synnax as sy
from framework import resources
from framework.test_case import Config
from tests.arc.arc import ArcCase
from tests.driver.ni_task import retrieve_present_device
from tests.driver.task import (
    create_channel,
    create_index,
    delete_channels,
    send_and_verify_commands,
)
from tests.hitl.ethercat import START_TIMEOUT
from tests.hitl.ni_cdaq import LOCATION, TC_LOCATION
from x import spatial

_POST = Path(__file__).parents[3] / "site/docs/src/docs/blog/ni-cdaq/index.mdx"
_ARC_BLOCK = re.compile(r"^```arc\n(.*?)^```$", re.MULTILINE | re.DOTALL)
_LOW_C = 48.0
_HIGH_C = 52.0
_LIMIT_C = 60.0
# TC0 reads twice a second, and the heater lags its command.
_EDGE_TOLERANCE_C = 1.0
# From room air, the heater passes 52 °C in about 25 s. Off, it falls from 62 °C to
# 48 °C in about 90 s.
_HEAT_TIMEOUT = 2 * sy.TimeSpan.MINUTE
_COOL_TIMEOUT = 3 * sy.TimeSpan.MINUTE
_LAMP_TIMEOUT = 5 * sy.TimeSpan.SECOND
_TIMEOUT = 10 * sy.TimeSpan.MINUTE
_OUTPUTS = ("heater", "green", "yellow", "red")
"""The names of DO0 to DO3 in the post. `<name>_cmd` commands each one."""
_STATUS = "heater_over_limit"


def _read_post_arc() -> str:
    blocks = _ARC_BLOCK.findall(_POST.read_text(encoding="utf-8"))
    if len(blocks) != 1:
        raise ValueError(f"Expected one Arc block in {_POST}, but found {len(blocks)}")
    return str(blocks[0])


class CDAQThermostat(ArcCase):
    """Runs the thermostat of the post on the embedded Driver, with the tasks the post
    configures. Checks that it holds the heater in its band and lights the lamps. Then
    holds the heater on at a higher authority, and checks the alarm and the lamps past
    60 °C, and that the Arc turns the heater off once it gets it back."""

    arc_name_prefix = "CDAQThermostat"
    start_cmd_channel = "hitl_cdaq_thermostat_start"
    subscribe_channels = ["heater_temp", *(f"{o}_state" for o in _OUTPUTS)]
    collect_notifications = True
    _tasks: list[sy.ni.AnalogReadTask | sy.ni.DigitalWriteTask]
    _channels: list[int]

    def __init__(self, **kwargs: Unpack[Config]) -> None:
        super().__init__(**kwargs)
        self._tasks = []
        self._channels = []

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.NI}

    def setup(self) -> None:
        self.arc_source = _read_post_arc()
        read = self._create_read(retrieve_present_device(self.client, TC_LOCATION))
        write = self._create_write(retrieve_present_device(self.client, LOCATION))
        for tsk in (read, write):
            self.client.tasks.configure(tsk)
            self._tasks.append(tsk)
            tsk.start(timeout=START_TIMEOUT)
        super().setup()
        self.set_manual_timeout(_TIMEOUT.seconds)

    def _create_read(self, device: sy.ni.device.Device) -> sy.ni.AnalogReadTask:
        idx = create_index(self.client, "hitl_cdaq_thermostat_tc_time")
        self._channels.append(idx.key)
        channels: list[sy.ni.AIChannel] = []
        for port, name in enumerate(("heater_temp", "room_temp")):
            key = create_channel(
                self.client, name=name, data_type=sy.DataType.FLOAT32, index=idx.key
            )
            self._channels.append(key)
            channels.append(
                sy.ni.AIThermocoupleChannel(
                    device=device.key,
                    port=port,
                    channel=key,
                    thermocouple_type="K",
                    range=spatial.ClosedBounds(lower=0, upper=100),
                )
            )
        return sy.ni.AnalogReadTask(
            name="HITL cDAQ Thermostat Thermocouples",
            sample_rate=2 * sy.Rate.HZ,
            stream_rate=1 * sy.Rate.HZ,
            channels=channels,
        )

    def _create_write(self, device: sy.ni.device.Device) -> sy.ni.DigitalWriteTask:
        state_idx = create_index(self.client, "hitl_cdaq_thermostat_state_time")
        self._channels.append(state_idx.key)
        channels: list[sy.ni.DOChannel] = []
        for line, name in enumerate(_OUTPUTS):
            # The Console gives each command channel an index of its own.
            cmd_idx = create_index(self.client, f"{name}_cmd_time")
            cmd = create_channel(
                self.client,
                name=f"{name}_cmd",
                data_type=sy.DataType.UINT8,
                index=cmd_idx.key,
            )
            state = create_channel(
                self.client,
                name=f"{name}_state",
                data_type=sy.DataType.UINT8,
                index=state_idx.key,
            )
            self._channels += [cmd_idx.key, cmd, state]
            channels.append(
                sy.ni.DOChannel(
                    device=device.key,
                    cmd_channel=cmd,
                    state_channel=state,
                    port=1,
                    line=line,
                )
            )
        return sy.ni.DigitalWriteTask(
            name="HITL cDAQ Thermostat Outputs",
            state_rate=10 * sy.Rate.HZ,
            channels=channels,
        )

    def run(self) -> None:
        self.rack = self.client.racks.retrieve_embedded_rack()
        self.arc_name = self.load_arc(self.arc_source, name_prefix=self.arc_name_prefix)
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        self._verify_band()
        self._verify_takeover()

    def _verify_band(self) -> None:
        self.log("Testing: the heater turns on below 48 °C")
        self.wait_for_eq("heater_state", 1, timeout=_COOL_TIMEOUT)
        self._wait_for_lamps(yellow=1)
        self.log("Testing: the heater turns off above 52 °C")
        self.wait_for_eq("heater_state", 0, timeout=_HEAT_TIMEOUT)
        if (temp := self._heater_temp()) < _HIGH_C - _EDGE_TOLERANCE_C:
            self.fail(f"The heater turned off at {temp} °C")
        self._wait_for_lamps(green=1)
        self.log("Testing: the heater turns on again below 48 °C")
        self.wait_for_eq("heater_state", 1, timeout=_COOL_TIMEOUT)
        if (temp := self._heater_temp()) > _LOW_C + _EDGE_TOLERANCE_C:
            self.fail(f"The heater turned on at {temp} °C")
        self._wait_for_lamps(yellow=1)

    def _verify_takeover(self) -> None:
        self.log("Testing: an operator holds the heater on past 60 °C")
        with self.client.open_writer(
            sy.Timestamp.now(),
            ["heater_cmd", "heater_cmd_time"],
            authorities=sy.Authority.ABSOLUTE,
            enable_auto_commit=True,
        ) as writer:
            writer.write({"heater_cmd": 1, "heater_cmd_time": sy.Timestamp.now()})
            self.wait_for_gt("heater_temp", _LIMIT_C, timeout=_HEAT_TIMEOUT)
            self._wait_for_lamps(red=1)
            self._wait_for_notification("Heater above limit")
        self.log("Testing: the Arc takes the heater back and turns it off")
        self.wait_for_eq("heater_state", 0, timeout=_LAMP_TIMEOUT)
        self.wait_for_lt("heater_temp", _LIMIT_C, timeout=_COOL_TIMEOUT)
        self._wait_for_lamps(green=1)
        self._wait_for_notification("Heater back below limit")

    def _wait_for_lamps(self, *, green: int = 0, yellow: int = 0, red: int = 0) -> None:
        for name, value in (("green", green), ("yellow", yellow), ("red", red)):
            self.wait_for_eq(f"{name}_state", value, timeout=_LAMP_TIMEOUT)

    def _heater_temp(self) -> float:
        return float(self.read_tlm("heater_temp", 0.0))

    def _wait_for_notification(self, text: str) -> None:
        if not self.wait_for_notification(text, timeout=_LAMP_TIMEOUT.seconds):
            self.fail(f'No "{text}" notification')

    def teardown(self) -> None:
        # A running Arc takes the outputs back once _turn_off releases them.
        self._stop_arcs()
        # The Driver leaves NI outputs as they are when a task stops.
        if any(isinstance(t, sy.ni.DigitalWriteTask) for t in self._tasks):
            with self._try_to("turn DO0 to DO3 off"):
                self._turn_off()
        for tsk in self._tasks:
            with self._try_to(f"stop {tsk.name}"):
                tsk.stop(timeout=START_TIMEOUT)
        try:
            super().teardown()
        finally:
            for tsk in self._tasks:
                with self._try_to(f"delete task {tsk.name}"):
                    self.client.tasks.delete(tsk.key)
            with self._try_to("delete task channels"):
                delete_channels(self.client, self._channels)
            with self._try_to(f"delete the {_STATUS} status"):
                self._delete_status()

    def _stop_arcs(self) -> None:
        # Deleting an Arc deletes its task, which also stops it.
        for handle in list(self._arcs):
            try:
                self.stop_arc_task(handle.task)
            except Exception as e:
                self.log(f"Failed to stop {handle.name}, deleting it: {e}")
                with self._try_to(f"delete arc {handle.name}"):
                    self.client.arcs.delete(handle.arc_key)
                    self.remove_arc(handle.name)

    def _turn_off(self) -> None:
        # Each line turns on first, so a repeated state of 0 from before a late command
        # cannot pass the check.
        send_and_verify_commands(
            self.client,
            cmd_keys=[self.client.channels.retrieve(f"{o}_cmd").key for o in _OUTPUTS],
            writer_name=f"{self.arc_name_prefix}_off_writer",
            command_values=[[1] * len(_OUTPUTS), [0] * len(_OUTPUTS)],
            state_keys=[
                self.client.channels.retrieve(f"{o}_state").key for o in _OUTPUTS
            ],
        )

    def _delete_status(self) -> None:
        keys = [
            s.key
            for s in self.client.statuses.retrieve(search_term=_STATUS)
            if s.name == _STATUS
        ]
        if keys:
            self.client.statuses.delete(keys)
