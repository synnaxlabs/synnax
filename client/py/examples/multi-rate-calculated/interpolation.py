#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""
This example demonstrates how to calculate the average of two sensor channels that are
being sampled at different rates, using numpy's interpolation function to correctly
align the timestamps of the two channels. This example is more complex than the
`simple_average.py` example, and requires more computational resources to run.

This example must be run in conjunction with the `simulated_daq.py` file in this
directory. Run the `simulated_daq.py` file first, and then run this file.
"""

import numpy as np

import synnax as sy

# We've logged in via the command-line interface, so there's no need to provide
# credentials here. See https://docs.synnaxlabs.com/reference/client/quick-start.
client = sy.Synnax()

# We'll store the average in this channel
data_channel = client.channels.create(
    name="interpolation_data",
    data_type=sy.DataType.FLOAT32,
    retrieve_if_name_exists=True,
)

# The latest times and values of each channel.
current_values: dict[int | str, tuple[sy.MultiSeries, sy.MultiSeries]] = {}

TO_READ = ["data_ch_1", "data_ch_2"]


def interpolate(
    *,
    data_ch_1_time_series: sy.MultiSeries,
    data_ch_1_series: sy.MultiSeries,
    data_ch_2_time_series: sy.MultiSeries,
    data_ch_2_series: sy.MultiSeries,
) -> tuple[np.ndarray, np.ndarray, np.ndarray]:
    # Start off by converting the data to NumPy arrays
    data_ch_1_time = np.array(data_ch_1_time_series)
    data_ch_1 = np.array(data_ch_1_series)
    data_ch_2_time = np.array(data_ch_2_time_series)
    data_ch_2 = np.array(data_ch_2_series)

    # Check whether any of the timestamps overlap. If not, we can't interpolate.
    start_time = max(data_ch_1_time[0], data_ch_2_time[0])
    end_time = min(data_ch_1_time[-1], data_ch_2_time[-1])
    if start_time > end_time:
        return np.array([]), np.array([]), np.array([])

    combined_timestamps = np.unique(np.concatenate((data_ch_1_time, data_ch_2_time)))
    # We only want to interpolate values that are within the range of both channels.
    avg_timestamps = combined_timestamps[
        (combined_timestamps >= start_time) & (combined_timestamps <= end_time)
    ]

    # Interpolate the values for each channel
    sensor1_values_interp = np.interp(avg_timestamps, data_ch_1_time, data_ch_1)
    sensor2_values_interp = np.interp(avg_timestamps, data_ch_2_time, data_ch_2)
    # Return the interpolated values and the timestamps
    return sensor1_values_interp, sensor2_values_interp, avg_timestamps


with client.open_writer(
    start=sy.Timestamp.now(),
    channels=["interpolation_data"],
) as writer:
    with client.open_streamer(TO_READ) as streamer:
        for frame in streamer:
            for k in frame.channels:
                current_values[k] = (frame.time(k), frame[k])
            # If we still don't have data yet from both channels, skip and wait for
            # the next frame.
            if len(current_values) < 2:
                continue
            # Interpolate the values for each channel, and get the timestamps for the
            # average channel.
            time_1, data_1 = current_values["data_ch_1"]
            time_2, data_2 = current_values["data_ch_2"]
            sensor_1, sensor_2, time = interpolate(
                data_ch_1_time_series=time_1,
                data_ch_1_series=data_1,
                data_ch_2_time_series=time_2,
                data_ch_2_series=data_2,
            )
            # This means we have no samples to write
            if len(sensor_1) == 0:
                continue
            # Calculate the average of the two sensors
            avg = (sensor_1 + sensor_2) / 2
            writer.write({"time": time, "interpolation_data": avg})
