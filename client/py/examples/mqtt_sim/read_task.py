#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""
This example reads a JSON topic from the mock MQTT plant.

Before running this example:
1. Start the mock MQTT plant:
   uv run python examples/mqtt_sim/server.py

2. Connect the broker in Synnax:
   uv run python examples/mqtt_sim/connect_broker.py

3. Run this script:
   uv run python examples/mqtt_sim/read_task.py

The plant publishes this payload on plant/sensors:
    {"temperature": 23.5, "pressure": 101.3, "count": 7, "state": "running"}
"""

import numpy as np

import synnax as sy
from synnax import mqtt

client = sy.Synnax()

broker = client.mqtt.brokers.retrieve(name="MQTT Broker")

mqtt_time = client.channels.create(
    name="mqtt_time",
    is_index=True,
    data_type=sy.DataType.TIMESTAMP,
    retrieve_if_name_exists=True,
)
temperature = client.channels.create(
    name="mqtt_temperature",
    index=mqtt_time.key,
    data_type=sy.DataType.FLOAT64,
    retrieve_if_name_exists=True,
)
pressure = client.channels.create(
    name="mqtt_pressure",
    index=mqtt_time.key,
    data_type=sy.DataType.FLOAT64,
    retrieve_if_name_exists=True,
)
# A field with words turns a word in the payload into the value of its entry.
running = client.channels.create(
    name="mqtt_running",
    index=mqtt_time.key,
    data_type=sy.DataType.UINT8,
    retrieve_if_name_exists=True,
)

# The enumeration names the states of the plant.
plant_state = client.enumerations.create(
    name="Plant State",
    entries=[
        sy.enumeration.Entry(key="idle", value=0, name="Idle"),
        sy.enumeration.Entry(key="running", value=1, name="Running"),
    ],
)

# The ICD describes the payload. The read task binds its fields to channels.
temperature_field = sy.icd.FloatJSONField(name="Temperature", pointer="/temperature")
pressure_field = sy.icd.FloatJSONField(name="Pressure", pointer="/pressure")
state_field = sy.icd.UnsignedJSONField(
    name="Running",
    pointer="/state",
    states=sy.icd.States(
        enumeration=plant_state.key,
        words=[
            sy.icd.Word(text="idle", entry="idle"),
            sy.icd.Word(text="running", entry="running"),
        ],
    ),
)
sensors = sy.icd.Message(
    name="Sensors",
    payload=sy.icd.JSONPayload(fields=[temperature_field, pressure_field, state_field]),
)
plant = client.icds.create(name="MQTT Plant", messages=[sensors])

tsk = mqtt.ReadTask(
    name="MQTT Py - Read Task",
    device=broker.key,
    entries=[
        mqtt.PlainReadEntry(
            topic="plant/sensors",
            icd=plant.key,
            messages=[
                sy.icd.ReadMessage(
                    message=sensors.key,
                    bindings=[
                        sy.icd.ReadBinding(
                            field=temperature_field.key, channel=temperature.key
                        ),
                        sy.icd.ReadBinding(
                            field=pressure_field.key, channel=pressure.key
                        ),
                        sy.icd.ReadBinding(field=state_field.key, channel=running.key),
                    ],
                ),
            ],
        ),
    ],
)

client.tasks.configure(tsk)
print("Task configured. Reading plant/sensors. Press Ctrl+C to stop.")

try:
    with tsk.run():
        with client.open_streamer(
            ["mqtt_temperature", "mqtt_pressure", "mqtt_running"]
        ) as streamer:
            while True:
                frame = streamer.read()
                if "mqtt_temperature" in frame:
                    temp = frame["mqtt_temperature"].as_(np.float64)[-1]
                    pres = frame["mqtt_pressure"].as_(np.float64)[-1]
                    state = frame["mqtt_running"].as_(np.uint8)[-1]
                    print(
                        f"temperature={temp:.2f} pressure={pres:.2f} running={state}",
                        end="\r",
                        flush=True,
                    )
except KeyboardInterrupt:
    print("\nStopped.")
