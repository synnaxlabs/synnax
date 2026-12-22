#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example demonstrates streaming data from a large number of channels into Synnax,
while also acknowledging commands sent to a large number of simulated valves. This
example serves as a basic simulated data acquisition system (DAQ). While this example is
running, you could open a schematic in the Synnax Console to control valves and view
sensors.
"""

import numpy as np

import synnax as sy
from x.telem import CrudeSeries

# We've logged in via the command-line interface, so there's no need to provide
# credentials here. See https://docs.synnaxlabs.com/reference/client/quick-start.
client = sy.Synnax()

NUM_VALVES = 10
NUM_SENSORS = 10

# Some lists to store our channels.
valve_commands = []
valve_responses = []

# Maps the keys of valve command channels to response channels.
command_to_response: dict[int, sy.Channel] = {}

# Create the necessary channels for each valve.
for i in range(NUM_VALVES):
    cmd_res = client.channels.create(
        [
            # The command channel is used to send a command to the valve.
            sy.Channel(
                name=f"simulation_valve_command_{i}",
                data_type=sy.DataType.UINT8,
            ),
            # The response channel is used to acknowledge the response from our
            # simulated DAQ.
            sy.Channel(
                name=f"simulation_valve_response_{i}",
                data_type=sy.DataType.UINT8,
            ),
        ],
        retrieve_if_name_exists=True,
    )
    cmd = cmd_res[0]
    res = cmd_res[1]
    valve_commands.append(cmd)
    valve_responses.append(res)
    command_to_response[cmd.key] = res

# Defining the sensor channels to create.
sensors = [
    sy.Channel(
        name=f"simulation_sensor_{i}",
        data_type=sy.DataType.FLOAT32,
    )
    for i in range(NUM_SENSORS)
]

# Actually creating the sensor channels on the Synnax cluster.
sensors = client.channels.create(sensors, retrieve_if_name_exists=True)

# Define the list of channels we'll write to (the sensor channels and the valve
# responses)
write_to = [
    *[s.key for s in sensors],  # sensor data
    *[v.key for v in valve_responses],  # valve responses
]

# Define the list of channels we'll read from (the incoming valve commands)
read_from = [v.key for v in valve_commands]

# Define a rate at which we'll write data.
loop = sy.Loop(sy.Rate.HZ * 100)

# Set up the initial state of the valves to 0 (closed).
sensor_states: dict[str, CrudeSeries] = {
    v.name: np.uint8(False) for v in valve_responses
}

# Open a streamer to listen for incoming valve commands.
with client.open_streamer([channel.key for channel in valve_commands]) as streamer:
    i = 0
    # Open a writer to write data to Synnax.
    with client.open_writer(sy.Timestamp.now(), write_to) as writer:
        start = sy.Timestamp.now()
        while loop.wait():
            # If we've received a command, update the state of the corresponding valve.
            frame = streamer.read(timeout=0)
            if frame is not None:
                for cmd in valve_commands:
                    data = frame[cmd.key]
                    if len(data) == 0:
                        continue
                    # 1 is open, 0 is closed
                    sensor_states[command_to_response[cmd.key].name] = np.uint8(
                        data.to_numpy()[-1] > 0.9
                    )
            for j, channel in enumerate(sensors):
                sensor_states[channel.name] = np.float32(np.sin(i / 1000) + j / 100)
            # The sensors and the valve responses share one time.
            sensor_states["time"] = sy.Timestamp.now()
            writer.write(sensor_states)
            i += 1
