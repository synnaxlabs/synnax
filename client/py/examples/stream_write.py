#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example demonstrates how to write data to channels in Synnax in a streaming
fashion. Streaming data is ideal for live applications, such as data acquisition from a
sensor.
"""

import numpy as np

import synnax as sy

# We've logged in via the command-line interface, so there's no need to provide
# credentials here. See https://docs.synnaxlabs.com/reference/client/quick-start.
client = sy.Synnax()

# Create two channels that will be used to store our data values.
data_channel_1 = client.channels.create(
    name="stream_write_data_1",
    data_type=sy.DataType.FLOAT32,
    retrieve_if_exists=True,
)
data_channel_2 = client.channels.create(
    name="stream_write_data_2",
    data_type=sy.DataType.UINT8,
    retrieve_if_exists=True,
)

# We'll start our write at the current time. This timestamp should be the same as or
# just before the first timestamp we write.
start = sy.Timestamp.now()

# The rate at which we'll send samples to the cluster. sy.Loop  is a utility to help
# regulate the timing.
loop = sy.Loop(sy.Rate.HZ * 500)

# Calculations compute channels from others as the samples arrive. Each one writes a
# virtual channel named after it.
calculations = {
    "stream_write_avg": "return (stream_write_data_1 + f32(stream_write_data_2)) / 2",
    "stream_write_avg_squared": "return stream_write_avg ^ 2",
}
for name, expression in calculations.items():
    if not client.channels.retrieve([name]):
        client.calculations.create(name=name, expression=expression)

# Open the writer as a context manager. Using a context manager is recommended as the
# context manager will automatically close the writer when we are done writing. To
# choose the channels to write to, you can use either the keys or the handles of
# the channels (here, we're using the handles).
with client.open_writer(
    start, [data_channel_1.handle, data_channel_2.handle]
) as writer:
    i = 0
    while loop.wait():
        # Write the data to the Synnax cluster using the writer. "time" gives the time
        # of the samples.
        writer.write(
            {
                "time": sy.Timestamp.now(),
                data_channel_1.handle: np.sin(i / 10) * 25 + 12.5,
                data_channel_2.handle: i % 2,
            }
        )
        i += 1
