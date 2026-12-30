#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""CAN tasks on the bus of the HITL station, run by the embedded Driver.

The bus joins a Kvaser Leaf v3 and a CANable 2 with candleLight firmware. Each adapter
acknowledges the frames of the other, so every case needs both.
"""

from collections.abc import Callable
from dataclasses import dataclass

import numpy as np
from pydantic import ValidationError

import synnax as sy
from framework import resources
from framework.hardware_case import HardwareCase
from framework.utils import create_channel, hold
from synnax import can
from x import payload

BACKENDS: tuple[can.bus.Backend, can.bus.Backend] = ("kvaser", "gs_usb")
"""The backend of each adapter on the bus."""
TASK_TIMEOUT = 10 * sy.TimeSpan.SECOND
_LIST_TIMEOUT = 30 * sy.TimeSpan.SECOND
_READ_TIMEOUT = 30 * sy.TimeSpan.SECOND
_BITRATE = 500_000
_SLOW_BITRATE = 250_000
_RATE = 100 * sy.Rate.HZ
_STATUSES = "sy_status_set"
_MAX_GAPS = 100
"""The most gaps that a failed case logs."""
_MAX_DESCRIBED_GAPS = 5
"""The most gaps that the error of a failed case describes."""
_STEPS_BEFORE_GAP = 5
"""The steps between frames before a gap that its description shows. A jump can be three
frames before the gap."""
_STEPS_AFTER_GAP = 8
"""The steps between frames after a gap that its description shows."""


def find_adapters(
    client: sy.Synnax, *, timeout: sy.CrudeTimeSpan = _LIST_TIMEOUT
) -> dict[can.bus.Backend, can.bus.Adapter]:
    """Returns the adapter of each of BACKENDS, once the embedded Driver lists both.

    :raises TimeoutError: If the Driver does not list both adapters within timeout.
    """
    answer = ""

    def listed() -> dict[can.bus.Backend, can.bus.Adapter] | None:
        nonlocal answer
        try:
            rack = client.racks.retrieve_embedded_rack("can").key
            listing = client.can.list_interfaces(rack)
        except (sy.NotFoundError, RuntimeError, TimeoutError) as e:
            # The Driver creates its scan task some seconds after the Core starts.
            answer = str(e)
            return None
        answer = str(listing)
        found: dict[can.bus.Backend, can.bus.Adapter] = {}
        for i in listing.interfaces:
            # The Kvaser driver also lists virtual interfaces, which have no serial.
            if i.serial is not None:
                found.setdefault(i.adapter.backend, i.adapter)
        return found if all(b in found for b in BACKENDS) else None

    adapters = sy.poll(listed, timeout=timeout, interval=1)
    if adapters is None:
        raise TimeoutError(
            f"The Driver did not list an adapter for each of {BACKENDS}: {answer}"
        )
    return adapters


def find_gaps(lost: np.ndarray) -> list[tuple[int, int]]:
    """Returns the first value and the length of each run of consecutive values in
    lost, which is sorted."""
    if len(lost) == 0:
        return []
    runs = np.split(lost, np.flatnonzero(np.diff(lost) != 1) + 1)
    return [(int(run[0]), len(run)) for run in runs]


def describe_gap(
    first: int, length: int, got: np.ndarray, times: np.ndarray, sent: np.ndarray
) -> str:
    """Describes the gap of length values from first, to help find where the frames were
    lost.

    Look for a jump, a step long enough for the lost frames, over the gap and in the
    steps before it. These are signs, not proof:

    - A jump a few frames before the gap points to an adapter with full buffers. Its
      receive FIFO can still hold older frames, so the step over the gap is short.
    - A jump over the gap shows that the frames had time to cross the bus. Short steps
      right after it point to an adapter with full buffers, and usual ones to a loss
      after the adapter.
    - No jump in any of these steps points to a sender that skipped the frames.

    :param got: The values received.
    :param times: The time of each of got, in nanoseconds.
    :param sent: The commands that the Core stored. They do not prove that the frames
        reached the bus.
    """
    lost = np.arange(first, first + length)
    commands = f"The Core has {np.isin(lost, sent).sum()} of the {length} commands."
    before = np.flatnonzero(got == first - 1)
    after = np.flatnonzero(got == first + length)
    if len(before) == 0 or len(after) == 0:
        side = "before" if len(before) == 0 else "after"
        return f"Lost {length} from {first}, with no frame just {side}. {commands}"
    i, j = int(before[0]), int(after[0])
    steps = np.diff(times) / 1_000
    usual = float(np.median(steps))
    over = (int(times[j]) - int(times[i])) / 1_000
    steps_before = _list_steps(steps[max(i - _STEPS_BEFORE_GAP, 0) : i])
    steps_after = _list_steps(steps[j : j + _STEPS_AFTER_GAP])
    return (
        f"Lost {length} from {first}: read {first - 1} at {_clock(times[i])} and "
        f"{first + length} at {_clock(times[j])}, {over:.0f} µs apart. The usual step "
        f"is {usual:.0f} µs, so {length + 1} steps take {usual * (length + 1):.0f} µs. "
        f"The steps before are {steps_before}. The next steps are {steps_after}. "
        f"{commands}"
    )


def _list_steps(steps: np.ndarray) -> str:
    """Returns steps, in microseconds, as text."""
    return f"{', '.join(f'{s:.0f}' for s in steps)} µs" if len(steps) > 0 else "none"


def _clock(time: int) -> str:
    """Returns the UTC time of day of time, to the microsecond."""
    return str(np.datetime64(int(time), "ns"))[11:26]


@dataclass(frozen=True)
class Counter:
    """A message that carries a counter, and the channels that send and receive it."""

    icd: sy.ICD
    command: int
    received: int


class StationCase(HardwareCase):
    """Base for the cases of the CAN bus of the station. Teardown deletes the tasks,
    ICDs, and buses of the case, which leaves both adapters closed."""

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.CAN}

    def setup(self) -> None:
        self.adapters = find_adapters(self.client)

    def create_bus(self, backend: can.bus.Backend, bitrate: int) -> can.bus.Bus:
        """Creates a bus on the adapter of backend. Two buses can name one adapter while
        tasks run on only one of them."""
        bus = self.client.can.buses.create(
            can.bus.Bus(
                rack=self.client.racks.retrieve_embedded_rack("can").key,
                name=f"HITL CAN {backend} {bitrate}",
                adapter=self.adapters[backend],
                bitrate=bitrate,
            ),
            rename_if_taken=True,
        )
        self.track_test_can_buses([bus.key])
        return bus

    def details(self, bus: can.bus.Bus) -> can.bus.StatusDetails:
        """Returns the health that the Driver last reported for bus."""
        status = self.client.can.buses.retrieve(bus.key, include_status=True).status
        assert status is not None and status.details is not None
        return status.details

    def create_counter(self, identifier: int) -> Counter:
        """Creates a message of 8 bytes: the counter, then a pattern with no stuff
        bits."""
        name = f"hitl_can_{identifier:x}"
        fields: list[sy.icd.BinaryField] = [
            sy.icd.UnsignedBinaryField(name="counter", start_bit=0, bit_length=32),
            sy.icd.UnsignedBinaryField(
                name="pattern",
                start_bit=32,
                bit_length=32,
                default=payload.Unsigned(0x55555555),
            ),
        ]
        message = sy.icd.Message(
            name="counter",
            payload=sy.icd.BinaryPayload(
                identifier=sy.icd.CANIdentifier(id=identifier), fields=fields
            ),
        )
        icd = self.client.icds.create(
            sy.ICD(name=name, messages=[message]), rename_if_taken=True
        )
        self.track_test_icds([icd])
        return Counter(
            icd=icd,
            command=create_channel(
                self.client,
                name=f"{name}_cmd",
                data_type=sy.DataType.UINT32,
            ).key,
            received=create_channel(
                self.client,
                name=name,
                data_type=sy.DataType.UINT32,
            ).key,
        )

    def create_write(self, counter: Counter, bus: can.bus.Bus) -> can.WriteTask:
        """Creates the task that sends each command of counter on bus."""
        message = counter.icd.messages[0]
        binding = sy.icd.ChannelWriteBinding(
            field=message.payload.fields[0].key, channel=counter.command
        )
        target = sy.bus.WriteTarget(
            icd=counter.icd.key,
            message=sy.icd.WriteMessage(message=message.key, bindings=[binding]),
        )
        task = can.WriteTask(name=f"{bus.name} Write", device=bus.key, targets=[target])
        self.client.tasks.configure(task)
        self.track_test_tasks(self.client.tasks.retrieve(keys=[task.key]))
        return task

    def create_read(self, counter: Counter, bus: can.bus.Bus) -> can.ReadTask:
        """Creates the task that reads counter from bus."""
        message = counter.icd.messages[0]
        binding = sy.icd.ReadBinding(
            field=message.payload.fields[0].key, channel=counter.received
        )
        entry = sy.bus.ReadEntry(
            icd=counter.icd.key,
            messages=[sy.icd.ReadMessage(message=message.key, bindings=[binding])],
        )
        task = can.ReadTask(name=f"{bus.name} Read", device=bus.key, entries=[entry])
        self.client.tasks.configure(task)
        self.track_test_tasks(self.client.tasks.retrieve(keys=[task.key]))
        return task

    def send(
        self,
        counters: list[Counter],
        values: np.ndarray,
        rate: sy.Rate,
        *,
        chunk: int = 1,
    ) -> sy.Timestamp:
        """Sends values in each of counters at rate, chunk commands at a time.

        :returns: The time of the first write, taken after the writer opens.
        """
        channels = [c.command for c in counters]
        with self.client.open_writer(
            sy.Timestamp.now(), channels, enable_auto_commit=True
        ) as writer:
            start = int(sy.Timestamp.now())
            times = start + np.arange(len(values), dtype=np.int64) * int(rate.period)
            for i in range(0, len(values), chunk):
                early = int(times[i]) - int(sy.Timestamp.now())
                if early > 0:
                    hold(sy.TimeSpan(early), reason="paces the commands")
                part = slice(i, i + chunk)
                frame: dict[int | str, np.ndarray] = {"time": times[part]}
                for c in counters:
                    frame[c.command] = values[part]
                writer.write(frame)
        return sy.Timestamp(start)

    def expect(self, counter: Counter, values: np.ndarray, since: sy.Timestamp) -> None:
        """Checks that counter received each of values once, in order. Ignores smaller
        values, which an earlier send left."""
        self.check(counter, self.receive(counter, values, since), values, since)

    def receive(
        self, counter: Counter, values: np.ndarray, since: sy.Timestamp
    ) -> np.ndarray:
        """Waits up to _READ_TIMEOUT for as many frames of counter as values has.

        :returns: What counter received, without the values smaller than the first."""

        def received() -> np.ndarray:
            got = self.client.read(
                sy.TimeRange(since, sy.Timestamp.MAX), counter.received
            ).to_numpy()
            return np.asarray(got[got >= values[0]])

        got = received()
        timer = sy.Timer()
        while len(got) < len(values) and timer.elapsed() < _READ_TIMEOUT:
            hold(0.5, reason="the frames are still on the way to the Core")
            got = received()
        return got

    def check(
        self,
        counter: Counter,
        got: np.ndarray,
        values: np.ndarray,
        since: sy.Timestamp,
    ) -> None:
        """Checks that got, which counter received since then, is values. Logs the gaps
        in it before it fails, and describes the first ones in the error."""
        if np.array_equal(got, values):
            return
        lost = values[~np.isin(values, got)]
        gaps = find_gaps(lost)
        self.log(f"{len(gaps)} gaps as (first lost value, length): {gaps[:_MAX_GAPS]}")
        message = (
            f"Expected {len(values)} frames in order, but read {len(got)} and lost "
            f"{len(lost)}, the first at {lost[:5].tolist()}"
        )
        if len(gaps) > 0 and len(got) > 1:
            frame = self.client.read(
                sy.TimeRange(since, sy.Timestamp.MAX),
                [counter.received, counter.command],
            )
            received = frame[counter.received].to_numpy()
            times = frame.time(counter.received).to_numpy().astype(np.int64)
            current = received >= values[0]
            sent = frame[counter.command].to_numpy()
            for first, length in gaps[:_MAX_DESCRIBED_GAPS]:
                description = describe_gap(
                    first, length, received[current], times[current], sent
                )
                message += f"\n{description}"
        self.fail(message)


class CANBothWays(StationCase):
    """Sends a counter from each adapter at the same time, at two bitrates, and checks
    that the other one reads every frame once, in order."""

    def run(self) -> None:
        out, back = self.create_counter(0x210), self.create_counter(0x211)
        for i, bitrate in enumerate((_BITRATE, _SLOW_BITRATE)):
            values = np.arange(i * 1_000, (i + 1) * 1_000, dtype=np.uint32)
            kvaser, gs_usb = (self.create_bus(b, bitrate) for b in BACKENDS)
            since = sy.Timestamp.now()
            with (
                self.create_read(out, gs_usb).run(timeout=TASK_TIMEOUT),
                self.create_read(back, kvaser).run(timeout=TASK_TIMEOUT),
                self.create_write(out, kvaser).run(timeout=TASK_TIMEOUT),
                self.create_write(back, gs_usb).run(timeout=TASK_TIMEOUT),
            ):
                self.send([out, back], values, 500 * sy.Rate.HZ, chunk=10)
                self.expect(out, values, since)
                self.expect(back, values, since)


class _BusOff(StationCase):
    """Makes the adapter under test go bus-off before the other adapter. The adapter
    under test first sends alone: no node acknowledges its frames, so it goes error
    passive and sends its first frame again and again. Then the other adapter joins at a
    wrong bitrate and sends, and the adapter under test goes bus-off within milliseconds
    of the first frame of the other adapter. Checks that the Driver reports the bus-off
    within LIMIT of the first command that the test sends to the other adapter, and that
    the adapter works again once the other adapter has the right bitrate."""

    UNDER_TEST: can.bus.Backend
    OTHER: can.bus.Backend
    REPORTS_STATE = True
    """False for an adapter whose firmware reports no state, such as a CANable 2 with
    the candleLight firmware of canable.io. Its bus stays connected through a bus-off,
    and it stays off the bus until its tasks start again."""
    LIMIT = 500 * sy.TimeSpan.MILLISECOND
    """The Driver asks a Kvaser adapter for its state every 100 ms."""
    STATE_TIMEOUT = 5 * sy.TimeSpan.SECOND
    """The Driver writes the status of a bus to the Core about once per second."""
    RECOVERY = 10 * sy.TimeSpan.SECOND
    """The Driver waits up to 5 s between two restarts of a controller."""

    def run(self) -> None:
        bus = self.create_bus(self.UNDER_TEST, _BITRATE)
        wrong = self.create_bus(self.OTHER, _SLOW_BITRATE)
        right = self.create_bus(self.OTHER, _BITRATE)
        out, back = self.create_counter(0x212), self.create_counter(0x213)
        read, write = self.create_read(back, bus), self.create_write(out, bus)
        with (
            self.client.open_streamer(_STATUSES) as statuses,
            read.run(timeout=TASK_TIMEOUT),
            write.run(timeout=TASK_TIMEOUT),
        ):
            self.send([out], np.arange(10, dtype=np.uint32), _RATE)
            if self.REPORTS_STATE:
                self.wait_for(bus, lambda d: d.state == "error_passive")
            with self.create_write(back, wrong).run(timeout=TASK_TIMEOUT):
                self.wait_for(wrong, lambda d: d.connected)
                first = self.send(
                    [out, back], np.arange(10, 210, dtype=np.uint32), _RATE
                )
            if self.REPORTS_STATE:
                after = _bus_off_since(
                    statuses, bus, first, self.LIMIT + self.STATE_TIMEOUT
                )
                if after is None or after > self.LIMIT:
                    self.fail(
                        f"Expected {bus.name} to report a bus-off within {self.LIMIT} "
                        f"of the first command to {wrong.name}, but got {after}"
                    )
                self.metrics["bus_off_ms"] = after.milliseconds
                self.recover(bus, right, out, back)
        if not self.REPORTS_STATE:
            with read.run(timeout=TASK_TIMEOUT), write.run(timeout=TASK_TIMEOUT):
                self.recover(bus, right, out, back)

    def wait_for(
        self, bus: can.bus.Bus, healthy: Callable[[can.bus.StatusDetails], bool]
    ) -> None:
        """Waits until the health that the Driver reported for bus passes healthy."""
        if not sy.poll(
            lambda: healthy(self.details(bus)) or None,
            timeout=self.STATE_TIMEOUT,
            interval=0.1,
        ):
            self.fail(
                f"Expected the health of {bus.name} to change in {self.STATE_TIMEOUT}, "
                f"but it is {self.details(bus)}"
            )

    def recover(
        self, bus: can.bus.Bus, right: can.bus.Bus, out: Counter, back: Counter
    ) -> None:
        """Checks that bus works again, and sends and reads each frame, once the other
        adapter has the right bitrate."""
        with (
            self.create_read(out, right).run(timeout=TASK_TIMEOUT),
            self.create_write(back, right).run(timeout=TASK_TIMEOUT),
        ):
            if not sy.poll(
                lambda: self.details(bus).connected or None,
                timeout=self.RECOVERY,
                interval=0.1,
            ):
                self.fail(f"Expected {bus.name} to work again in {self.RECOVERY}")
            since = sy.Timestamp.now()
            values = np.arange(1_000, 1_100, dtype=np.uint32)
            self.send([out, back], values, _RATE)
            self.expect(out, values, since)
            self.expect(back, values, since)


class CANKvaserBusOff(_BusOff):
    """Checks the bus-off of the Kvaser adapter, and that the Driver restarts it."""

    UNDER_TEST: can.bus.Backend = "kvaser"
    OTHER: can.bus.Backend = "gs_usb"


class CANGsUSBBusOff(_BusOff):
    """Checks that the gs_usb adapter works again after a bus-off once its tasks start
    again. Its firmware reports no state, so the Driver reports no bus-off."""

    UNDER_TEST: can.bus.Backend = "gs_usb"
    OTHER: can.bus.Backend = "kvaser"
    REPORTS_STATE = False


def _bus_off_since(
    statuses: sy.Streamer,
    bus: can.bus.Bus,
    since: sy.Timestamp,
    timeout: sy.TimeSpan,
) -> sy.TimeSpan | None:
    """Returns how long after since the Driver first reported a bus-off of bus, or None
    when no such report arrives within timeout. A bus-off reported before since does not
    count. Since comes from the clock of the test and the report from the clock of the
    Driver, so the test must run on the machine of the Driver."""
    timer = sy.Timer()
    while timer.elapsed() < timeout:
        frame = statuses.read(timeout=0.5)
        if frame is None:
            continue
        for raw in frame[_STATUSES]:
            try:
                status = can.bus.Status.model_validate(raw)
            except ValidationError:
                continue
            if (
                status.details is not None
                and status.owner == can.bus.resource_id(bus.key)
                and status.details.state == "bus_off"
                and status.time >= since
            ):
                return sy.TimeSpan(int(status.time) - int(since))
    return None
