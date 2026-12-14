#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example demonstrates how to export data from a Synnax cluster to a CSV file. We
will write data to a Synnax cluster, and then read the data back and export it to a CSV
file.
"""

import numpy as np

import synnax as sy

# We've logged in via the command-line interface, so there's no need to provide
# credentials here. See https://docs.synnaxlabs.com/reference/client/quick-start.
client = sy.Synnax()

# Create an index channel that will be used to store our timestamps.
time_channel = client.channels.create(
    name="export_to_csv_time",
    data_type=sy.DataType.TIMESTAMP,
    is_index=True,
    retrieve_if_name_exists=True,
)

# Create a data channel that will be used to store our data.
data_channel = client.channels.create(
    name="export_to_csv_data",
    data_type=sy.DataType.FLOAT32,
    index=time_channel.key,
    retrieve_if_name_exists=True,
)


# We'll write 1000 samples of data at 10 Hz.
RATE = 10 * sy.Rate.HZ
SAMPLE_COUNT = 1000

# We'll start our write at the current time. A second run reuses the same channels, so
# if an earlier run wrote data that ends after now, start one period after that data
# instead. Writing over stored data fails.
start = sy.Timestamp.now()
latest = client.read_latest(time_channel.key)
if len(latest) > 0:
    start = max(start, sy.Timestamp(int(latest.to_numpy()[-1]) + int(RATE.period)))

# Space the int64 timestamps one period apart. The end of the time range is exclusive,
# so it is one period after the last timestamp.
timestamps = int(start) + np.arange(SAMPLE_COUNT, dtype=np.int64) * int(RATE.period)
end = sy.Timestamp(int(timestamps[-1]) + int(RATE.period))

# Generate linearly spaced data with some noise
data = np.linspace(0, 100, SAMPLE_COUNT) + np.random.randn(SAMPLE_COUNT) * 5

# Write the data to the Synnax cluster through the channels.
client.write(
    start,
    {
        time_channel.key: timestamps,
        data_channel.key: data,
    },
)

# Create a time range for reading data.
time_range = sy.TimeRange(start, end)

# Read the data back from the Synnax cluster.
frame = client.read(time_range, [time_channel.name, data_channel.name])

# Convert the data to a pandas DataFrame and export to a CSV file.
frame.to_df().to_csv("exported_data.csv")
