#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from datetime import UTC, datetime
from typing import TypedDict

import numpy as np

import synnax as sy
from x.telem import CrudeSeries

TEST_COUNT = 30

client = sy.Synnax()


class ChannelGroup(TypedDict):
    name: str
    count: int
    data_type: sy.DataType


test_channel_information: list[ChannelGroup] = [
    {
        "name": "daq_4189_pressure",
        "count": 10,
        "data_type": sy.DataType.FLOAT32,
    },
    {
        "name": "daq_4189_temperature",
        "count": 3,
        "data_type": sy.DataType.FLOAT32,
    },
    {
        "name": "daq_9000_output",
        "count": 5,
        "data_type": sy.DataType.UINT8,
    },
]

channels_to_create = [
    sy.Channel(
        name=f"{info['name']}_{i}",
        data_type=info["data_type"],
    )
    for info in test_channel_information
    for i in range(info["count"])
]

client.channels.create(channels_to_create, retrieve_if_name_exists=True)

for i in range(1, TEST_COUNT + 1):
    test_tr = sy.TimeRange(
        start=datetime(2012, 1, i, 13, 0, 0, tzinfo=UTC),  # January i, 2012 1:00 PM
        end=datetime(2012, 1, i, 14, 45, 0, tzinfo=UTC),  # January i, 2012 3:00 PM
    )
    parent_tr = client.ranges.create(
        name=f"Test January {i}",
        time_range=test_tr,
        color="#E0E0E0",
        retrieve_if_name_exists=True,
    )
    child_tr_1 = parent_tr.create_child_range(
        name="Pre-test",
        time_range=sy.TimeRange(
            start=datetime(2012, 1, i, 13, 0, 0, tzinfo=UTC),
            end=datetime(2012, 1, i, 13, 30, 0, tzinfo=UTC),
        ),
        color="#00FF00",
    )
    child_tr_2 = parent_tr.create_child_range(
        name="Test Run",
        time_range=sy.TimeRange(
            start=datetime(2012, 1, i, 13, 30, 0, tzinfo=UTC),
            end=datetime(2012, 1, i, 14, 45, 0, tzinfo=UTC),
        ),
        color="#0000FF",
    )
    child_tr_3 = parent_tr.create_child_range(
        name="Post-test",
        time_range=sy.TimeRange(
            start=datetime(2012, 1, i, 14, 45, 0, tzinfo=UTC),
            end=datetime(2012, 1, i, 15, 0, 0, tzinfo=UTC),
        ),
        color="#FF00FF",
    )

    seconds = sy.TimeSpan(test_tr.end - test_tr.start).seconds

    # The channels of the first DAQ hold noisy sine waves at 100 Hz.
    samples = int(seconds * 100)
    t = np.linspace(0, seconds, samples)
    daq_4189: dict[str, CrudeSeries] = {
        "time": np.linspace(test_tr.start, test_tr.end, samples, dtype=np.int64)
    }
    # The channels of the second DAQ hold binary data at 1 Hz.
    samples = int(seconds)
    daq_9000: dict[str, CrudeSeries] = {
        "time": np.linspace(test_tr.start, test_tr.end, samples, dtype=np.int64)
    }
    for channel in channels_to_create:
        if "daq_4189" in channel.name:
            freq = np.random.uniform(0.1, 2.0)  # Random frequency between 0.1 and 2 Hz
            amp = np.random.uniform(0.5, 2.0)  # Random amplitude between 0.5 and 2
            # Center around i with some variation
            offset = i + np.random.uniform(-0.5, 0.5)
            daq_4189[channel.name] = amp * np.sin(2 * np.pi * freq * t) + offset
        else:
            daq_9000[channel.name] = np.random.choice([0, 1], size=samples)

    client.write(test_tr.start, daq_4189)
    client.write(test_tr.start, daq_9000)
