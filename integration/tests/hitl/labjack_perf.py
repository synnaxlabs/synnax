#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Performance of the Driver with the LabJack T4 of the HITL station."""

import time
from collections.abc import Callable

import synnax as sy
from framework.test_case import TestCase
from tests.hitl import latency
from tests.hitl.labjack import LabJackAnalogLoopback, LabJackAnalogRead
from tests.hitl.read_rate import ReadRateCase

_COMMANDS = 500
# The first commands are slow while the Core opens its relays to the Driver.
_WARMUP = 20
_INPUT_TIMEOUT_S = 5
_LOW_V = 0.5
_HIGH_V = 3.5
# About three times the 4 ms median and 7 ms p99 of the T4, and twice the 5.6 ms and
# 10.2 ms that the T7 of server-2 measures across the office network.
_MAX_MEDIAN_MS = 12
_MAX_P99_MS = 20


def _past(middle: float, rising: bool) -> Callable[[float], bool]:
    return (lambda v: v > middle) if rising else (lambda v: v < middle)


def measure_loopback[V: (int, float)](
    case: TestCase,
    streamer: sy.Streamer,
    key: int,
    command: Callable[[V], None],
    *,
    input_name: str,
    low: V,
    high: V,
) -> None:
    """Sends command values that switch between high and low, and times each until the
    last value of key in streamer passes the middle of the two. Fails case when the
    input misses a value for 5 seconds, or when the times are over their limits."""
    middle = (low + high) / 2
    latencies_ms: list[float] = []
    for i in range(_WARMUP + _COMMANDS):
        rising = i % 2 == 0
        value = high if rising else low
        start = time.perf_counter()
        command(value)
        if not latency.wait_for(
            streamer, key, _past(middle, rising), timeout_s=_INPUT_TIMEOUT_S
        ):
            case.fail(f"{input_name} did not read {value} in {_INPUT_TIMEOUT_S} s")
        latencies_ms.append((time.perf_counter() - start) * 1000)
    latency.check(
        case,
        "command_to_input",
        latencies_ms[_WARMUP:],
        max_median_ms=_MAX_MEDIAN_MS,
        max_p99_ms=_MAX_P99_MS,
    )


class LabJackAnalogReadRate(ReadRateCase[sy.labjack.ReadTask], LabJackAnalogRead):
    """Streams the four high-voltage inputs of the T4 at rising rates."""

    task_name = "HITL LabJack Analog Read Rate"
    # Up to the 50 kS/s that the T4 streams across four inputs.
    RATES_HZ = [1_000, 5_000, 10_000, 12_500]


class LabJackLoopbackLatency(LabJackAnalogLoopback):
    """Measures the time from a DAC0 command of this machine's client to the first
    frame in which AIN0 reads the new level. The time covers the Core both ways, the
    write to the T4, and up to one stream period."""

    task_name = "HITL LabJack Loopback Latency"
    SAMPLE_RATE = 5000 * sy.Rate.HZ
    STREAM_RATE = 500 * sy.Rate.HZ

    def drive(
        self,
        streamer: sy.Streamer,
        inputs: list[int],
        command: Callable[[float], None],
    ) -> None:
        measure_loopback(
            self,
            streamer,
            inputs[0],
            command,
            input_name="AIN0",
            low=_LOW_V,
            high=_HIGH_V,
        )
