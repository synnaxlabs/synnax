#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example demonstrates the basics of reading and writing data in Synnax. We'll write
data and its times to a channel in the Synnax cluster, and then read the data back from
the cluster and print a summary of it.
"""

import numpy as np

import synnax as sy

# We've logged in via the command-line interface, so there's no need to provide
# credentials here. See https://docs.synnaxlabs.com/reference/client/quick-start.
client = sy.Synnax()

# Create a channel that will be used to store our data.
data_channel = client.channels.create(
    name="basic_read_write_data",
    data_type=sy.DataType.FLOAT32,
    retrieve_if_exists=True,
)

# We'll write 100 seconds of data at 1 kHz.
RATE = 1000 * sy.Rate.HZ
SAMPLE_COUNT = 100_000

# We'll start our write at the current time. A second run reuses the same channel, so
# if an earlier run wrote data that ends after now, start one period after that data
# instead. Writing over stored data fails.
start = sy.Timestamp.now()
latest = client.read_latest([data_channel.handle]).time(data_channel.handle)
if len(latest) > 0:
    start = max(start, sy.Timestamp(int(latest.to_numpy()[-1]) + int(RATE.period)))

# Space the int64 timestamps one period apart. The end of the time range is exclusive,
# so it is one period after the last timestamp.
stamps = int(start) + np.arange(SAMPLE_COUNT, dtype=np.int64) * int(RATE.period)
end = sy.Timestamp(int(stamps[-1]) + int(RATE.period))

# Generate a sine wave with some noise as our data
data = (
    np.sin(np.linspace(1, 10, SAMPLE_COUNT)) * 20 + np.random.randn(SAMPLE_COUNT)
).astype(np.float32)

# Write the data to the Synnax cluster. "time" gives the time of each sample.
client.write(start, {"time": stamps, data_channel.handle: data})

# Read the data back from the Synnax cluster. The frame also holds the time of each
# sample.
time_range = sy.TimeRange(start, end)
frame = client.read(time_range, [data_channel.handle])
retrieved_time = frame.time(data_channel.handle)
retrieved_data = frame[data_channel.handle].to_numpy()

print(f"Read {len(retrieved_data)} samples from {time_range}")
print(f"First sample: {sy.Timestamp(int(retrieved_time.to_numpy()[0]))}")
print(f"Min: {retrieved_data.min():.2f}")
print(f"Max: {retrieved_data.max():.2f}")
print(f"Mean: {retrieved_data.mean():.2f}")
