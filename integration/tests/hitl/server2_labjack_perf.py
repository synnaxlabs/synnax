#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Performance of the Linux Driver with the LabJack T7 of server-2."""

from tests.hitl.labjack_perf import LabJackAnalogReadRate, LabJackLoopbackLatency
from tests.hitl.server2_labjack import _T7


class T7AnalogReadRate(_T7, LabJackAnalogReadRate):
    """Streams AIN0 and AIN15 of the T7 at rising rates."""

    task_name = "HITL T7 Analog Read Rate"
    # Up to the 100 kS/s that the T7 streams across two inputs.
    RATES_HZ = [1_000, 10_000, 25_000, 50_000]


class T7LoopbackLatency(_T7, LabJackLoopbackLatency):
    """Measures the time from a DAC0 command of this machine's client to the first
    frame in which AIN0 of the T7 reads the new level. The time covers the Core both
    ways, the office network to server-2 both ways, the write to the T7, and up to one
    stream period."""

    task_name = "HITL T7 Loopback Latency"
