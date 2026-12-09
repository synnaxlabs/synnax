#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example demonstrates how to read the latest N samples from Synnax channels. We'll:
1. Create an index channel for timestamps and a data channel for values
2. Write some sample data to these channels
3. Read the latest N samples using an iterator
4. Print the results

This pattern is useful for real-time monitoring applications where you need to access
the most recent data points.
"""

import numpy as np

import synnax as sy

# We've logged in via the command-line interface, so there's no need to provide
# credentials here. See https://docs.synnaxlabs.com/reference/client/quick-start.
client = sy.Synnax()

# Create an index channel that will be used to store our timestamps.
time_channel = client.channels.create(
    name="read_latest_time",
    is_index=True,
    data_type=sy.DataType.TIMESTAMP,
    retrieve_if_name_exists=True,
)

# Create a data channel that will be used to store our data.
data_channel = client.channels.create(
    name="read_latest_data",
    # We need to specify the index channel that will be used to store the timestamps for
    # this data channel.
    index=time_channel.key,
    data_type=sy.DataType.FLOAT32,
    retrieve_if_name_exists=True,
)

# We'll write 2 seconds of data at 50 Hz.
RATE = 50 * sy.Rate.HZ
SAMPLE_COUNT = 100

# We'll start our write at the current time. A second run reuses the same channels, so
# if an earlier run wrote data that ends after now, start one period after that data
# instead. Writing over stored data fails.
start = sy.Timestamp.now()
latest = client.read_latest(time_channel.key)
if len(latest) > 0:
    start = max(start, sy.Timestamp(int(latest.to_numpy()[-1]) + int(RATE.period)))

# Space the int64 timestamps one period apart. The first one must equal start.
stamps = int(start) + np.arange(SAMPLE_COUNT, dtype=np.int64) * int(RATE.period)

# Generate a sine wave with some noise as our data
data = np.sin(np.linspace(1, 10, SAMPLE_COUNT)) * 20 + np.random.randn(SAMPLE_COUNT)

# Write the data to the Synnax cluster through the channels. Note that we need to write
# to the index channel first, otherwise our write will fail.
time_channel.write(start, stamps)
data_channel.write(start, data)

print(client.read_latest([time_channel.key, data_channel.key], n=1))
