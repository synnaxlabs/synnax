#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from collections.abc import Callable, Iterator, Sequence
from contextlib import contextmanager
from typing import Any, Protocol

import synnax as sy
from tests.driver.task import ReadTaskCase, Task, delete_channels

LEVEL_TIMEOUT = 5 * sy.TimeSpan.SECOND
_STATE_TOLERANCE = 1e-6


class WriteChannel(Protocol):
    @property
    def cmd_channel(self) -> int: ...

    @property
    def state_channel(self) -> int: ...


@contextmanager
def open_loopback(
    client: sy.Synnax,
    read: Task,
    write: Task,
    channels: Sequence[WriteChannel],
    inputs: list[int],
    timeout: float | sy.TimeSpan,
    *,
    on: Sequence[float],
) -> Iterator[tuple[sy.Streamer, Callable[[Sequence[float]], None]]]:
    """Configure write, run read beside it, and yield a streamer of inputs and a
    function that writes one value to each of channels. On exit, write on and then 0 to
    channels, wait for their states to report each, then delete write and channels.

    :param channels: The channels of write.
    :param timeout: Bounds each start and stop of the tasks.
    :param on: A level other than 0 for each of channels.
    """
    client.tasks.configure(write)
    commands = [ch.cmd_channel for ch in channels]
    cmd_index = client.channels.retrieve(commands[0]).index
    try:
        with (
            read.run(timeout=timeout),
            write.run(timeout=timeout),
            client.open_streamer(inputs) as streamer,
            client.open_writer(
                sy.Timestamp.now(), [*commands, cmd_index], enable_auto_commit=True
            ) as writer,
        ):

            def command(values: Sequence[float]) -> None:
                writer.write(
                    {
                        **dict(zip(commands, values, strict=True)),
                        cmd_index: sy.Timestamp.now(),
                    }
                )

            try:
                yield streamer, command
            finally:
                # The Driver leaves outputs as they are when a task stops.
                _turn_off(client, [ch.state_channel for ch in channels], command, on)
    finally:
        # The Core refuses to delete a channel that a task uses.
        client.tasks.delete(write.key)
        delete_channels(client, commands + [ch.state_channel for ch in channels])


def _turn_off(
    client: sy.Synnax,
    states: list[int],
    command: Callable[[Sequence[float]], None],
    on: Sequence[float],
) -> None:
    """Write on, then 0, to each output, and wait each time until each of states reports
    it. A Driver repeats its last state, so a state of 0 can come from before a command
    still on its way. Without the waits, the task can stop before it writes 0.

    :raises RuntimeError: If a state does not report a level within LEVEL_TIMEOUT.
    """
    with client.open_streamer(states) as streamer:
        for level in (on, [0.0] * len(states)):
            command(level)
            last = _read_level(streamer, states, level, _STATE_TOLERANCE)
            if last is not None:
                raise RuntimeError(
                    f"The outputs reported {last} after the command to {list(level)}"
                )


def run_loopback(
    case: ReadTaskCase[Any],
    write: Task,
    channels: Sequence[WriteChannel],
    *,
    inputs: list[int],
    levels: Sequence[Sequence[float]],
    on: Sequence[float],
    tolerance: float,
    input_name: str,
    output_name: str,
) -> None:
    """Run the read task of case beside write, write each of levels to the outputs of
    write, and fail case unless one frame of each of inputs averages to its level.

    :param channels: The channels of write.
    :param inputs: The channel that reads each of channels, in the same order.
    :param on: A level other than 0 for each of channels, which the exit writes before
        0.
    :param tolerance: The largest difference from a level that still matches it.
    :param input_name: Names inputs in the log, such as "AI0 and AI1".
    :param output_name: Names the outputs of write in the log.
    """
    assert case.tsk is not None
    with open_loopback(
        case.client, case.tsk, write, channels, inputs, case.COMMAND_TIMEOUT, on=on
    ) as (streamer, command):
        for level in levels:
            case.log(f"Testing: {output_name} at {level}")
            command(level)
            means = _read_level(streamer, inputs, level, tolerance)
            if means is not None:
                case.fail(f"{input_name} read {means}, not {list(level)}")


def _read_level(
    streamer: sy.Streamer,
    inputs: list[int],
    level: Sequence[float],
    tolerance: float,
) -> list[float] | None:
    """Read streamer until one frame of each input averages to its level, and return
    None. A frame that spans a change of level averages between the two, so it never
    matches. Return the last means read when LEVEL_TIMEOUT passes first."""
    means: list[float] = []
    timer = sy.Timer()
    while timer.elapsed() < LEVEL_TIMEOUT:
        frame = streamer.read(timeout=LEVEL_TIMEOUT)
        if frame is None or any(len(frame[k]) == 0 for k in inputs):
            continue
        means = [float(frame[k].to_numpy().mean()) for k in inputs]
        if all(
            abs(mean - expected) < tolerance
            for mean, expected in zip(means, level, strict=True)
        ):
            return None
    return means
