#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Checks that the thermocouples of the station read plausible temperatures. An open
input reads thousands of degrees."""

from collections.abc import Sequence
from dataclasses import dataclass
from typing import Any

import synnax as sy
from tests.driver.task import ReadTaskCase

ROOM_C = (10.0, 45.0)
"""The temperatures that a probe in room air can read, in °C."""
_SAMPLES = 4
_TIMEOUT = 15 * sy.TimeSpan.SECOND


@dataclass(frozen=True)
class Probe:
    """A thermocouple channel and the temperatures it can read."""

    key: int
    name: str
    """Names the probe in the log, such as "TC0"."""
    bounds: tuple[float, float]
    """The lowest and highest temperature the probe can read, in °C."""


def check(case: ReadTaskCase[Any], probes: Sequence[Probe]) -> None:
    """Run the read task of case until each of probes reads a few temperatures, and fail
    case unless each temperature is within the bounds of its probe."""
    assert case.tsk is not None
    readings: dict[int, list[float]] = {p.key: [] for p in probes}
    timer = sy.Timer()
    with (
        case.tsk.run(timeout=case.COMMAND_TIMEOUT),
        case.client.open_streamer(list(readings)) as streamer,
    ):
        while any(len(r) < _SAMPLES for r in readings.values()):
            if timer.elapsed() > _TIMEOUT:
                read = {p.name: readings[p.key] for p in probes}
                case.fail(f"Read {read} °C in {_TIMEOUT}")
            frame = streamer.read(timeout=_TIMEOUT)
            if frame is None:
                continue
            for key, r in readings.items():
                r.extend(frame[key].to_numpy().tolist())
    for p in probes:
        low, high = p.bounds
        if not all(low <= t <= high for t in readings[p.key]):
            case.fail(f"{p.name} read {readings[p.key]} °C, not {low} to {high} °C")
        case.log(f"{p.name} read {readings[p.key]} °C")
